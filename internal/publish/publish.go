/*
   Copyright 2020 Docker Compose CLI authors

   Licensed under the Apache License, Version 2.0 (the "License");
   you may not use this file except in compliance with the License.
   You may obtain a copy of the License at

       http://www.apache.org/licenses/LICENSE-2.0

   Unless required by applicable law or agreed to in writing, software
   distributed under the License is distributed on an "AS IS" BASIS,
   WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
   See the License for the specific language governing permissions and
   limitations under the License.
*/

// Package publish implements publishing a Compose application as an OCI
// artifact: the pre-checks on what it would leak, the layers, and the push.
package publish

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"strings"

	"github.com/DefangLabs/secret-detector/pkg/detectors/keyword"
	"github.com/DefangLabs/secret-detector/pkg/scanner"
	"github.com/DefangLabs/secret-detector/pkg/secrets"
	"github.com/compose-spec/compose-go/v2/loader"
	"github.com/compose-spec/compose-go/v2/types"
	"github.com/containerd/containerd/v2/core/remotes"
	"github.com/distribution/reference"
	"github.com/moby/moby/client"
	"github.com/opencontainers/go-digest"
	"github.com/opencontainers/image-spec/specs-go"
	v1 "github.com/opencontainers/image-spec/specs-go/v1"
	"github.com/sirupsen/logrus"
	"go.yaml.in/yaml/v4"

	"github.com/docker/compose/v5/internal/desktop"
	"github.com/docker/compose/v5/internal/oci"
	"github.com/docker/compose/v5/internal/publish/transform"
	"github.com/docker/compose/v5/internal/registry"
	"github.com/docker/compose/v5/pkg/api"
)

// Backend is what publishing needs from the engine it acts on.
type Backend interface {
	// DistributionAPI resolves the digests of the images through the Docker daemon.
	DistributionAPI() client.DistributionAPIClient
	// SystemAPI reads the daemon, to tell whether Docker Desktop is the engine.
	SystemAPI() client.SystemAPIClient
	// AuthProvider supplies the registry credentials.
	AuthProvider() registry.AuthProvider
	// Events receives the progress of the operation.
	Events() api.EventProcessor
	// DryRun tells whether the operation only reports what it would do.
	DryRun() bool
	// Prompt asks the user a yes/no question.
	Prompt(ctx context.Context, message string, defaultValue bool) (bool, error)
	// Push pushes the images built for the project, as part of the operation
	// already running: it opens no progress bracket of its own.
	Push(ctx context.Context, project *types.Project, options api.PushOptions) error
}

// Service publishes projects on a Backend.
type Service struct {
	backend Backend
}

// New creates a Service acting on the given Backend.
func New(backend Backend) *Service {
	return &Service{backend: backend}
}

// Publish publishes the project as an OCI artifact to the repository. It does
// not open a progress bracket: the caller wraps it in the "publish" one.
func (s *Service) Publish(ctx context.Context, project *types.Project, repository string, options api.PublishOptions) error {
	project, err := project.WithProfiles([]string{"*"})
	if err != nil {
		return err
	}
	accept, err := s.preChecks(ctx, project, options)
	if err != nil {
		return err
	}
	if !accept {
		return api.ErrCanceled
	}
	// the Backend's Push, not the public one: publish already runs inside its
	// own "publish" Start/Done bracket, and Push would open a second one on
	// the same shared bus. Quiet:true would also suppress push progress
	// reporting, not just the bracket, so it's not an option here.
	err = s.backend.Push(ctx, project, api.PushOptions{IgnoreFailures: true, ImageMandatory: true})
	if err != nil {
		return err
	}

	layers, err := s.createLayers(ctx, project, options)
	if err != nil {
		return err
	}

	s.backend.Events().On(api.Resource{
		ID:     repository,
		Text:   "publishing",
		Status: api.Working,
	})
	if logrus.IsLevelEnabled(logrus.DebugLevel) {
		logrus.Debug("publishing layers")
		for _, layer := range layers {
			indent, _ := json.MarshalIndent(layer, "", "  ")
			fmt.Println(string(indent))
		}
	}
	didFallback := false
	if !s.backend.DryRun() {
		didFallback, err = s.pushComposeArtifact(ctx, project, repository, layers, options)
		if err != nil {
			return err
		}
	}
	text, status := "published", api.Done
	if didFallback {
		text, status = "published (registry rejected OCI 1.1; fell back to OCI 1.0)", api.Warning
	}
	s.backend.Events().On(api.Resource{
		ID:     repository,
		Text:   text,
		Status: status,
	})
	return nil
}

// pushComposeArtifact pushes the compose artifact manifest to the repository,
// and the application image index when publishing a full application. The
// returned bool reports whether the push fell back from OCI 1.1 to OCI 1.0.
func (s *Service) pushComposeArtifact(ctx context.Context, project *types.Project, repository string, layers []v1.Descriptor, options api.PublishOptions) (bool, error) {
	named, err := reference.ParseDockerRef(repository)
	if err != nil {
		return false, err
	}

	var insecureRegistries []string
	if options.InsecureRegistry {
		insecureRegistries = append(insecureRegistries, reference.Domain(named))
	}

	resolver := oci.NewResolver(s.backend.AuthProvider(), desktop.ProxyTransportFor(ctx, s.backend.SystemAPI()), insecureRegistries...)

	descriptor, didFallback, err := oci.PushManifest(ctx, resolver, named, layers, options.OCIVersion)
	if err != nil {
		s.backend.Events().On(api.Resource{
			ID:     repository,
			Text:   "publishing",
			Status: api.Error,
		})
		return false, err
	}

	if options.Application {
		return didFallback, pushApplicationIndex(ctx, resolver, named, descriptor, project)
	}
	return didFallback, nil
}

// pushApplicationIndex pushes an image index referencing every service image,
// so the application can be pulled as a single artifact
func pushApplicationIndex(ctx context.Context, resolver remotes.Resolver, named reference.Named, descriptor v1.Descriptor, project *types.Project) error {
	manifests := []v1.Descriptor{}
	images := make([]string, 0, len(project.Services)+len(project.Jobs))
	for _, service := range project.Services {
		images = append(images, service.Image)
	}
	for _, job := range project.Jobs {
		images = append(images, job.Image)
	}
	for _, image := range images {
		ref, err := reference.ParseDockerRef(image)
		if err != nil {
			return err
		}

		manifest, err := oci.Copy(ctx, resolver, ref, named)
		if err != nil {
			return err
		}
		manifests = append(manifests, manifest)
	}

	descriptor.Data = nil
	index, err := json.Marshal(v1.Index{
		Versioned: specs.Versioned{SchemaVersion: 2},
		MediaType: v1.MediaTypeImageIndex,
		Manifests: manifests,
		Subject:   &descriptor,
		Annotations: map[string]string{
			"com.docker.compose.version": api.ComposeVersion,
		},
	})
	if err != nil {
		return err
	}
	imagesDescriptor := v1.Descriptor{
		MediaType:    v1.MediaTypeImageIndex,
		ArtifactType: oci.ComposeProjectArtifactType,
		Digest:       digest.FromString(string(index)),
		Size:         int64(len(index)),
		Annotations: map[string]string{
			"com.docker.compose.version": api.ComposeVersion,
		},
		Data: index,
	}
	return oci.Push(ctx, resolver, reference.TrimNamed(named), imagesDescriptor)
}

func (s *Service) createLayers(ctx context.Context, project *types.Project, options api.PublishOptions) ([]v1.Descriptor, error) {
	var layers []v1.Descriptor
	extFiles := map[string]string{}
	envFiles := map[string]string{}
	for _, file := range project.ComposeFiles {
		data, err := processFile(ctx, file, project, extFiles, envFiles)
		if err != nil {
			return nil, err
		}

		layerDescriptor := oci.DescriptorForComposeFile(file, data)
		layers = append(layers, layerDescriptor)
	}

	extLayers, err := processExtends(ctx, project, extFiles)
	if err != nil {
		return nil, err
	}
	layers = append(layers, extLayers...)

	if options.WithEnvironment {
		layers = append(layers, envFileLayers(envFiles)...)
	}

	if options.ResolveImageDigests {
		override, err := s.generateImageDigestsOverride(ctx, project)
		if err != nil {
			return nil, err
		}

		layerDescriptor := oci.DescriptorForComposeFile("image-digests.yaml", override)
		layers = append(layers, layerDescriptor)
	}
	return layers, nil
}

func processExtends(ctx context.Context, project *types.Project, extFiles map[string]string) ([]v1.Descriptor, error) {
	var layers []v1.Descriptor
	moreExtFiles := map[string]string{}
	envFiles := map[string]string{}
	for xf, hash := range extFiles {
		data, err := processFile(ctx, xf, project, moreExtFiles, envFiles)
		if err != nil {
			return nil, err
		}

		layerDescriptor := oci.DescriptorForComposeFile(hash, data)
		layerDescriptor.Annotations["com.docker.compose.extends"] = "true"
		layers = append(layers, layerDescriptor)
	}
	for f, hash := range moreExtFiles {
		if _, ok := extFiles[f]; ok {
			delete(moreExtFiles, f)
		}
		extFiles[f] = hash
	}
	if len(moreExtFiles) > 0 {
		extLayers, err := processExtends(ctx, project, moreExtFiles)
		if err != nil {
			return nil, err
		}
		layers = append(layers, extLayers...)
	}
	return layers, nil
}

func processFile(ctx context.Context, file string, project *types.Project, extFiles map[string]string, envFiles map[string]string) ([]byte, error) {
	f, err := os.ReadFile(file)
	if err != nil {
		return nil, err
	}

	base, err := loader.LoadWithContext(ctx, types.ConfigDetails{
		WorkingDir:  project.WorkingDir,
		Environment: project.Environment,
		ConfigFiles: []types.ConfigFile{
			{
				Filename: file,
				Content:  f,
			},
		},
	}, func(options *loader.Options) {
		options.SkipValidation = true
		options.SkipExtends = true
		options.SkipConsistencyCheck = true
		options.ResolvePaths = true
		options.SkipInclude = true
		options.Profiles = project.Profiles
	})
	if err != nil {
		return nil, err
	}
	for name, service := range base.Services {
		for i, envFile := range service.EnvFiles {
			// A real stat failure (e.g. permissions) is fatal, but a missing file is not:
			// the project loader already rejects missing required env files before we get
			// here, so an absent file at this point is an optional one.
			_, statErr := os.Stat(envFile.Path)
			if statErr != nil && !os.IsNotExist(statErr) {
				return nil, fmt.Errorf("failed to access env file %s: %w", envFile.Path, statErr)
			}
			// The hash is derived from the path string alone, so the env_file is always
			// rewritten to its opaque <hash>.env placeholder, even for a missing optional
			// file, so the published artifact never leaks the local path. Only files that
			// exist are registered for upload, mirroring the extends handling below.
			hash := fmt.Sprintf("%x.env", sha256.Sum256([]byte(envFile.Path)))
			if statErr == nil {
				envFiles[envFile.Path] = hash
			}
			f, err = transform.ReplaceEnvFile(f, name, i, hash)
			if err != nil {
				return nil, err
			}
		}

		if service.Extends == nil {
			continue
		}
		xf := service.Extends.File
		if xf == "" {
			continue
		}
		if _, err = os.Stat(service.Extends.File); os.IsNotExist(err) {
			// No local file, while we loaded the project successfully: This is actually a remote resource
			continue
		}

		hash := fmt.Sprintf("%x.yaml", sha256.Sum256([]byte(xf)))
		extFiles[xf] = hash

		f, err = transform.ReplaceExtendsFile(f, name, hash)
		if err != nil {
			return nil, err
		}
	}
	return f, nil
}

func (s *Service) generateImageDigestsOverride(ctx context.Context, project *types.Project) ([]byte, error) {
	resolver := registry.ImageDigestResolver(ctx, s.backend.AuthProvider(), s.backend.DistributionAPI())
	project, err := project.WithImagesResolved(resolver)
	if err != nil {
		return nil, err
	}
	override := types.Project{
		Services: types.Services{},
		Jobs:     types.Jobs{},
	}
	for name, service := range project.Services {
		override.Services[name] = types.ServiceConfig{
			ContainerSpec: types.ContainerSpec{Image: service.Image},
		}
	}
	for name, job := range project.Jobs {
		override.Jobs[name] = types.JobConfig{
			ContainerSpec: types.ContainerSpec{Image: job.Image},
		}
	}
	return override.MarshalYAML()
}

func (s *Service) preChecks(ctx context.Context, project *types.Project, options api.PublishOptions) (bool, error) {
	if ok, err := s.checkOnlyBuildSection(project); !ok || err != nil {
		return false, err
	}
	bindMounts := s.checkForBindMount(project)
	if len(bindMounts) > 0 {
		b := strings.Builder{}
		b.WriteString("you are about to publish bind mounts declaration within your OCI artifact.\n" +
			"only the bind mount declarations will be added to the OCI artifact (not content)\n" +
			"please double check that you are not mounting potential user's sensitive directories or data\n")
		for key, val := range bindMounts {
			b.WriteString(key)
			for _, v := range val {
				b.WriteString(v.String())
				b.WriteRune('\n')
			}
		}
		b.WriteString("Are you ok to publish these bind mount declarations?")
		confirm, err := s.backend.Prompt(ctx, b.String(), false)
		if err != nil || !confirm {
			return false, err
		}
	}
	detectedSecrets, err := s.checkForSensitiveData(ctx, project)
	if err != nil {
		return false, err
	}
	if len(detectedSecrets) > 0 {
		b := strings.Builder{}
		b.WriteString("you are about to publish sensitive data within your OCI artifact.\n" +
			"please double check that you are not leaking sensitive data\n")
		for _, val := range detectedSecrets {
			b.WriteString(val.Type)
			b.WriteRune('\n')
			fmt.Fprintf(&b, "%q: %s\n", val.Key, val.Value)
		}
		b.WriteString("Are you ok to publish these sensitive data?")
		confirm, err := s.backend.Prompt(ctx, b.String(), false)
		if err != nil || !confirm {
			return false, err
		}
	}
	err = s.checkEnvironmentVariables(ctx, project, options)
	if err != nil {
		return false, err
	}
	return true, nil
}

// envCheckFindings groups everything checkEnvironmentVariables surfaces to
// the user during publish pre-checks for env-related leak risks.
type envCheckFindings struct {
	// services maps service name -> findings for that service. Only services
	// with at least one finding are present.
	services map[string]*serviceEnvFindings
	// configsLiteralContent lists configs whose inline `content:` is a literal
	// (not interpolation). Sorted alphabetically. config.content is decoupled
	// from --with-env because the flag is documented as controlling environment
	// variable publishing only.
	configsLiteralContent []string
}

type serviceEnvFindings struct {
	hasEnvFile bool
	// suspiciousKeys is the set of environment variable names whose literal
	// values look sensitive, as classified by the upstream DefangLabs keyword
	// detector (password, secret, token, api_key, …). A set is used because
	// the same service may be visited across multiple compose files during
	// the extends walk; callers convert to a sorted slice via sortedKeys
	// when surfacing to the user.
	suspiciousKeys map[string]struct{}
}

// sortedSuspiciousKeys returns the suspicious env var names alphabetically
// sorted for stable output.
func (f *serviceEnvFindings) sortedSuspiciousKeys() []string {
	return slices.Sorted(maps.Keys(f.suspiciousKeys))
}

func (f *envCheckFindings) hasEnvFinding() bool {
	for _, serviceFindings := range f.services {
		if serviceFindings.hasEnvFile || len(serviceFindings.suspiciousKeys) > 0 {
			return true
		}
	}
	return false
}

// checkEnvironmentVariables walks every compose file that will be serialized
// into the OCI artifact (the top-level files plus any local extends parents)
// and prompts the user to confirm before publishing:
//
//  1. service env_file declarations and literal environment values whose key
//     name looks sensitive (password, secret, token, api_key, …) — silenced
//     by --with-env;
//  2. literal inline config.content — always prompts (decoupled from
//     --with-env, which is documented to cover env vars only).
//
// Interpolated values like "${SECRET}" or "$VAR" are preserved as placeholders
// in the published YAML and don't leak the resolved value; the keyword
// detector's value regex skips them automatically.
func (s *Service) checkEnvironmentVariables(ctx context.Context, project *types.Project, options api.PublishOptions) error {
	if len(project.ComposeFiles) == 0 {
		return nil
	}

	findings, err := collectEnvCheckFindings(ctx, project)
	if err != nil {
		return err
	}

	if !options.WithEnvironment && findings.hasEnvFinding() {
		if err := s.confirmOrCancel(ctx, buildEnvPromptMessage(findings.services)); err != nil {
			return err
		}
	}

	if len(findings.configsLiteralContent) > 0 {
		if err := s.confirmOrCancel(ctx, buildConfigContentPromptMessage(findings.configsLiteralContent)); err != nil {
			return err
		}
	}

	return nil
}

// confirmOrCancel runs an interactive yes/no prompt and returns:
//   - the prompt's error verbatim, if it failed;
//   - api.ErrCanceled if the user declined;
//   - nil if the user accepted.
func (s *Service) confirmOrCancel(ctx context.Context, message string) error {
	confirm, err := s.backend.Prompt(ctx, message, false)
	if err != nil {
		return err
	}
	if !confirm {
		return api.ErrCanceled
	}
	return nil
}

// walkPublishedComposeFiles calls fn on each compose file publish pushes, loaded
// as an unresolved model (see loadUnresolvedModel): the top-level files and, as
// processExtends does, their local extends parents.
func walkPublishedComposeFiles(ctx context.Context, project *types.Project, fn func(file string, unresolved map[string]any) error) error {
	seen := map[string]struct{}{}
	queue := slices.Clone(project.ComposeFiles)
	for len(queue) > 0 {
		file := queue[0]
		queue = queue[1:]
		if _, ok := seen[file]; ok {
			continue
		}
		seen[file] = struct{}{}

		unresolved, err := loadUnresolvedModel(ctx, project, file)
		if err != nil {
			return fmt.Errorf("failed to load compose file %s: %w", file, err)
		}

		for _, service := range modelEntries(unresolved, "services") {
			if parent := localExtendsParent(service); parent != "" {
				queue = append(queue, parent)
			}
		}
		if err := fn(file, unresolved); err != nil {
			return err
		}
	}
	return nil
}

// collectEnvCheckFindings aggregates per-service and per-config findings over
// the published compose files.
func collectEnvCheckFindings(ctx context.Context, project *types.Project) (*envCheckFindings, error) {
	findings := &envCheckFindings{services: map[string]*serviceEnvFindings{}}
	literalCfgs := map[string]struct{}{}
	keywordDetector := keyword.NewDetector("0")

	err := walkPublishedComposeFiles(ctx, project, func(_ string, unresolved map[string]any) error {
		for name, service := range modelEntries(unresolved, "services") {
			recordEnvFindings(findings.services, keywordDetector, name, service)
		}
		for name, job := range modelEntries(unresolved, "jobs") {
			// jobs carry environment/env_file like services: same leak surface
			recordEnvFindings(findings.services, keywordDetector, name, job)
		}
		for name, config := range modelEntries(unresolved, "configs") {
			// config.environment is a variable *name* (only the name is
			// published, not its resolved value) so it is not a leak. Inline
			// config.content is what ends up in the artifact. compose-go
			// enforces that file, environment, and content are mutually
			// exclusive. The map key is the name as written in the compose
			// file, which is more helpful than the project-namespaced one
			// when surfaced to the user.
			if content, _ := config["content"].(string); content != "" && configContentLooksLiteral(content, keywordDetector) {
				literalCfgs[name] = struct{}{}
			}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}

	if len(literalCfgs) > 0 {
		findings.configsLiteralContent = slices.Sorted(maps.Keys(literalCfgs))
	}
	return findings, nil
}

// recordEnvFindings records the env_file declaration and the suspicious
// environment values of a service or job, as found in the unresolved model.
// The spec must come from loadUnresolvedModel: it relies on canonicalizeModel
// having decoded its environment, and on compose-go having canonicalized its
// env_file. A raw spec would be read as empty, hiding every finding.
func recordEnvFindings(services map[string]*serviceEnvFindings, detector secrets.Detector, name string, spec map[string]any) {
	environment, _ := spec["environment"].(types.MappingWithEquals)
	envValues := map[string]string{}
	for key, value := range environment {
		if value == nil {
			continue
		}
		envValues[key] = replaceDollarEscape(*value)
	}
	envFiles, _ := spec["env_file"].([]any)

	hits, _ := detector.ScanMap(envValues)
	if len(hits) == 0 && len(envFiles) == 0 {
		return
	}

	f := services[name]
	if f == nil {
		f = &serviceEnvFindings{suspiciousKeys: map[string]struct{}{}}
		services[name] = f
	}
	if len(envFiles) > 0 {
		f.hasEnvFile = true
	}
	for _, hit := range hits {
		f.suspiciousKeys[hit.Key] = struct{}{}
	}
}

// configContentLooksLiteral returns true when the inline config.content has
// a literal portion that would be published as-is, leaking the value to
// consumers of the OCI artifact.
//
// We piggyback on the keyword detector's value regex (`[^${\s].+[^}\s]`) by
// passing a fake "password" key to ScanMap — the regex isn't exported
// directly, only via the key+value match path. The regex excludes values
// starting with `$` (`${VAR}`/`$VAR` interpolation), ending with `}`
// (templates like `key=${SECRET}`), or shorter than 3 chars, which neatly
// matches our notion of "looks like a template, not a literal".
func configContentLooksLiteral(content string, detector secrets.Detector) bool {
	hits, _ := detector.ScanMap(map[string]string{"password": replaceDollarEscape(content)})
	return len(hits) > 0
}

// replaceDollarEscape substitutes the compose-spec `$$` escape (which
// represents a literal `$` in the resolved value) with a placeholder. The
// placeholder is `X` rather than `$` because the keyword detector's value
// regex excludes any value beginning with `$`; using `$` would mask the
// literal we're trying to flag. Any non-special char would do — we picked
// `X` for readability.
func replaceDollarEscape(value string) string {
	return strings.ReplaceAll(value, "$$", "X")
}

// localExtendsParent returns the path of an extends parent file that exists on
// disk, or "" when the service does not extend or extends a remote resource.
func localExtendsParent(service map[string]any) string {
	extends, _ := service["extends"].(map[string]any)
	file, _ := extends["file"].(string)
	if file == "" {
		return ""
	}
	if _, err := os.Stat(file); err != nil {
		return ""
	}
	return file
}

func buildEnvPromptMessage(services map[string]*serviceEnvFindings) string {
	var b strings.Builder
	b.WriteString("you are about to publish env-related declarations within your OCI artifact.\n")
	b.WriteString("env_file paths and literal values for sensitive-looking keys are embedded as-is in the published YAML;\n")
	b.WriteString("interpolated values like \"${VAR}\" are kept symbolic and have already been excluded.\n")
	for _, name := range slices.Sorted(maps.Keys(services)) {
		f := services[name]
		// name may be a service or a job: findings.services carries both.
		if f.hasEnvFile {
			fmt.Fprintf(&b, "  %q: env_file declared\n", name)
		}
		if keys := f.sortedSuspiciousKeys(); len(keys) > 0 {
			quoted := make([]string, len(keys))
			for i, k := range keys {
				quoted[i] = strconv.Quote(k)
			}
			fmt.Fprintf(&b, "  %q: literal value for %s\n", name, strings.Join(quoted, ", "))
		}
	}
	b.WriteString("Use --with-env to silence this prompt and always publish env declarations.\n")
	b.WriteString("Are you ok to publish these env declarations?")
	return b.String()
}

func buildConfigContentPromptMessage(configs []string) string {
	var b strings.Builder
	b.WriteString("you are about to publish literal inline config content within your OCI artifact.\n")
	for _, name := range configs {
		fmt.Fprintf(&b, "  config %q\n", name)
	}
	b.WriteString("Are you ok to publish these config contents?")
	return b.String()
}

// loadUnresolvedModel loads a single compose file as a raw model, with
// interpolation and environment resolution skipped, so callers can inspect raw
// user-provided values. The model is deliberately not converted to a
// types.Project: a value like "${PORT:-3000}:3000" stays a string until it is
// interpolated, and cannot be decoded as a port, a size or a number.
// Used by both walkPublishedComposeFiles and composeFileAsByteReader.
//
// The model is canonicalized (see canonicalizeModel), so that the list and
// string forms ("KEY=value", "cmd --opt") are inspected and scanned like the
// map and argv forms.
func loadUnresolvedModel(ctx context.Context, project *types.Project, filePath string) (map[string]any, error) {
	model, err := loader.LoadModelWithContext(ctx, types.ConfigDetails{
		WorkingDir:  project.WorkingDir,
		Environment: project.Environment,
		ConfigFiles: []types.ConfigFile{{Filename: filePath}},
	}, func(options *loader.Options) {
		options.SkipValidation = true
		options.SkipExtends = true
		options.SkipConsistencyCheck = true
		options.ResolvePaths = true
		// SkipInclude mirrors processFile: include directives stay symbolic in
		// the published artifact, so included content must not be inspected
		// here either (otherwise we'd flag literals that never ship).
		options.SkipInclude = true
		options.SkipInterpolation = true
		options.SkipResolveEnvironment = true
		options.Profiles = project.Profiles
	})
	if err != nil {
		return nil, err
	}
	if _, err := canonicalizeModel(model, reflect.TypeFor[types.Project]()); err != nil {
		return nil, err
	}
	return model, nil
}

// canonicalTypes are the compose-go types whose list ("KEY=value") and string
// ("cmd --opt") forms the secret scanner cannot read: it only matches key/value
// pairs and command tokens. They are decoded with compose-go's own decoders.
// Any other type is left as written, as decoding it would fail on a value that
// is still a variable.
var canonicalTypes = []reflect.Type{
	reflect.TypeFor[types.Mapping](),
	reflect.TypeFor[types.MappingWithEquals](),
	reflect.TypeFor[types.Labels](),
	reflect.TypeFor[types.ShellCommand](),
}

// canonicalizeModel walks a raw model along the compose-go type that describes
// it, and rewrites in place the fields of canonicalTypes to their canonical
// form. Following the types rather than key names keeps what users name
// (services, labels, extensions...) from being mistaken for fields.
func canonicalizeModel(node any, t reflect.Type) (any, error) {
	for t.Kind() == reflect.Pointer {
		t = t.Elem()
	}
	if slices.Contains(canonicalTypes, t) {
		return decodeCanonical(node, t)
	}
	switch n := node.(type) {
	case map[string]any:
		return node, canonicalizeFields(n, t)
	case []any:
		if t.Kind() != reflect.Slice {
			break
		}
		for i, item := range n {
			canonical, err := canonicalizeModel(item, t.Elem())
			if err != nil {
				return nil, err
			}
			n[i] = canonical
		}
	}
	return node, nil
}

// canonicalizeFields canonicalizes the values of a mapping, typed either as a
// struct (one type per field) or as a map (one type for all the values).
func canonicalizeFields(node map[string]any, t reflect.Type) error {
	var fields map[string]reflect.Type
	switch t.Kind() {
	case reflect.Struct:
		fields = fieldTypes(t)
	case reflect.Map:
	default:
		return nil
	}
	for key, value := range node {
		field, ok := fields[key]
		if t.Kind() == reflect.Map {
			field, ok = t.Elem(), true
		}
		if !ok {
			continue
		}
		canonical, err := canonicalizeModel(value, field)
		if err != nil {
			return err
		}
		node[key] = canonical
	}
	return nil
}

// decodeCanonical decodes a value of one of the canonicalTypes.
func decodeCanonical(node any, t reflect.Type) (any, error) {
	switch node.(type) {
	case string, []any, map[string]any:
		decoded := reflect.New(t)
		err := decoded.Interface().(interface{ DecodeMapstructure(any) error }).DecodeMapstructure(node)
		return decoded.Elem().Interface(), err
	}
	return node, nil // a null value (`environment:` left empty)
}

// fieldTypes maps the YAML key of each field of a compose-go struct to its
// type, following the inline (embedded) structs.
func fieldTypes(t reflect.Type) map[string]reflect.Type {
	fields := map[string]reflect.Type{}
	for i := range t.NumField() {
		field := t.Field(i)
		name, options, _ := strings.Cut(field.Tag.Get("yaml"), ",")
		switch {
		case name == "-":
		case strings.Contains(options, "inline") && field.Type.Kind() == reflect.Struct:
			maps.Copy(fields, fieldTypes(field.Type))
		case name != "":
			fields[name] = field.Type
		}
	}
	return fields
}

// modelEntries returns the named entries of a top-level section of a raw
// model (services, jobs, configs, …), ignoring any that is not a mapping.
func modelEntries(model map[string]any, section string) map[string]map[string]any {
	entries := map[string]map[string]any{}
	raw, _ := model[section].(map[string]any)
	for name, entry := range raw {
		if spec, ok := entry.(map[string]any); ok {
			entries[name] = spec
		}
	}
	return entries
}

func envFileLayers(files map[string]string) []v1.Descriptor {
	var layers []v1.Descriptor
	for file, hash := range files {
		f, err := os.ReadFile(file)
		if err != nil {
			// if we can't read the file, skip to the next one
			continue
		}
		layerDescriptor := oci.DescriptorForEnvFile(hash, f)
		layers = append(layers, layerDescriptor)
	}
	return layers
}

func (s *Service) checkOnlyBuildSection(project *types.Project) (bool, error) {
	errorList := []string{}
	for _, service := range project.Services {
		if service.Image == "" && service.Build != nil {
			errorList = append(errorList, service.Name)
		}
	}
	for name, job := range project.Jobs {
		if job.Image == "" && job.Build != nil {
			errorList = append(errorList, name)
		}
	}
	if len(errorList) > 0 {
		var errMsg strings.Builder
		errMsg.WriteString("your Compose stack cannot be published as it only contains a build section for service(s):\n")
		for _, serviceInError := range errorList {
			fmt.Fprintf(&errMsg, "- %q\n", serviceInError)
		}
		return false, errors.New(errMsg.String())
	}
	return true, nil
}

func (s *Service) checkForBindMount(project *types.Project) map[string][]types.ServiceVolumeConfig {
	allFindings := map[string][]types.ServiceVolumeConfig{}
	record := func(name string, volumes []types.ServiceVolumeConfig) {
		bindMounts := []types.ServiceVolumeConfig{}
		for _, volume := range volumes {
			if volume.Type == types.VolumeTypeBind {
				bindMounts = append(bindMounts, volume)
			}
		}
		if len(bindMounts) > 0 {
			allFindings[name] = bindMounts
		}
	}
	for serviceName, config := range project.Services {
		record(serviceName, config.Volumes)
	}
	for name, job := range project.Jobs {
		record(name, job.Volumes)
	}
	return allFindings
}

func (s *Service) checkForSensitiveData(ctx context.Context, project *types.Project) ([]secrets.DetectedSecret, error) {
	var allFindings []secrets.DetectedSecret
	scan := scanner.NewDefaultScanner()
	// Comments are also scanned as plain text, see scanComposeFileComments
	textConfig := scanner.NewConfigWithDefaults()
	textConfig.Transformers = nil
	textScan, err := scanner.NewScannerFromConfig(textConfig)
	if err != nil {
		return nil, err
	}

	// Check all compose files publish pushes, extends parents included
	err = walkPublishedComposeFiles(ctx, project, func(file string, _ map[string]any) error {
		in, err := composeFileAsByteReader(ctx, file, project)
		if err != nil {
			return err
		}

		findings, err := scan.ScanReader(in)
		if err != nil {
			return fmt.Errorf("failed to scan compose file %s: %w", file, err)
		}
		allFindings = append(allFindings, findings...)

		// The model above has no comments, but publish pushes the file as
		// written, comments included
		findings, err = scanComposeFileComments(scan, textScan, file, displayPath(project.WorkingDir, file))
		if err != nil {
			return err
		}
		allFindings = append(allFindings, findings...)
		return nil
	})
	if err != nil {
		return nil, err
	}

	// Check env files — jobs declare env_file like services do
	for _, service := range project.Services {
		findings, err := scanEnvFiles(scan, service.EnvFiles)
		if err != nil {
			return nil, err
		}
		allFindings = append(allFindings, findings...)
	}
	for _, job := range project.Jobs {
		findings, err := scanEnvFiles(scan, job.EnvFiles)
		if err != nil {
			return nil, err
		}
		allFindings = append(allFindings, findings...)
	}

	// Check configs defined by files
	configFiles := make([]string, 0, len(project.Configs))
	for _, config := range project.Configs {
		configFiles = append(configFiles, config.File)
	}
	findings, err := scanFiles(scan, "config", configFiles)
	if err != nil {
		return nil, err
	}
	allFindings = append(allFindings, findings...)

	// Check secrets defined by files
	secretFiles := make([]string, 0, len(project.Secrets))
	for _, secret := range project.Secrets {
		secretFiles = append(secretFiles, secret.File)
	}
	findings, err = scanFiles(scan, "secret", secretFiles)
	if err != nil {
		return nil, err
	}
	allFindings = append(allFindings, findings...)

	return allFindings, nil
}

// scanEnvFiles scans declared env files for sensitive data; a missing env
// file is only an error when the declaration requires it
func scanEnvFiles(scan secrets.Scanner, envFiles []types.EnvFile) ([]secrets.DetectedSecret, error) {
	var allFindings []secrets.DetectedSecret
	for _, envFile := range envFiles {
		if _, statErr := os.Stat(envFile.Path); statErr != nil {
			if !os.IsNotExist(statErr) {
				return nil, fmt.Errorf("failed to access env file %s: %w", envFile.Path, statErr)
			}
			if envFile.Required {
				return nil, fmt.Errorf("env file %s not found", envFile.Path)
			}
			continue
		}
		findings, err := scan.ScanFile(envFile.Path)
		if err != nil {
			return nil, fmt.Errorf("failed to scan env file %s: %w", envFile.Path, err)
		}
		allFindings = append(allFindings, findings...)
	}
	return allFindings, nil
}

// scanFiles scans file-based resources (configs, secrets) for sensitive data,
// ignoring resources not defined by a file
func scanFiles(scan secrets.Scanner, kind string, paths []string) ([]secrets.DetectedSecret, error) {
	var allFindings []secrets.DetectedSecret
	for _, path := range paths {
		if path == "" {
			continue
		}
		findings, err := scan.ScanFile(path)
		if err != nil {
			return nil, fmt.Errorf("failed to scan %s file %s: %w", kind, path, err)
		}
		allFindings = append(allFindings, findings...)
	}
	return allFindings, nil
}

// scanComposeFileComments scans the YAML comments of a compose file, which the
// scanner never sees as it parses YAML content into a key/value map first.
// Each comment is scanned both by scan, whose transformers catch secrets in
// comments that parse as a map (flow mappings, JSON, multi-line keys), and by
// textScan, which has no transformer and catches the ones that only read as
// text. Findings are deduplicated on their value and keyed with the file.
func scanComposeFileComments(scan, textScan secrets.Scanner, file, name string) ([]secrets.DetectedSecret, error) {
	content, err := os.ReadFile(file)
	if err != nil {
		return nil, err
	}
	var comments []string
	var walk func(node *yaml.Node)
	walk = func(node *yaml.Node) {
		for _, comment := range []string{node.HeadComment, node.LineComment, node.FootComment} {
			if text := uncommentYAML(comment); text != "" {
				comments = append(comments, text)
			}
		}
		for _, child := range node.Content {
			walk(child)
		}
	}
	decoder := yaml.NewDecoder(bytes.NewReader(content))
	for {
		var root yaml.Node
		if err := decoder.Decode(&root); err != nil {
			if errors.Is(err, io.EOF) {
				break
			}
			return nil, fmt.Errorf("failed to parse compose file %s: %w", file, err)
		}
		walk(&root)
	}

	var allFindings []secrets.DetectedSecret
	seen := map[string]bool{}
	for _, text := range comments {
		var findings []secrets.DetectedSecret
		for _, s := range []secrets.Scanner{scan, textScan} {
			found, err := s.Scan(text)
			if err != nil {
				return nil, fmt.Errorf("failed to scan comments of compose file %s: %w", file, err)
			}
			findings = append(findings, found...)
		}
		for _, finding := range findings {
			if seen[finding.Value] || isPartOfOtherFinding(finding, findings) {
				continue
			}
			seen[finding.Value] = true
			location := "comment in " + name
			if finding.Key != "" {
				location = fmt.Sprintf("%s (%s)", finding.Key, location)
			}
			finding.Key = location
			allFindings = append(allFindings, finding)
		}
	}
	return allFindings, nil
}

// isPartOfOtherFinding tells if the value of finding is a strict part of the
// value of another finding, like a line of a private key the text scanner
// reports on its own as a high entropy string
func isPartOfOtherFinding(finding secrets.DetectedSecret, findings []secrets.DetectedSecret) bool {
	for _, other := range findings {
		if len(other.Value) > len(finding.Value) && strings.Contains(other.Value, finding.Value) {
			return true
		}
	}
	return false
}

// displayPath returns file relative to the project working directory when it
// is inside it, so the prompt doesn't show long absolute paths
func displayPath(workingDir, file string) string {
	rel, err := filepath.Rel(workingDir, file)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return file
	}
	return rel
}

// uncommentYAML strips the leading `#` markers of each line of a YAML comment
func uncommentYAML(comment string) string {
	lines := strings.Split(comment, "\n")
	for i, line := range lines {
		lines[i] = strings.TrimLeft(strings.TrimSpace(line), "# \t")
	}
	return strings.TrimSpace(strings.Join(lines, "\n"))
}

func composeFileAsByteReader(ctx context.Context, filePath string, project *types.Project) (io.Reader, error) {
	base, err := loadUnresolvedModel(ctx, project, filePath)
	if err != nil {
		return nil, fmt.Errorf("failed to load compose file %s: %w", filePath, err)
	}
	in, err := yaml.Marshal(base)
	if err != nil {
		return nil, err
	}
	return bytes.NewBuffer(in), nil
}
