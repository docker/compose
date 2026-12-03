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

package images

import (
	"context"
	"errors"
	"io"
	"iter"
	"maps"
	"slices"
	"sort"
	"sync"
	"testing"
	"time"

	"github.com/compose-spec/compose-go/v2/types"
	cerrdefs "github.com/containerd/errdefs"
	"github.com/containerd/platforms"
	"github.com/moby/moby/api/types/image"
	"github.com/moby/moby/api/types/jsonstream"
	"github.com/moby/moby/client"
	"go.uber.org/mock/gomock"
	"gotest.tools/v3/assert"

	"github.com/docker/compose/v5/pkg/api"
	"github.com/docker/compose/v5/pkg/mocks"
)

// scheduledDependentImages runs addDependentImagePulls and returns the dependent
// image (hook, volume) references it scheduled for pull, sorted for
// deterministic assertions.
func scheduledDependentImages(t *testing.T, project *types.Project, present map[string]api.ImageSummary) []string {
	t.Helper()
	needPull := map[string]types.ServiceConfig{}
	schedule := newPullSchedule(project)
	// Seed the schedule with the service images, as PullRequired does
	// before calling addDependentImagePulls.
	for _, service := range project.Services {
		schedule.claim(service)
	}
	if err := addDependentImagePulls(project, present, needPull, schedule); err != nil {
		t.Fatal(err)
	}
	var images []string
	for _, s := range needPull {
		images = append(images, s.Image)
	}
	sort.Strings(images)
	return images
}

func serviceWithHook(name, img, policy string) types.ServiceConfig {
	return types.ServiceConfig{
		Name: name,

		PreStart: []types.PreStartHook{{ContainerSpec: types.ContainerSpec{Image: "init:latest"}}}, ContainerSpec: types.ContainerSpec{
			Image:      img,
			PullPolicy: policy,
		},
	}
}

func serviceWithImageVolume(policy, source string) types.ServiceConfig {
	return types.ServiceConfig{
		Name: "web",
		ContainerSpec: types.ContainerSpec{
			Image:      "web:1",
			PullPolicy: policy,
			Volumes:    []types.ServiceVolumeConfig{{Type: types.VolumeTypeImage, Source: source, Target: "/data"}},
		},
	}
}

// TestAddDependentImagePulls_AlwaysForcesPresentHook covers the docker-agent
// finding: `pull_policy: always` must re-pull a hook image even when it is
// already present locally, mirroring how the service image is force-pulled.
func TestAddDependentImagePulls_AlwaysForcesPresentHook(t *testing.T) {
	project := &types.Project{
		Name:     "demo",
		Services: types.Services{"web": serviceWithHook("web", "web:latest", types.PullPolicyAlways)},
	}
	present := map[string]api.ImageSummary{"init:latest": {ID: "sha256:present"}}

	assert.DeepEqual(t, scheduledDependentImages(t, project, present), []string{"init:latest"})
}

// TestAddDependentImagePulls_MissingPolicySkipsPresentHook verifies a present hook
// image is not re-pulled under the default (pull-if-missing) behavior.
func TestAddDependentImagePulls_MissingPolicySkipsPresentHook(t *testing.T) {
	project := &types.Project{
		Name:     "demo",
		Services: types.Services{"web": serviceWithHook("web", "web:latest", types.PullPolicyMissing)},
	}
	present := map[string]api.ImageSummary{"init:latest": {ID: "sha256:present"}}

	assert.Equal(t, len(scheduledDependentImages(t, project, present)), 0)
}

// TestAddDependentImagePulls_MissingPolicyPullsAbsentHook verifies an absent hook
// image is pulled under the default policy.
func TestAddDependentImagePulls_MissingPolicyPullsAbsentHook(t *testing.T) {
	project := &types.Project{
		Name:     "demo",
		Services: types.Services{"web": serviceWithHook("web", "web:latest", types.PullPolicyMissing)},
	}

	assert.DeepEqual(t, scheduledDependentImages(t, project, map[string]api.ImageSummary{}), []string{"init:latest"})
}

// TestAddDependentImagePulls_NeverSkips verifies `pull_policy: never` never
// schedules a hook pull, even for an absent image.
func TestAddDependentImagePulls_NeverSkips(t *testing.T) {
	project := &types.Project{
		Name:     "demo",
		Services: types.Services{"web": serviceWithHook("web", "web:latest", types.PullPolicyNever)},
	}

	assert.Equal(t, len(scheduledDependentImages(t, project, map[string]api.ImageSummary{})), 0)
}

// fakePullResponse is an empty, already-complete pull stream.
type fakePullResponse struct{}

func (fakePullResponse) Read([]byte) (int, error) { return 0, io.EOF }
func (fakePullResponse) Close() error             { return nil }
func (fakePullResponse) Wait(context.Context) error {
	return nil
}

func (fakePullResponse) JSONMessages(context.Context) iter.Seq2[jsonstream.Message, error] {
	return func(func(jsonstream.Message, error) bool) {}
}

// TestPullServiceImageUsesContentDigest verifies the pull path resolves the
// pulled image's identity with the same contentDigest scheme
// getLocalImagesDigests uses for already-local images. Both values feed the
// com.docker.compose.image label that detects stale containers, so when the
// pull path returned the raw inspect ID instead (the index digest, under the
// containerd store with a tag@digest ref), the first up after the pulling up
// saw a phantom image change and recreated every container once.
func TestPullRequiredImagesUsesContentDigest(t *testing.T) {
	mockCtrl := gomock.NewController(t)
	defer mockCtrl.Finish()
	mockAPI, tested := newTestService(t, mockCtrl, "1.48")

	ref := "foo:1@sha256:aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	// two services pull the same image (e.g. for different platforms): the
	// shared summary digest is resolved once, after all pulls completed, so
	// it cannot depend on pull completion order
	mockAPI.EXPECT().
		ImagePull(anyCancellableContext(), ref, gomock.Any()).
		Return(fakePullResponse{}, nil).
		Times(2)
	inspect := image.InspectResponse{
		ID: "sha256:index",
		Manifests: []image.ManifestSummary{
			imageManifest("sha256:image", "amd64", true),
			attestationManifest(),
		},
	}
	mockAPI.EXPECT().
		ImageInspect(anyCancellableContext(), ref, gomock.Any()).
		Return(client.ImageInspectResult{InspectResponse: inspect}, nil).
		Times(1)

	project := &types.Project{
		Name: "demo",
		Services: types.Services{
			"web":    {Name: "web", ContainerSpec: types.ContainerSpec{Image: ref}},
			"pinned": {Name: "pinned", ContainerSpec: types.ContainerSpec{Image: ref, Platform: "linux/amd64"}},
		},
	}
	images := map[string]api.ImageSummary{}
	err := tested.PullRequired(t.Context(), project, images, true)
	assert.NilError(t, err)
	assert.Equal(t, images[ref].ID, "sha256:image")
}

// pullRequestsOf runs the pull of a project, through `up` (PullRequired)
// or through `compose pull`, against an engine which has none of its images,
// and returns the pull requests it sent, as `image` or `image@platform`.
func pullRequestsOf(t *testing.T, command string, project *types.Project) []string {
	t.Helper()
	requests, err := pullWith(t, command, project, nil, nil, api.PullOptions{})
	assert.NilError(t, err)
	return requests
}

// `up` and `compose pull` pull what a project needs the same way: an image is
// pulled once however many services use it, and once for each platform when
// services want it for several.
func TestPullRequestsOfUpAndPullAreTheSame(t *testing.T) {
	service := func(name, image, platform string, hooks ...string) types.ServiceConfig {
		svc := types.ServiceConfig{Name: name, ContainerSpec: types.ContainerSpec{Image: image, Platform: platform}}
		for _, hook := range hooks {
			svc.PreStart = append(svc.PreStart, types.PreStartHook{ContainerSpec: types.ContainerSpec{Image: hook}})
		}
		return svc
	}
	for name, tc := range map[string]struct {
		services        []types.ServiceConfig
		defaultPlatform string
		want            []string
	}{
		"services sharing an image pull it once": {
			services: []types.ServiceConfig{service("a", "shared:1", ""), service("b", "shared:1", ""), service("c", "shared:1", "")},
			want:     []string{"shared:1"},
		},
		"services sharing an image and a platform pull it once": {
			services: []types.ServiceConfig{service("a", "shared:1", "linux/amd64"), service("b", "shared:1", "linux/amd64")},
			want:     []string{"shared:1@linux/amd64"},
		},
		"services sharing an image for distinct platforms pull it for each": {
			services: []types.ServiceConfig{service("a", "shared:1", ""), service("b", "shared:1", "linux/amd64"), service("c", "shared:1", "linux/arm64")},
			want:     []string{"shared:1", "shared:1@linux/amd64", "shared:1@linux/arm64"},
		},
		"a platform which is the default one is shared with the services which have none": {
			services:        []types.ServiceConfig{service("a", "shared:1", ""), service("b", "shared:1", "linux/amd64")},
			defaultPlatform: "linux/amd64",
			want:            []string{"shared:1@linux/amd64"},
		},
		// a hook container has no platform of its own: its image is the one of the default platform
		"a hook image which is the image of a service pinned to a platform is pulled for the default one": {
			services: []types.ServiceConfig{service("a", "one:1", "linux/arm64"), service("b", "two:1", "", "one:1")},
			want:     []string{"one:1", "one:1@linux/arm64", "two:1"},
		},
		"services with distinct images pull each": {
			services: []types.ServiceConfig{service("a", "one:1", ""), service("b", "two:1", "")},
			want:     []string{"one:1", "two:1"},
		},
		"a hook image shared by services is pulled once": {
			services: []types.ServiceConfig{service("a", "one:1", "", "init:1"), service("b", "two:1", "", "init:1")},
			want:     []string{"init:1", "one:1", "two:1"},
		},
		"a hook image which is the image of another service is pulled once": {
			services: []types.ServiceConfig{service("a", "one:1", "", "two:1"), service("b", "two:1", "")},
			want:     []string{"one:1", "two:1"},
		},
	} {
		t.Run(name, func(t *testing.T) {
			project := &types.Project{Name: "demo", Services: types.Services{}, Environment: types.Mapping{}}
			if tc.defaultPlatform != "" {
				project.Environment["DOCKER_DEFAULT_PLATFORM"] = tc.defaultPlatform
			}
			for _, svc := range tc.services {
				project.Services[svc.Name] = svc
			}
			for _, command := range []string{"up", "pull"} {
				t.Run(command, func(t *testing.T) {
					assert.DeepEqual(t, pullRequestsOf(t, command, project), tc.want)
				})
			}
		})
	}
}

// pullWith runs a project's pull, through `up` (PullRequired) or through
// `compose pull`, against an engine which holds the `present` images, and the
// ones it pulls, and refuses to pull the `failing` ones. It returns the pull
// requests it sent, sorted, as `image` or `image@platform`, and the error of
// the command.
func pullWith(t *testing.T, command string, project *types.Project, present, failing []string, opts api.PullOptions) ([]string, error) {
	t.Helper()
	mockCtrl := gomock.NewController(t)
	defer mockCtrl.Finish()
	local := map[string]api.ImageSummary{}
	for _, ref := range present {
		local[ref] = api.ImageSummary{ID: "sha256:image", Repository: ref, LastTagTime: time.Now()}
	}
	mockAPI := mocks.NewMockAPIClient(mockCtrl)
	tested := New(&fakeBackend{apiClient: mockAPI, version: "1.48", local: local})

	var (
		mu     sync.Mutex
		pulled []string
		asked  []string
	)
	mockAPI.EXPECT().
		ImagePull(anyCancellableContext(), gomock.Any(), gomock.Any()).
		DoAndReturn(func(_ context.Context, ref string, options client.ImagePullOptions) (client.ImagePullResponse, error) {
			mu.Lock()
			defer mu.Unlock()
			request := ref
			if len(options.Platforms) > 0 {
				request = ref + "@" + platforms.Format(options.Platforms[0])
			}
			asked = append(asked, request)
			if slices.Contains(failing, ref) {
				return nil, errors.New("pull access denied")
			}
			pulled = append(pulled, ref)
			return fakePullResponse{}, nil
		}).
		AnyTimes()
	mockAPI.EXPECT().
		ImageInspect(anyCancellableContext(), gomock.Any(), gomock.Any()).
		DoAndReturn(func(_ context.Context, ref string, _ ...client.ImageInspectOption) (client.ImageInspectResult, error) {
			mu.Lock()
			defer mu.Unlock()
			if !slices.Contains(present, ref) && !slices.Contains(pulled, ref) {
				return client.ImageInspectResult{}, cerrdefs.ErrNotFound
			}
			return client.ImageInspectResult{InspectResponse: image.InspectResponse{
				ID:        "sha256:index",
				Manifests: []image.ManifestSummary{imageManifest("sha256:image", "amd64", true)},
			}}, nil
		}).
		AnyTimes()

	var err error
	switch command {
	case "up":
		err = tested.PullRequired(t.Context(), project, maps.Clone(local), true)
	case "pull":
		opts.Quiet = true
		err = tested.Pull(t.Context(), project, opts)
	default:
		t.Fatalf("unknown command %q", command)
	}
	sort.Strings(asked)
	return asked, err
}

// `up` and `compose pull` pull the image of a `type: image` volume once, however
// many services, volumes and hooks use it, and only for the services of the
// project: one which is not selected is left alone.
func TestPullRequestsOfUpAndPullIncludeImageVolumes(t *testing.T) {
	volume := func(source string) types.ServiceVolumeConfig {
		return types.ServiceVolumeConfig{Type: types.VolumeTypeImage, Source: source, Target: "/data"}
	}
	service := func(name, image string, volumes ...types.ServiceVolumeConfig) types.ServiceConfig {
		return types.ServiceConfig{Name: name, ContainerSpec: types.ContainerSpec{Image: image, Volumes: volumes}}
	}
	for name, tc := range map[string]struct {
		services []types.ServiceConfig
		disabled []types.ServiceConfig
		want     []string
	}{
		"a volume image is pulled": {
			services: []types.ServiceConfig{service("a", "one:1", volume("data:1"))},
			want:     []string{"data:1", "one:1"},
		},
		"a volume image shared by services and by a service image is pulled once": {
			services: []types.ServiceConfig{
				service("a", "one:1", volume("data:1")),
				service("b", "two:1", volume("data:1")),
				service("c", "data:1"),
			},
			want: []string{"data:1", "one:1", "two:1"},
		},
		"a volume image which is the image of its own service is pulled once": {
			services: []types.ServiceConfig{service("a", "one:1", volume("one:1"))},
			want:     []string{"one:1"},
		},
		"a volume image which is a hook image is pulled once": {
			services: []types.ServiceConfig{
				{
					Name:          "a",
					PreStart:      []types.PreStartHook{{ContainerSpec: types.ContainerSpec{Image: "data:1"}}},
					ContainerSpec: types.ContainerSpec{Image: "one:1", Volumes: []types.ServiceVolumeConfig{volume("data:1")}},
				},
			},
			want: []string{"data:1", "one:1"},
		},
		"volumes which are not images are ignored": {
			services: []types.ServiceConfig{service("a", "one:1",
				types.ServiceVolumeConfig{Type: types.VolumeTypeBind, Source: "/host", Target: "/bind"},
				types.ServiceVolumeConfig{Type: types.VolumeTypeVolume, Source: "named", Target: "/named"})},
			want: []string{"one:1"},
		},
		"the volume image of a service which is not selected is not pulled": {
			services: []types.ServiceConfig{service("a", "one:1", volume("data:1"))},
			disabled: []types.ServiceConfig{service("b", "two:1", volume("other:1"))},
			want:     []string{"data:1", "one:1"},
		},
	} {
		t.Run(name, func(t *testing.T) {
			project := &types.Project{Name: "demo", Services: types.Services{}, DisabledServices: types.Services{}, Environment: types.Mapping{}}
			for _, svc := range tc.services {
				project.Services[svc.Name] = svc
			}
			for _, svc := range tc.disabled {
				project.DisabledServices[svc.Name] = svc
			}
			for _, command := range []string{"up", "pull"} {
				t.Run(command, func(t *testing.T) {
					assert.DeepEqual(t, pullRequestsOf(t, command, project), tc.want)
				})
			}
		})
	}
}

// TestAddDependentImagePulls_VolumeImageFollowsServicePolicy names a behavior
// change of #13809: on `up`, the image of a `type: image` volume follows the
// pull_policy of its service, as a pre_start hook image does. It used to be pulled
// only when absent, whatever the policy: `always` now refreshes a present image,
// a daily/weekly/every_N window applies, and `never` no longer pulls an absent
// image — the container creation fails instead, as it does for a hook image.
func TestAddDependentImagePulls_VolumeImageFollowsServicePolicy(t *testing.T) {
	const source = "data:1"
	fresh := api.ImageSummary{ID: "sha256:present", LastTagTime: time.Now()}
	stale := api.ImageSummary{ID: "sha256:present", LastTagTime: time.Now().Add(-48 * time.Hour)}
	for name, tc := range map[string]struct {
		policy  string
		present map[string]api.ImageSummary
		want    []string
	}{
		"always refreshes a present image":       {types.PullPolicyAlways, map[string]api.ImageSummary{source: fresh}, []string{source}},
		"always pulls an absent image":           {types.PullPolicyAlways, nil, []string{source}},
		"missing skips a present image":          {types.PullPolicyMissing, map[string]api.ImageSummary{source: fresh}, nil},
		"missing pulls an absent image":          {types.PullPolicyMissing, nil, []string{source}},
		"never skips an absent image":            {types.PullPolicyNever, nil, nil},
		"build falls back to missing, absent":    {types.PullPolicyBuild, nil, []string{source}},
		"build falls back to missing, present":   {types.PullPolicyBuild, map[string]api.ImageSummary{source: fresh}, nil},
		"a window which is not due skips":        {"daily", map[string]api.ImageSummary{source: fresh}, nil},
		"a window which is due refreshes":        {"daily", map[string]api.ImageSummary{source: stale}, []string{source}},
		"no explicit policy skips a present one": {"", map[string]api.ImageSummary{source: fresh}, nil},
	} {
		t.Run(name, func(t *testing.T) {
			project := &types.Project{
				Name:     "demo",
				Services: types.Services{"web": serviceWithImageVolume(tc.policy, source)},
			}
			assert.DeepEqual(t, scheduledDependentImages(t, project, tc.present), tc.want)
		})
	}
}

// The same behavior change seen from `up` itself: with `pull_policy: never`, the
// absent image of a volume is not pulled any more (it used to be, whatever the
// policy of the service).
func TestPullRequiredImagesNeverSkipsAbsentVolumeImage(t *testing.T) {
	project := &types.Project{
		Name:        "demo",
		Services:    types.Services{"web": serviceWithImageVolume(types.PullPolicyNever, "data:1")},
		Environment: types.Mapping{},
	}

	requests, err := pullWith(t, "up", project, nil, nil, api.PullOptions{})
	assert.NilError(t, err)
	assert.Equal(t, len(requests), 0, "requests: %v", requests)
}

// `compose pull` interprets the pull_policy of the service for the image of its
// volumes the way it does for the service image (shouldPullImage): an explicit
// pull refreshes what has no policy, and a present `latest` tag.
func TestPullRefreshesVolumeImageByServicePolicy(t *testing.T) {
	for name, tc := range map[string]struct {
		policy  string
		source  string
		present bool
		want    bool
	}{
		"no explicit policy refreshes a present image": {"", "data:1", true, true},
		"always refreshes a present image":             {types.PullPolicyAlways, "data:1", true, true},
		"missing skips a present pinned image":         {types.PullPolicyMissing, "data:1", true, false},
		"missing refreshes a present latest tag":       {types.PullPolicyMissing, "data:latest", true, true},
		"missing pulls an absent image":                {types.PullPolicyMissing, "data:1", false, true},
		"never skips an absent image":                  {types.PullPolicyNever, "data:1", false, false},
		"never skips a present image":                  {types.PullPolicyNever, "data:1", true, false},
		"build falls back to missing, absent":          {types.PullPolicyBuild, "data:1", false, true},
		"build falls back to missing, present":         {types.PullPolicyBuild, "data:1", true, false},
	} {
		t.Run(name, func(t *testing.T) {
			project := &types.Project{
				Name:        "demo",
				Services:    types.Services{"web": serviceWithImageVolume(tc.policy, tc.source)},
				Environment: types.Mapping{},
			}
			present := []string{"web:1"}
			if tc.present {
				present = append(present, tc.source)
			}
			requests, err := pullWith(t, "pull", project, present, nil, api.PullOptions{})
			assert.NilError(t, err)
			assert.Equal(t, slices.Contains(requests, tc.source), tc.want, "requests: %v", requests)
		})
	}
}

// The image of a volume can't be built: failing to pull it fails the command,
// unless the failures are to be ignored — except when another service builds
// it, the way a service image which can be built tolerates a failed pull.
func TestPullVolumeImageFailure(t *testing.T) {
	external := func() *types.Project {
		return &types.Project{
			Name:        "demo",
			Services:    types.Services{"web": serviceWithImageVolume(types.PullPolicyAlways, "data:1")},
			Environment: types.Mapping{},
		}
	}
	// the image of the volume is built by the `tools` service, which must not
	// pull it itself for the volume image to be the one which is attempted
	built := func() *types.Project {
		return &types.Project{
			Name: "demo",
			Services: types.Services{
				"web": serviceWithImageVolume(types.PullPolicyAlways, "tools:dev"),
				"tools": {
					Name: "tools", ContainerSpec: types.ContainerSpec{Image: "tools:dev", PullPolicy: types.PullPolicyNever},
					WorkloadSpec: types.WorkloadSpec{Build: &types.BuildConfig{Context: "."}},
				},
			},
			Environment: types.Mapping{},
		}
	}

	for _, command := range []string{"up", "pull"} {
		t.Run(command, func(t *testing.T) {
			_, err := pullWith(t, command, external(), nil, []string{"data:1"}, api.PullOptions{})
			assert.ErrorContains(t, err, "pull access denied")

			requests, err := pullWith(t, command, built(), nil, []string{"tools:dev"}, api.PullOptions{})
			assert.NilError(t, err)
			assert.Assert(t, slices.Contains(requests, "tools:dev"), "requests: %v", requests)
		})
	}

	t.Run("pull --ignore-pull-failures", func(t *testing.T) {
		_, err := pullWith(t, "pull", external(), nil, []string{"data:1"}, api.PullOptions{IgnoreFailures: true})
		assert.NilError(t, err)
	})

	t.Run("pull --ignore-buildable skips an image another service builds", func(t *testing.T) {
		requests, err := pullWith(t, "pull", built(), nil, nil, api.PullOptions{IgnoreBuildable: true})
		assert.NilError(t, err)
		assert.Assert(t, !slices.Contains(requests, "tools:dev"), "requests: %v", requests)
	})
}

// TestAddDependentImagePulls_DedupsSharedHookImage verifies a hook image shared by
// several services is scheduled at most once.
func TestAddDependentImagePulls_DedupsSharedHookImage(t *testing.T) {
	project := &types.Project{
		Name: "demo",
		Services: types.Services{
			"web": serviceWithHook("web", "web:latest", types.PullPolicyMissing),
			"api": serviceWithHook("api", "api:latest", types.PullPolicyMissing),
		},
	}

	assert.DeepEqual(t, scheduledDependentImages(t, project, map[string]api.ImageSummary{}), []string{"init:latest"})
}

func TestShouldPullImage(t *testing.T) {
	present := map[string]api.ImageSummary{
		"web:1":      {LastTagTime: time.Now()},
		"web:latest": {LastTagTime: time.Now()},
		"old:1":      {LastTagTime: time.Now().Add(-48 * time.Hour)},
	}
	svc := func(image, policy string) types.ServiceConfig {
		return types.ServiceConfig{Name: "web", ContainerSpec: types.ContainerSpec{Image: image, PullPolicy: policy}}
	}

	t.Run("no explicit policy always refreshes", func(t *testing.T) {
		pull, _, err := shouldPullImage(svc("web:1", ""), present)
		assert.NilError(t, err)
		assert.Assert(t, pull)
	})

	t.Run("never and build skip", func(t *testing.T) {
		for _, policy := range []string{types.PullPolicyNever, types.PullPolicyBuild} {
			pull, _, err := shouldPullImage(svc("web:1", policy), present)
			assert.NilError(t, err)
			assert.Assert(t, !pull)
		}
	})

	t.Run("missing skips a present image", func(t *testing.T) {
		pull, _, err := shouldPullImage(svc("web:1", types.PullPolicyMissing), present)
		assert.NilError(t, err)
		assert.Assert(t, !pull)

		pull, _, err = shouldPullImage(svc("absent:1", types.PullPolicyMissing), present)
		assert.NilError(t, err)
		assert.Assert(t, pull)
	})

	t.Run("missing still refreshes a present latest tag", func(t *testing.T) {
		// deliberate exception: `latest` is expected to move, so the pull is
		// triggered anyway and the daemon's registry negotiation decides
		// (a no-op when the local image is already up to date)
		for _, image := range []string{"web:latest", "web"} {
			pull, _, err := shouldPullImage(svc(image, types.PullPolicyMissing), map[string]api.ImageSummary{
				image: {LastTagTime: time.Now()},
			})
			assert.NilError(t, err)
			assert.Assert(t, pull, "present %s must still be refreshed", image)
		}
	})

	t.Run("refresh policies are due on explicit pull", func(t *testing.T) {
		// an explicit `compose pull` is the only way to force a refresh ahead
		// of the daily/weekly/every_N window, so the window is treated as due
		pull, _, err := shouldPullImage(svc("web:1", "daily"), present)
		assert.NilError(t, err)
		assert.Assert(t, pull, "explicit pull refreshes ahead of the window")

		pull, _, err = shouldPullImage(svc("old:1", "daily"), present)
		assert.NilError(t, err)
		assert.Assert(t, pull, "image older than the window must be refreshed")

		pull, _, err = shouldPullImage(svc("absent:1", "weekly"), present)
		assert.NilError(t, err)
		assert.Assert(t, pull, "absent image must be pulled")
	})

	t.Run("invalid refresh spec errors", func(t *testing.T) {
		_, _, err := shouldPullImage(svc("web:1", "every_bogus"), present)
		assert.Assert(t, err != nil)
	})
}

// TestAddDependentImagePulls_RefreshWindow: hook images inherit the parent
// service's daily/weekly/every_N policy through the same mustPull interpreter
// as the service image, so `up` honors the refresh window for them too.
func TestAddDependentImagePulls_RefreshWindow(t *testing.T) {
	project := &types.Project{
		Name:     "demo",
		Services: types.Services{"web": serviceWithHook("web", "web:latest", "daily")},
	}

	fresh := map[string]api.ImageSummary{
		"init:latest": {ID: "sha256:present", LastTagTime: time.Now()},
	}
	assert.DeepEqual(t, scheduledDependentImages(t, project, fresh), []string(nil))

	stale := map[string]api.ImageSummary{
		"init:latest": {ID: "sha256:present", LastTagTime: time.Now().Add(-48 * time.Hour)},
	}
	assert.DeepEqual(t, scheduledDependentImages(t, project, stale), []string{"init:latest"})
}

// TestShouldPullImageProvider: a service declaring both provider: and image:
// still gets its image refreshed by an explicit pull, while a provider-only
// service is skipped.
func TestShouldPullImageProvider(t *testing.T) {
	images := map[string]api.ImageSummary{}

	pull, _, err := shouldPullImage(types.ServiceConfig{
		Name: "db",

		Provider: &types.ServiceProviderConfig{Type: "acme"}, ContainerSpec: types.ContainerSpec{Image: "db:1"},
	}, images)
	assert.NilError(t, err)
	assert.Assert(t, pull, "provider service with a declared image must be pulled")

	pull, _, err = shouldPullImage(types.ServiceConfig{
		Name:     "db",
		Provider: &types.ServiceProviderConfig{Type: "acme"},
	}, images)
	assert.NilError(t, err)
	assert.Assert(t, !pull, "provider service without image has nothing to pull")
}
