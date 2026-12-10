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

package build

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/compose-spec/compose-go/v2/types"
	"github.com/docker/cli/cli-plugins/manager"
	"github.com/moby/moby/client/pkg/versions"

	"github.com/docker/compose/v5/pkg/api"
	"github.com/docker/compose/v5/pkg/utils"
)

// policyExtension is the build extension holding the policies bake evaluates
// on the inputs of the service build, mirroring bake's `policy` attribute.
const policyExtension = "x-policy"

// bakePolicy is one entry of the bake `policy` attribute. The options are
// pointers so that an explicit `false` is passed to bake as such.
type bakePolicy struct {
	Filename string `json:"filename,omitempty"`
	Reset    *bool  `json:"reset,omitempty"`
	Disabled *bool  `json:"disabled,omitempty"`
	Strict   *bool  `json:"strict,omitempty"`
	LogLevel string `json:"log-level,omitempty"`
}

// servicePolicies returns the bake policies declared by the build.x-policy
// extension of a build. Each entry is either a file name or an object with
// the options of bake's `policy` attribute. Bake only reads a policy file from
// the build context, so file names are resolved against it and may not leave it.
func servicePolicies(build types.BuildConfig) ([]bakePolicy, error) {
	raw, ok := build.Extensions[policyExtension]
	if !ok {
		return nil, nil
	}
	entries, ok := raw.([]any)
	if !ok {
		return nil, fmt.Errorf("build.%s must be a list", policyExtension)
	}
	if len(entries) > 0 && isRemoteContext(build.Context) {
		return nil, fmt.Errorf("build.%s is not supported with the build context %q", policyExtension, build.Context)
	}

	policies := make([]bakePolicy, 0, len(entries))
	for i, entry := range entries {
		policy, err := decodePolicy(entry)
		if err == nil && policy.Filename != "" {
			policy.Filename, err = resolvePolicyFile(build.Context, policy.Filename)
		}
		if err != nil {
			return nil, fmt.Errorf("build.%s[%d]: %w", policyExtension, i, err)
		}
		policies = append(policies, policy)
	}
	return policies, nil
}

// decodePolicy reads a build.x-policy entry. Unknown keys are rejected: the
// extension is not covered by the Compose schema, and a misspelled option such
// as `strcit` would otherwise be dropped silently.
func decodePolicy(entry any) (bakePolicy, error) {
	if filename, ok := entry.(string); ok {
		if filename == "" {
			return bakePolicy{}, errors.New("empty policy file name")
		}
		return bakePolicy{Filename: filename}, nil
	}
	if options, ok := entry.(map[string]any); ok {
		entry = castPolicyBooleans(options)
	}
	data, err := json.Marshal(entry)
	if err != nil {
		return bakePolicy{}, err
	}
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	var policy bakePolicy
	if err := decoder.Decode(&policy); err != nil {
		return bakePolicy{}, err
	}
	// An entry that sets nothing, e.g. a file name interpolated to an empty
	// string, would silently apply no policy.
	if policy == (bakePolicy{}) {
		return bakePolicy{}, errors.New("empty policy entry")
	}
	return policy, nil
}

// castPolicyBooleans returns a copy of an entry whose boolean options are parsed
// from strings: compose-go only casts the attributes of the spec, so an
// interpolated `strict: ${STRICT:-true}` reaches us as a string.
func castPolicyBooleans(entry map[string]any) map[string]any {
	cast := maps.Clone(entry)
	for _, option := range []string{"reset", "disabled", "strict"} {
		if value, ok := cast[option].(string); ok {
			cast[option] = utils.StringToBool(value)
		}
	}
	return cast
}

// resolvePolicyFile returns the absolute path of a policy file of the build
// context, and fails when the file is outside of it.
func resolvePolicyFile(contextDir, name string) (string, error) {
	resolved := name
	if !filepath.IsAbs(resolved) {
		resolved = filepath.Join(contextDir, resolved)
	}
	resolved = filepath.Clean(resolved)
	rel, err := filepath.Rel(contextDir, resolved)
	if err != nil || !filepath.IsLocal(rel) {
		return "", fmt.Errorf("policy file %q must be inside the build context %q", name, contextDir)
	}
	return resolved, nil
}

// usesPolicy tells whether the builds evaluate a policy, declared by a service or on the command line.
func usesPolicy(services types.Services, options api.BuildOptions) bool {
	if len(options.Policy) > 0 {
		return true
	}
	for _, service := range services {
		if service.Build == nil {
			continue
		}
		if _, ok := service.Build.Extensions[policyExtension]; ok {
			return true
		}
	}
	return false
}

// checkPolicySupport fails when buildx is too old to evaluate build policies.
func checkPolicySupport(buildxVersion string) error {
	if versions.LessThan(strings.TrimPrefix(buildxVersion, "v"), buildxPolicyMinVersion) {
		return fmt.Errorf("build policies require buildx %s or later", buildxPolicyMinVersion)
	}
	return nil
}

var buildkitVersionLine = regexp.MustCompile(`(?m)^\s*BuildKit version:\s*(\S+)`)

// BuildKitVersions returns the versions of BuildKit listed, one per node, by the
// output of `docker buildx inspect`.
func BuildKitVersions(inspect string) []string {
	var found []string
	for _, match := range buildkitVersionLine.FindAllStringSubmatch(inspect, -1) {
		found = append(found, match[1])
	}
	return found
}

// checkBuildKitPolicySupport fails when a node of the builder runs a BuildKit that
// ignores build policies, which would let the build through unchecked. A version
// that cannot be read is not a reason to refuse the build.
func checkBuildKitPolicySupport(inspect string) error {
	for _, version := range BuildKitVersions(inspect) {
		release, _, _ := strings.Cut(strings.TrimPrefix(version, "v"), "-")
		release, _, _ = strings.Cut(release, "+")
		if versions.LessThan(release, buildkitPolicyMinVersion) {
			return fmt.Errorf("build policies require BuildKit %s or later, but the builder runs BuildKit %s", buildkitPolicyMinVersion, version)
		}
	}
	return nil
}

// checkBuilderPolicySupport inspects the builder bake is going to use, the
// current one when builder is empty, and checks the BuildKit it runs.
func (s *Service) checkBuilderPolicySupport(ctx context.Context, buildx *manager.Plugin, builder string) error {
	args := []string{"inspect", "--bootstrap"}
	if builder != "" {
		args = append(args, "--builder", builder)
	}
	cmd := exec.CommandContext(ctx, buildx.Path, args...)
	if err := s.backend.PrepareShellOut(ctx, types.NewMapping(os.Environ()), cmd); err != nil {
		return err
	}
	endpoint, cleanup, err := s.backend.PropagateDockerEndpoint()
	if err != nil {
		return err
	}
	defer cleanup()
	cmd.Env = append(cmd.Env, endpoint...)

	out, err := cmd.Output()
	if err != nil {
		if exitErr := (&exec.ExitError{}); errors.As(err, &exitErr) && len(exitErr.Stderr) > 0 {
			return fmt.Errorf("failed to inspect the builder: %s", strings.TrimSpace(string(exitErr.Stderr)))
		}
		return fmt.Errorf("failed to inspect the builder: %w", err)
	}
	return checkBuildKitPolicySupport(string(out))
}
