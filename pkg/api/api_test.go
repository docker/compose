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

package api

import (
	"reflect"
	"testing"

	"github.com/compose-spec/compose-go/v2/types"
	"gotest.tools/v3/assert"
)

func TestPortPublisherString(t *testing.T) {
	tests := []struct {
		name string
		pub  PortPublisher
		want string
	}{
		{"ipv4", PortPublisher{URL: "0.0.0.0", TargetPort: 80, PublishedPort: 8080, Protocol: "tcp"}, "80/tcp -> 0.0.0.0:8080"},
		{"ipv6", PortPublisher{URL: "::", TargetPort: 5060, PublishedPort: 32769, Protocol: "udp"}, "5060/udp -> [::]:32769"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.pub.String(), tt.want)
		})
	}
}

func TestRunOptionsEnvironmentMap(t *testing.T) {
	opts := RunOptions{ProcessSpec: ProcessSpec{
		Environment: []string{
			"FOO=BAR",
			"ZOT=",
			"QIX",
		},
	}}
	env := types.NewMappingWithEquals(opts.Environment)
	assert.Equal(t, *env["FOO"], "BAR")
	assert.Equal(t, *env["ZOT"], "")
	assert.Check(t, env["QIX"] == nil)
}

// Exec has no options of its own beyond the replica it targets: everything else it
// reads is the process spec it shares with Run, so no field is accepted and ignored.
func TestExecOptionsAreTheProcessSpecAndTheReplica(t *testing.T) {
	var fields []string
	for f := range reflect.TypeFor[ExecOptions]().Fields() {
		fields = append(fields, f.Name)
	}
	assert.DeepEqual(t, fields, []string{"ProcessSpec", "Index"})

	spec := ProcessSpec{Service: "web", Command: []string{"ls"}, User: "root"}
	assert.Equal(t, ExecOptions{ProcessSpec: spec}.Service, "web")
	assert.Equal(t, RunOptions{ProcessSpec: spec}.User, "root")
}

func TestGetDependentImages(t *testing.T) {
	const projectName = "demo"
	tests := []struct {
		name     string
		service  types.ServiceConfig
		expected []string
	}{
		{
			name:     "no hooks",
			service:  types.ServiceConfig{ContainerSpec: types.ContainerSpec{Image: "alpine:3.20"}},
			expected: nil,
		},
		{
			name: "pre_start hook with explicit image",
			service: types.ServiceConfig{
				PreStart: []types.PreStartHook{
					{ContainerSpec: types.ContainerSpec{Image: "alpine:3.19", Command: types.ShellCommand{"echo", "init"}}},
				}, ContainerSpec: types.ContainerSpec{Image: "alpine:3.20"},
			},
			expected: []string{"alpine:3.19"},
		},
		{
			name: "pre_start hook without image is ignored",
			service: types.ServiceConfig{
				PreStart: []types.PreStartHook{
					{ContainerSpec: types.ContainerSpec{Image: "busybox", Command: types.ShellCommand{"echo", "a"}}},
					{ContainerSpec: types.ContainerSpec{Command: types.ShellCommand{"echo", "b"}}},
				}, ContainerSpec: types.ContainerSpec{Image: "alpine:3.20"},
			},
			expected: []string{"busybox"},
		},
		{
			name: "pre_start hook reusing the service image is ignored",
			service: types.ServiceConfig{
				PreStart: []types.PreStartHook{
					{ContainerSpec: types.ContainerSpec{Image: "alpine:3.20", Command: types.ShellCommand{"echo", "same"}}},
					{ContainerSpec: types.ContainerSpec{Image: "alpine:3.19", Command: types.ShellCommand{"echo", "other"}}},
				}, ContainerSpec: types.ContainerSpec{Image: "alpine:3.20"},
			},
			expected: []string{"alpine:3.19"},
		},
		{
			name: "pre_start hook reusing the default (build) image name is ignored",
			service: types.ServiceConfig{
				Name: "web",

				PreStart: []types.PreStartHook{
					{ContainerSpec: types.ContainerSpec{Image: "demo-web", Command: types.ShellCommand{"echo", "same"}}},
				}, WorkloadSpec: types.WorkloadSpec{Build: &types.BuildConfig{Context: "."}},
			},
			expected: nil,
		},
		{
			// exec hooks carry no image at all since the container spec
			// layering: nothing to collect, by construction
			name: "post_start and pre_stop hooks are not collected",
			service: types.ServiceConfig{
				PostStart:     []types.ServiceHook{{Command: types.ShellCommand{"echo"}}},
				PreStop:       []types.ServiceHook{{Command: types.ShellCommand{"echo"}}},
				ContainerSpec: types.ContainerSpec{Image: "alpine:3.20"},
			},
			expected: nil,
		},
		{
			name: "type: image volume source is collected",
			service: types.ServiceConfig{ContainerSpec: types.ContainerSpec{
				Image:   "alpine:3.20",
				Volumes: []types.ServiceVolumeConfig{{Type: types.VolumeTypeImage, Source: "data:1", Target: "/data"}},
			}},
			expected: []string{"data:1"},
		},
		{
			name: "volumes which are not type: image are ignored",
			service: types.ServiceConfig{ContainerSpec: types.ContainerSpec{
				Image: "alpine:3.20",
				Volumes: []types.ServiceVolumeConfig{
					{Type: types.VolumeTypeBind, Source: "/host", Target: "/bind"},
					{Type: types.VolumeTypeVolume, Source: "named", Target: "/named"},
					{Type: types.VolumeTypeTmpfs, Target: "/tmp"},
				},
			}},
			expected: nil,
		},
		{
			// the loader accepts it: there is no image to pull nor to list
			name: "type: image volume without a source is ignored",
			service: types.ServiceConfig{ContainerSpec: types.ContainerSpec{
				Image: "alpine:3.20",
				Volumes: []types.ServiceVolumeConfig{
					{Type: types.VolumeTypeImage, Target: "/nosource"},
					{Type: types.VolumeTypeImage, Source: "data:1", Target: "/data"},
				},
			}},
			expected: []string{"data:1"},
		},
		{
			name: "type: image volume reusing the service image is ignored",
			service: types.ServiceConfig{ContainerSpec: types.ContainerSpec{
				Image: "alpine:3.20",
				Volumes: []types.ServiceVolumeConfig{
					{Type: types.VolumeTypeImage, Source: "alpine:3.20", Target: "/same"},
					{Type: types.VolumeTypeImage, Source: "data:1", Target: "/data"},
				},
			}},
			expected: []string{"data:1"},
		},
		{
			name: "hook images come first, then type: image volume sources",
			service: types.ServiceConfig{
				PreStart: []types.PreStartHook{{ContainerSpec: types.ContainerSpec{Image: "init:1"}}},
				ContainerSpec: types.ContainerSpec{
					Image:   "alpine:3.20",
					Volumes: []types.ServiceVolumeConfig{{Type: types.VolumeTypeImage, Source: "data:1", Target: "/data"}},
				},
			},
			expected: []string{"init:1", "data:1"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.DeepEqual(t, GetDependentImages(tt.service, projectName), tt.expected)
		})
	}
}
