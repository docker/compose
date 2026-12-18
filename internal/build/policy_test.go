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
	"encoding/json"
	"fmt"
	"path/filepath"
	"testing"

	"github.com/compose-spec/compose-go/v2/types"
	"gotest.tools/v3/assert"

	"github.com/docker/compose/v5/pkg/api"
)

func policyBuild(contextDir string, entries ...any) types.BuildConfig {
	b := types.BuildConfig{Context: contextDir}
	if entries != nil {
		b.Extensions = types.Extensions{policyExtension: entries}
	}
	return b
}

func TestServicePolicies(t *testing.T) {
	ctx := t.TempDir()

	for _, tc := range []struct {
		name  string
		build types.BuildConfig
		want  []bakePolicy
	}{
		{
			name:  "no extension",
			build: policyBuild(ctx),
		},
		{
			name:  "relative file is resolved against the context",
			build: policyBuild(ctx, "rego/base.rego"),
			want:  []bakePolicy{{Filename: filepath.Join(ctx, "rego", "base.rego")}},
		},
		{
			name:  "absolute file inside the context is kept",
			build: policyBuild(ctx, filepath.Join(ctx, "base.rego")),
			want:  []bakePolicy{{Filename: filepath.Join(ctx, "base.rego")}},
		},
		{
			name: "object entry keeps every option, explicit false included",
			build: policyBuild(ctx, map[string]any{
				"filename":  "a.rego",
				"strict":    true,
				"disabled":  false,
				"reset":     true,
				"log-level": "debug",
			}),
			want: []bakePolicy{{
				Filename: filepath.Join(ctx, "a.rego"),
				Strict:   new(true),
				Disabled: new(false),
				Reset:    new(true),
				LogLevel: "debug",
			}},
		},
		{
			// compose-go only casts the attributes of the spec, so an
			// interpolated `strict: ${STRICT:-true}` reaches us as a string.
			name: "boolean options left as strings by interpolation are cast",
			build: policyBuild(ctx, map[string]any{
				"filename": "a.rego",
				"strict":   "true",
				"disabled": "false",
				"reset":    "true",
			}),
			want: []bakePolicy{{
				Filename: filepath.Join(ctx, "a.rego"),
				Strict:   new(true),
				Disabled: new(false),
				Reset:    new(true),
			}},
		},
		{
			name:  "reset without file",
			build: policyBuild(ctx, map[string]any{"reset": true}),
			want:  []bakePolicy{{Reset: new(true)}},
		},
		{
			name:  "mixed entries keep their order",
			build: policyBuild(ctx, "a.rego", map[string]any{"filename": "b.rego", "strict": true}),
			want: []bakePolicy{
				{Filename: filepath.Join(ctx, "a.rego")},
				{Filename: filepath.Join(ctx, "b.rego"), Strict: new(true)},
			},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := servicePolicies(tc.build)
			assert.NilError(t, err)
			assert.DeepEqual(t, got, tc.want)
		})
	}
}

// The entries are part of the project model: casting the booleans must not
// write back into it.
func TestServicePoliciesLeavesTheModelUntouched(t *testing.T) {
	entry := map[string]any{"filename": "a.rego", "strict": "true"}
	_, err := servicePolicies(policyBuild(t.TempDir(), entry))
	assert.NilError(t, err)
	assert.Equal(t, entry["strict"], "true")
}

func TestServicePoliciesErrors(t *testing.T) {
	ctx := t.TempDir()
	outside := filepath.Join(filepath.Dir(ctx), "outside.rego")

	for _, tc := range []struct {
		name  string
		build types.BuildConfig
		want  string
	}{
		{
			name:  "not a list",
			build: types.BuildConfig{Context: ctx, Extensions: types.Extensions{policyExtension: "a.rego"}},
			want:  `build.x-policy must be a list`,
		},
		{
			name:  "unknown key is rejected",
			build: policyBuild(ctx, map[string]any{"filename": "a.rego", "strcit": true}),
			want:  `build.x-policy[0]: json: unknown field "strcit"`,
		},
		{
			name:  "wrong value type",
			build: policyBuild(ctx, map[string]any{"filename": "a.rego", "strict": 1}),
			want:  `build.x-policy[0]`,
		},
		{
			name:  "entry is neither a file nor an object",
			build: policyBuild(ctx, 42),
			want:  `build.x-policy[0]`,
		},
		{
			name:  "empty file name",
			build: policyBuild(ctx, "ok.rego", ""),
			want:  `build.x-policy[1]: empty policy file name`,
		},
		{
			name:  "object without any option",
			build: policyBuild(ctx, map[string]any{}),
			want:  `build.x-policy[0]: empty policy entry`,
		},
		{
			name:  "object with an empty file name only",
			build: policyBuild(ctx, map[string]any{"filename": ""}),
			want:  `build.x-policy[0]: empty policy entry`,
		},
		{
			name:  "null entry",
			build: policyBuild(ctx, nil),
			want:  `build.x-policy[0]: empty policy entry`,
		},
		{
			name:  "relative file escaping the context",
			build: policyBuild(ctx, "../outside.rego"),
			want:  `build.x-policy[0]: policy file "../outside.rego" must be inside the build context`,
		},
		{
			name:  "absolute file outside the context",
			build: policyBuild(ctx, outside),
			want:  `must be inside the build context`,
		},
		{
			name:  "remote context",
			build: policyBuild("https://github.com/docker/compose.git", "a.rego"),
			want:  `build.x-policy is not supported with the build context "https://github.com/docker/compose.git"`,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := servicePolicies(tc.build)
			assert.ErrorContains(t, err, tc.want)
		})
	}
}

func TestBakeTargetPolicyJSON(t *testing.T) {
	data, err := json.Marshal(bakeTarget{Policy: []bakePolicy{
		{Filename: "/ctx/a.rego", Strict: new(true), Disabled: new(false)},
		{Reset: new(true)},
	}})
	assert.NilError(t, err)
	assert.Equal(t, string(data), `{"policy":[{"filename":"/ctx/a.rego","disabled":false,"strict":true},{"reset":true}]}`)
}

func TestPrepareBakeBuildPolicy(t *testing.T) {
	ctx := t.TempDir()
	project := &types.Project{
		Name: "policies",
		Services: types.Services{
			"guarded": {Name: "guarded", WorkloadSpec: types.WorkloadSpec{Build: new(policyBuild(ctx, "a.rego"))}},
			"plain":   {Name: "plain", WorkloadSpec: types.WorkloadSpec{Build: new(types.BuildConfig{Context: ctx})}},
		},
	}
	s := New(fakeBackend{})

	bake, err := s.prepareBakeBuild(project, project.Services, api.BuildOptions{})
	assert.NilError(t, err)
	assert.DeepEqual(t, bake.cfg.Targets["guarded"].Policy, []bakePolicy{{Filename: filepath.Join(ctx, "a.rego")}})
	assert.Assert(t, bake.cfg.Targets["plain"].Policy == nil)

	project.Services["guarded"] = types.ServiceConfig{Name: "guarded", WorkloadSpec: types.WorkloadSpec{
		Build: new(policyBuild(ctx, "../a.rego")),
	}}
	_, err = s.prepareBakeBuild(project, project.Services, api.BuildOptions{})
	assert.ErrorContains(t, err, `service "guarded"`)
}

func TestBakeArgsPolicy(t *testing.T) {
	args := bakeArgs(&bakeBuild{}, "metadata.json", api.BuildOptions{Policy: []string{"strict=true", "log-level=debug"}})
	assert.DeepEqual(t, args, []string{
		"bake", "--file", "-", "--progress", "rawjson", "--metadata-file", "metadata.json",
		"--policy", "strict=true", "--policy", "log-level=debug",
	})
}

func TestUsesPolicy(t *testing.T) {
	ctx := t.TempDir()
	guarded := types.Services{"app": {Name: "app", WorkloadSpec: types.WorkloadSpec{Build: new(policyBuild(ctx, "a.rego"))}}}
	plain := types.Services{"app": {Name: "app", WorkloadSpec: types.WorkloadSpec{Build: new(types.BuildConfig{Context: ctx})}}}

	assert.Assert(t, usesPolicy(guarded, api.BuildOptions{}))
	assert.Assert(t, usesPolicy(plain, api.BuildOptions{Policy: []string{"strict=true"}}))
	assert.Assert(t, !usesPolicy(plain, api.BuildOptions{}))
}

func TestCheckPolicySupport(t *testing.T) {
	assert.NilError(t, checkPolicySupport("v0.31.0"))
	assert.NilError(t, checkPolicySupport("v0.37.1"))
	assert.ErrorContains(t, checkPolicySupport("v0.30.1"), "build policies require buildx 0.31.0 or later")
}

const inspectOutput = `Name:          desktop-linux
Driver:        docker

Nodes:
Name:             desktop-linux
Endpoint:         desktop-linux
Status:           running
BuildKit version: %s
Platforms:        linux/arm64, linux/amd64
`

func TestBuildKitVersions(t *testing.T) {
	assert.DeepEqual(t, BuildKitVersions(fmt.Sprintf(inspectOutput, "v0.35.1")), []string{"v0.35.1"})
	assert.DeepEqual(t, BuildKitVersions("Nodes:\nBuildKit version: v0.25.2\nBuildKit version: v0.26.0\n"), []string{"v0.25.2", "v0.26.0"})
	assert.Equal(t, len(BuildKitVersions("Name: builder\nStatus: inactive\n")), 0)
}

func TestCheckBuildKitPolicySupport(t *testing.T) {
	assert.NilError(t, checkBuildKitPolicySupport(fmt.Sprintf(inspectOutput, "v0.26.0")))
	assert.NilError(t, checkBuildKitPolicySupport(fmt.Sprintf(inspectOutput, "v0.35.1")))
	assert.NilError(t, checkBuildKitPolicySupport(fmt.Sprintf(inspectOutput, "v0.26.0-rc1")))
	// a version that cannot be read is not a reason to refuse the build
	assert.NilError(t, checkBuildKitPolicySupport("Name: builder\nStatus: inactive\n"))

	err := checkBuildKitPolicySupport(fmt.Sprintf(inspectOutput, "v0.25.2"))
	assert.ErrorContains(t, err, "build policies require BuildKit 0.26.0 or later, but the builder runs BuildKit v0.25.2")
	// the oldest node decides
	err = checkBuildKitPolicySupport("BuildKit version: v0.35.1\nBuildKit version: v0.25.2\n")
	assert.ErrorContains(t, err, "BuildKit v0.25.2")
}
