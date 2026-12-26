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

package publish

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/DefangLabs/secret-detector/pkg/scanner"
	"github.com/compose-spec/compose-go/v2/loader"
	"github.com/compose-spec/compose-go/v2/schema"
	"github.com/compose-spec/compose-go/v2/types"
	"github.com/distribution/reference"
	"github.com/docker/cli/cli/config/configfile"
	"github.com/google/go-cmp/cmp"
	registrytypes "github.com/moby/moby/api/types/registry"
	"github.com/moby/moby/client"
	v1 "github.com/opencontainers/image-spec/specs-go/v1"
	"go.uber.org/mock/gomock"
	"gotest.tools/v3/assert"

	"github.com/docker/compose/v5/internal"
	"github.com/docker/compose/v5/internal/progress"
	"github.com/docker/compose/v5/internal/registry"
	"github.com/docker/compose/v5/pkg/api"
	"github.com/docker/compose/v5/pkg/mocks"
)

// fakeBackend is the engine of the publish tests: it answers the prompts with
// the given function, serves its API client and auth, and ignores the events.
type fakeBackend struct {
	apiClient client.APIClient
	prompt    func(ctx context.Context, message string, defaultValue bool) (bool, error)
	auth      registry.AuthProvider
}

func (f *fakeBackend) DistributionAPI() client.DistributionAPIClient { return f.apiClient }
func (f *fakeBackend) SystemAPI() client.SystemAPIClient             { return f.apiClient }
func (f *fakeBackend) AuthProvider() registry.AuthProvider           { return f.auth }
func (f *fakeBackend) Events() api.EventProcessor                    { return progress.Noop{} }
func (f *fakeBackend) DryRun() bool                                  { return false }

func (f *fakeBackend) Prompt(ctx context.Context, message string, defaultValue bool) (bool, error) {
	return f.prompt(ctx, message, defaultValue)
}

func (f *fakeBackend) Push(context.Context, *types.Project, api.PushOptions) error {
	return nil
}

func Test_createLayers(t *testing.T) {
	project, err := loader.LoadWithContext(t.Context(), types.ConfigDetails{
		WorkingDir:  "testdata/publish/",
		Environment: types.Mapping{},
		ConfigFiles: []types.ConfigFile{
			{
				Filename: "testdata/publish/compose.yaml",
			},
		},
	})
	assert.NilError(t, err)
	project.ComposeFiles = []string{"testdata/publish/compose.yaml"}

	service := &Service{}
	layers, err := service.createLayers(t.Context(), project, api.PublishOptions{
		WithEnvironment: true,
	})
	assert.NilError(t, err)

	published := string(layers[0].Data)
	assert.Equal(t, published, `name: test
services:
  test:
    extends:
      file: f8f9ede3d201ec37d5a5e3a77bbadab79af26035e53135e19571f50d541d390c.yaml
      service: foo

  string:
    image: test
    env_file: 5efca9cdbac9f5394c6c2e2094b1b42661f988f57fcab165a0bf72b205451af3.env

  list:
    image: test
    env_file:
      - 5efca9cdbac9f5394c6c2e2094b1b42661f988f57fcab165a0bf72b205451af3.env

  mapping:
    image: test
    env_file:
      - path: 5efca9cdbac9f5394c6c2e2094b1b42661f988f57fcab165a0bf72b205451af3.env
`)

	expectedLayers := []v1.Descriptor{
		{
			MediaType: "application/vnd.docker.compose.file+yaml",
			Annotations: map[string]string{
				"com.docker.compose.file":    "compose.yaml",
				"com.docker.compose.version": internal.Version,
			},
		},
		{
			MediaType: "application/vnd.docker.compose.file+yaml",
			Annotations: map[string]string{
				"com.docker.compose.extends": "true",
				"com.docker.compose.file":    "f8f9ede3d201ec37d5a5e3a77bbadab79af26035e53135e19571f50d541d390c",
				"com.docker.compose.version": internal.Version,
			},
		},
		{
			MediaType: "application/vnd.docker.compose.envfile",
			Annotations: map[string]string{
				"com.docker.compose.envfile": "5efca9cdbac9f5394c6c2e2094b1b42661f988f57fcab165a0bf72b205451af3",
				"com.docker.compose.version": internal.Version,
			},
		},
	}
	assert.DeepEqual(t, expectedLayers, layers, cmp.FilterPath(func(path cmp.Path) bool {
		return !slices.Contains([]string{".Data", ".Digest", ".Size"}, path.String())
	}, cmp.Ignore()))
}

func Test_preChecks_sensitive_data_detected_decline(t *testing.T) {
	dir := t.TempDir()
	envPath := dir + "/secrets.env"
	secretData := `AWS_SECRET_ACCESS_KEY="wJalrXUtnFEMI/K7MDENG/bPxRfiCYEXAMPLEKEY"`
	err := os.WriteFile(envPath, []byte(secretData), 0o600)
	assert.NilError(t, err)

	project := &types.Project{
		Services: types.Services{
			"web": {
				Name: "web", ContainerSpec: types.ContainerSpec{
					Image: "nginx",
					EnvFiles: []types.EnvFile{
						{Path: envPath, Required: true},
					},
				},
			},
		},
	}

	declined := func(_ context.Context, message string, defaultValue bool) (bool, error) {
		return false, nil
	}
	svc := &Service{backend: &fakeBackend{prompt: declined}}

	accept, err := svc.preChecks(t.Context(), project, api.PublishOptions{})
	assert.NilError(t, err)
	assert.Equal(t, accept, false)
}

func Test_processFile_optional_env_file_missing(t *testing.T) {
	dir := t.TempDir()
	composePath := filepath.Join(dir, "compose.yaml")
	composeContent := `name: test
services:
  web:
    image: nginx
    env_file:
      - path: missing.env
        required: false
`
	assert.NilError(t, os.WriteFile(composePath, []byte(composeContent), 0o600))

	project, err := loader.LoadWithContext(t.Context(), types.ConfigDetails{
		WorkingDir:  dir,
		Environment: types.Mapping{},
		ConfigFiles: []types.ConfigFile{{Filename: composePath}},
	})
	assert.NilError(t, err)

	extFiles := map[string]string{}
	envFiles := map[string]string{}
	data, err := processFile(t.Context(), composePath, project, extFiles, envFiles)
	assert.NilError(t, err, "optional missing env file should not cause error")

	// The file is absent so nothing is registered for upload, but its path is still
	// rewritten to the opaque <hash>.env placeholder so the published artifact never leaks
	// the publisher's local path and stays consistent with the file-present case. The hash
	// derives from the path string alone, so it is deterministic regardless of existence.
	assert.Equal(t, len(envFiles), 0, "missing optional env file is not registered for upload")
	envPath := project.Services["web"].EnvFiles[0].Path
	hash := fmt.Sprintf("%x.env", sha256.Sum256([]byte(envPath)))
	assert.Assert(t, strings.Contains(string(data), hash), "published YAML should reference the hash placeholder")
	assert.Assert(t, !strings.Contains(string(data), "path: missing.env"), "published YAML must not leak the local path")
	assert.Assert(t, strings.Contains(string(data), "required: false"), "optional flag must be preserved")
}

func Test_processFile_optional_env_file_present(t *testing.T) {
	dir := t.TempDir()
	envPath := filepath.Join(dir, "app.env")
	assert.NilError(t, os.WriteFile(envPath, []byte("FOO=bar\n"), 0o600))

	composePath := filepath.Join(dir, "compose.yaml")
	composeContent := `name: test
services:
  web:
    image: nginx
    env_file:
      - path: app.env
        required: false
`
	assert.NilError(t, os.WriteFile(composePath, []byte(composeContent), 0o600))

	project, err := loader.LoadWithContext(t.Context(), types.ConfigDetails{
		WorkingDir:  dir,
		Environment: types.Mapping{},
		ConfigFiles: []types.ConfigFile{{Filename: composePath}},
	})
	assert.NilError(t, err)

	extFiles := map[string]string{}
	envFiles := map[string]string{}
	_, err = processFile(t.Context(), composePath, project, extFiles, envFiles)
	assert.NilError(t, err)
	assert.Equal(t, len(envFiles), 1, "present optional env file should be added")
}

func Test_checkForSensitiveData_optional_env_file_missing(t *testing.T) {
	dir := t.TempDir()
	project := &types.Project{
		Services: types.Services{
			"web": {
				Name: "web", ContainerSpec: types.ContainerSpec{
					Image: "nginx",
					EnvFiles: []types.EnvFile{
						{Path: filepath.Join(dir, "missing.env"), Required: false},
					},
				},
			},
		},
	}

	svc := &Service{}
	findings, err := svc.checkForSensitiveData(t.Context(), project)
	assert.NilError(t, err, "optional missing env file should not cause error during scan")
	assert.Equal(t, len(findings), 0)
}

func Test_checkForSensitiveData_optional_env_file_present(t *testing.T) {
	dir := t.TempDir()
	envPath := filepath.Join(dir, "secrets.env")
	assert.NilError(t, os.WriteFile(envPath, []byte(`AWS_SECRET_ACCESS_KEY="wJalrXUtnFEMI/K7MDENG/bPxRfiCYEXAMPLEKEY"`), 0o600))

	project := &types.Project{
		Services: types.Services{
			"web": {
				Name: "web", ContainerSpec: types.ContainerSpec{
					Image: "nginx",
					EnvFiles: []types.EnvFile{
						{Path: envPath, Required: false},
					},
				},
			},
		},
	}

	svc := &Service{}
	findings, err := svc.checkForSensitiveData(t.Context(), project)
	assert.NilError(t, err)
	assert.Assert(t, len(findings) > 0, "present optional env file should still be scanned for secrets")
}

func Test_checkForSensitiveData_required_env_file_missing(t *testing.T) {
	dir := t.TempDir()
	project := &types.Project{
		Services: types.Services{
			"web": {
				Name: "web", ContainerSpec: types.ContainerSpec{
					Image: "nginx",
					EnvFiles: []types.EnvFile{
						{Path: filepath.Join(dir, "missing.env"), Required: true},
					},
				},
			},
		},
	}

	svc := &Service{}
	_, err := svc.checkForSensitiveData(t.Context(), project)
	assert.ErrorContains(t, err, "not found", "required missing env file should fail")
}

// checkForSensitiveData must scan the local extends parents that publish pushes
// along with the compose files, transitively: a secret in one of them used to be
// published without the sensitive data prompt (docker/compose#14589).
func Test_checkForSensitiveData_extendsParents(t *testing.T) {
	const base = `services:
  base:
    image: alpine
    labels:
      ci.token: ghp_1234567890abcdefghijklmnopqrstuvwxyz
`
	tests := []struct {
		name  string
		files map[string]string
	}{
		{
			name: "parent",
			files: map[string]string{
				"compose.yaml": `name: test
services:
  app:
    extends:
      file: base.yaml
      service: base
`,
				"base.yaml": base,
			},
		},
		{
			name: "grandparent",
			files: map[string]string{
				"compose.yaml": `name: test
services:
  app:
    extends:
      file: mid.yaml
      service: mid
`,
				"mid.yaml": `services:
  mid:
    extends:
      file: base.yaml
      service: base
`,
				"base.yaml": base,
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			project := loadProjectForTest(t, tt.files)

			svc := &Service{}
			findings, err := svc.checkForSensitiveData(t.Context(), project)
			assert.NilError(t, err)

			keys := make([]string, 0, len(findings))
			for _, f := range findings {
				keys = append(keys, f.Key)
			}
			assert.Check(t, slices.Contains(keys, "services.base.labels.ci.token"), "findings: %v", keys)
		})
	}
}

func Test_checkForSensitiveData_comments(t *testing.T) {
	const (
		token    = "ghp_1234567890abcdefghijklmnopqrstuvwxyz"
		password = "Zx9kLm2Qp7Rt4Vw8"
		jwt      = "eyJhbGciOiJIUzI1NiIsInR5cCI6IkpXVCJ9.eyJzdWIiOiIxMjM0NTY3ODkwIn0.dozjgNryP4J3jVmNHl0w5N_XgL0n3I9PlFUP0THsR8U"
	)
	type finding struct{ key, value string }
	tests := []struct {
		name  string
		files map[string]string
		want  []finding
	}{
		{
			name: "head and line comments",
			files: map[string]string{
				"compose.yaml": `name: test
services:
  app:
    # password: ` + password + `
    image: alpine # old token was ` + token + `
`,
			},
			want: []finding{
				{"password (comment in compose.yaml)", password},
				{"comment in compose.yaml", token},
			},
		},
		{
			name: "same secret twice",
			files: map[string]string{
				"compose.yaml": `name: test
services:
  app:
    # token: ` + token + `
    image: alpine # ` + token + `
`,
			},
			want: []finding{{"token (comment in compose.yaml)", token}},
		},
		{
			name: "foot comment",
			files: map[string]string{
				"compose.yaml": `name: test
services:
  app:
    image: alpine

# token: ` + token + `
`,
			},
			want: []finding{{"token (comment in compose.yaml)", token}},
		},
		{
			name: "repeated comment markers",
			files: map[string]string{
				"compose.yaml": `name: test
services:
  app:
    ## token: ` + token + `
    image: alpine
    ### # password: ` + password + `
    command: ["true"]
`,
			},
			want: []finding{
				{"token (comment in compose.yaml)", token},
				{"password (comment in compose.yaml)", password},
			},
		},
		{
			name: "comment read as text",
			files: map[string]string{
				"compose.yaml": `name: test
services:
  app:
    # curl -H 'Authorization: Bearer ` + jwt + `'
    image: alpine
`,
			},
			want: []finding{{"comment in compose.yaml", jwt}},
		},
		{
			name: "comment read as JSON",
			files: map[string]string{
				"compose.yaml": `name: test
services:
  app:
    # {"password": "` + password + `"}
    image: alpine
`,
			},
			want: []finding{{"password (comment in compose.yaml)", password}},
		},
		{
			name: "later YAML document",
			files: map[string]string{
				"compose.yaml": `name: test
services:
  app:
    image: alpine
---
# token: ` + token + `
services:
  app:
    command: ["true"]
`,
			},
			want: []finding{{"token (comment in compose.yaml)", token}},
		},
		{
			name: "comment after the document end",
			files: map[string]string{
				"compose.yaml": `name: test
services:
  app:
    image: alpine
...

# token: ` + token + `
`,
			},
			want: []finding{{"token (comment in compose.yaml)", token}},
		},
		{
			name: "comment on the document end",
			files: map[string]string{
				"compose.yaml": `name: test
services:
  app:
    image: alpine
... # token: ` + token + `
`,
			},
			want: []finding{{"token (comment in compose.yaml)", token}},
		},
		{
			name: "opening line of flow collections",
			files: map[string]string{
				"compose.yaml": `name: test
services:
  app:
    image: alpine
    environment: [ # token: ` + token + `
      "A=b",
    ] # end of the sequence
    labels: { # password: ` + password + `
      a: b,
    } # end of the mapping
`,
			},
			want: []finding{
				{"token (comment in compose.yaml)", token},
				{"password (comment in compose.yaml)", password},
			},
		},
		{
			name: "adjacent foot comments",
			files: map[string]string{
				"compose.yaml": `name: test
services:
  app:
    image: alpine
    labels:
      a: b
    # token: ` + token + `
  # end of the service

      # password: ` + password + `

volumes: {}
`,
			},
			want: []finding{
				{"token (comment in compose.yaml)", token},
				{"password (comment in compose.yaml)", password},
			},
		},
		{
			name: "extends parent",
			files: map[string]string{
				"compose.yaml": `name: test
services:
  app:
    extends:
      file: base.yaml
      service: base
`,
				"base.yaml": `services:
  base:
    # token: ` + token + `
    image: alpine
`,
			},
			want: []finding{{"token (comment in base.yaml)", token}},
		},
		{
			name: "harmless comments",
			files: map[string]string{
				"compose.yaml": `# a compose file
name: test
services:
  app:
    image: alpine # pinned: see the release notes
`,
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			project := loadProjectForTest(t, tt.files)

			svc := &Service{}
			findings, err := svc.checkForSensitiveData(t.Context(), project)
			assert.NilError(t, err)

			var got []finding
			for _, f := range findings {
				got = append(got, finding{f.Key, f.Value})
			}
			byKeyValue := func(a, b finding) int { return strings.Compare(a.key+a.value, b.key+b.value) }
			slices.SortFunc(got, byKeyValue)
			want := slices.SortedFunc(slices.Values(tt.want), byKeyValue)
			assert.DeepEqual(t, got, want, cmp.AllowUnexported(finding{}))
		})
	}
}

func Test_scanComposeFileComments_privateKey(t *testing.T) {
	key, err := rsa.GenerateKey(rand.Reader, 1024)
	assert.NilError(t, err)
	block := pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(key)})
	var comment strings.Builder
	for line := range strings.SplitSeq(strings.TrimSpace(string(block)), "\n") {
		fmt.Fprintf(&comment, "    # %s\n", line)
	}
	file := filepath.Join(t.TempDir(), "compose.yaml")
	assert.NilError(t, os.WriteFile(file, []byte("services:\n  app:\n"+comment.String()+"    image: alpine\n"), 0o600))

	textScanConfig := scanner.NewConfigWithDefaults()
	textScanConfig.Transformers = nil
	textScan, err := scanner.NewScannerFromConfig(textScanConfig)
	assert.NilError(t, err)
	findings, err := scanComposeFileComments(scanner.NewDefaultScanner(), textScan, file, "compose.yaml")
	assert.NilError(t, err)
	assert.Equal(t, len(findings), 1, "findings: %v", findings)
	assert.Check(t, strings.Contains(findings[0].Value, "PRIVATE KEY"), "value: %s", findings[0].Value)
}

func Test_displayPath(t *testing.T) {
	dir := filepath.Join(string(filepath.Separator), "project")
	assert.Equal(t, displayPath(dir, filepath.Join(dir, "compose.yaml")), "compose.yaml")
	assert.Equal(t, displayPath(dir, filepath.Join(dir, "..foo", "compose.yaml")), filepath.Join("..foo", "compose.yaml"))
	outside := filepath.Join(string(filepath.Separator), "other", "compose.yaml")
	assert.Equal(t, displayPath(dir, outside), outside)
}

// --- collectEnvCheckFindings: pure detection logic ---

func loadProjectForTest(t *testing.T, files map[string]string) *types.Project {
	t.Helper()
	dir := t.TempDir()
	for name, content := range files {
		path := filepath.Join(dir, name)
		assert.NilError(t, os.MkdirAll(filepath.Dir(path), 0o755))
		assert.NilError(t, os.WriteFile(path, []byte(content), 0o600))
	}
	composePath := filepath.Join(dir, "compose.yaml")
	project, err := loader.LoadWithContext(t.Context(), types.ConfigDetails{
		WorkingDir:  dir,
		Environment: types.Mapping{},
		ConfigFiles: []types.ConfigFile{{Filename: composePath}},
	}, func(options *loader.Options) {
		options.SetProjectName("test", true)
	})
	assert.NilError(t, err)
	project.ComposeFiles = []string{composePath}
	return project
}

func Test_collectEnvCheckFindings(t *testing.T) {
	tests := []struct {
		name            string
		files           map[string]string
		wantSuspicious  map[string][]string // service -> sorted suspicious keys
		wantEnvFile     []string            // services with env_file
		wantLiteralCfgs []string            // config names with literal content
	}{
		{
			name: "benign literals are silent",
			files: map[string]string{
				"compose.yaml": `name: test
services:
  web:
    image: alpine
    environment:
      LOG_LEVEL: info
      NODE_ENV: production
      PORT: "8080"
`,
			},
		},
		{
			name: "interpolated values are silent even on suspicious keys",
			files: map[string]string{
				"compose.yaml": `name: test
services:
  web:
    image: alpine
    environment:
      DB_PASSWORD: "${DB_PASSWORD}"
      API_KEY: "$API_KEY"
`,
			},
		},
		{
			name: "literal value on suspicious key is flagged",
			files: map[string]string{
				"compose.yaml": `name: test
services:
  db:
    image: mysql
    environment:
      MYSQL_ROOT_PASSWORD: toto
      MYSQL_DATABASE: appdb
`,
			},
			wantSuspicious: map[string][]string{
				"db": {"MYSQL_ROOT_PASSWORD"},
			},
		},
		{
			name: "demo placeholder changeme is flagged (security: literal still leaks)",
			files: map[string]string{
				"compose.yaml": `name: test
services:
  demo:
    image: postgres
    environment:
      DB_PASSWORD: changeme
`,
			},
			wantSuspicious: map[string][]string{
				"demo": {"DB_PASSWORD"},
			},
		},
		{
			name: "multiple suspicious keys on one service are aggregated and sorted",
			files: map[string]string{
				"compose.yaml": `name: test
services:
  api:
    image: alpine
    environment:
      DB_PASSWORD: toto
      API_KEY: foo
      DEBUG: "1"
`,
			},
			// DEBUG is benign — only suspicious-named keys appear.
			wantSuspicious: map[string][]string{
				"api": {"API_KEY", "DB_PASSWORD"},
			},
		},
		{
			name: "nil-valued env (KEY without =) is silent",
			files: map[string]string{
				"compose.yaml": `name: test
services:
  web:
    image: alpine
    environment:
      - PASSWORD
`,
			},
		},
		{
			name: "env_file declaration is reported separately",
			files: map[string]string{
				"compose.yaml": `name: test
services:
  legacy:
    image: alpine
    env_file:
      - ./app.env
`,
				"app.env": "FOO=bar\n",
			},
			wantEnvFile: []string{"legacy"},
		},
		{
			name: "literal config.content is flagged",
			files: map[string]string{
				"compose.yaml": `name: test
services:
  app:
    image: alpine
configs:
  cfg:
    content: |
      api_key=plaintext
`,
			},
			wantLiteralCfgs: []string{"cfg"},
		},
		{
			name: "interpolated config.content is silent",
			files: map[string]string{
				"compose.yaml": `name: test
services:
  app:
    image: alpine
configs:
  cfg:
    content: "key=${SECRET}"
`,
			},
		},
		{
			name: "config.environment is silent (only the var name is published)",
			files: map[string]string{
				"compose.yaml": `name: test
services:
  app:
    image: alpine
configs:
  cfg:
    environment: HARDCODED
`,
			},
		},
		{
			name: "compose-spec $$ escape on suspicious key is flagged (literal $ leaks)",
			files: map[string]string{
				"compose.yaml": `name: test
services:
  db:
    image: mysql
    environment:
      MYSQL_ROOT_PASSWORD: "$$literal"
`,
			},
			wantSuspicious: map[string][]string{
				"db": {"MYSQL_ROOT_PASSWORD"},
			},
		},
		{
			name: "embedded $$ in middle of value is flagged (pa$$word resolves to pa$word)",
			files: map[string]string{
				"compose.yaml": `name: test
services:
  db:
    image: mysql
    environment:
      DB_PASSWORD: "pa$$word"
`,
			},
			wantSuspicious: map[string][]string{
				"db": {"DB_PASSWORD"},
			},
		},
		{
			name: "single $ remains interpolation (escape fix does not regress this)",
			files: map[string]string{
				"compose.yaml": `name: test
services:
  web:
    image: alpine
    environment:
      DB_PASSWORD: "$VAR"
      API_KEY: "${TOKEN}"
`,
			},
		},
		{
			name: "extends walks parent file and reports inherited literals",
			files: map[string]string{
				"compose.yaml": `name: test
services:
  api:
    extends:
      file: ./base.yaml
      service: api-base
`,
				"base.yaml": `services:
  api-base:
    image: alpine
    environment:
      INHERITED_PASSWORD: toto
`,
			},
			// The extends walk surfaces parent-file findings under the parent's
			// service name, since that's what gets serialized into the OCI artifact.
			wantSuspicious: map[string][]string{
				"api-base": {"INHERITED_PASSWORD"},
			},
		},
		{
			name: "extends parent unrelated services are also reported (they leak too)",
			files: map[string]string{
				"compose.yaml": `name: test
services:
  api:
    extends:
      file: ./base.yaml
      service: api-base
`,
				"base.yaml": `services:
  api-base:
    image: alpine
    environment:
      INHERITED_PASSWORD: shared-toto
  unrelated:
    image: alpine
    environment:
      UNRELATED_SECRET: lonely-toto
`,
			},
			wantSuspicious: map[string][]string{
				"api-base":  {"INHERITED_PASSWORD"},
				"unrelated": {"UNRELATED_SECRET"},
			},
		},
		{
			// Jobs carry environment/env_file like services: same leak
			// surface, so they must be scanned too, not just project.Services.
			name: "job literal on suspicious key is flagged like a service's",
			files: map[string]string{
				"compose.yaml": `name: test
services:
  web:
    image: alpine
jobs:
  migrate:
    image: alpine
    environment:
      DB_PASSWORD: toto
    env_file:
      - ./app.env
    triggers:
      manual: true
`,
				"app.env": "FOO=bar\n",
			},
			wantSuspicious: map[string][]string{
				"migrate": {"DB_PASSWORD"},
			},
			wantEnvFile: []string{"migrate"},
		},
		{
			name: "variables in typed fields do not prevent the scan, and list-form environment is still flagged",
			files: map[string]string{
				"compose.yaml": `name: test
services:
  db:
    image: mysql
    mem_limit: ${M:-1g}
    ports:
      - "${P:-3306}:3306"
    environment:
      - MYSQL_ROOT_PASSWORD=toto
`,
			},
			wantSuspicious: map[string][]string{
				"db": {"MYSQL_ROOT_PASSWORD"},
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			project := loadProjectForTest(t, tt.files)

			findings, err := collectEnvCheckFindings(t.Context(), project)
			assert.NilError(t, err)

			gotSuspicious := map[string][]string{}
			var gotEnvFile []string
			for name, f := range findings.services {
				if keys := f.sortedSuspiciousKeys(); len(keys) > 0 {
					gotSuspicious[name] = keys
				}
				if f.hasEnvFile {
					gotEnvFile = append(gotEnvFile, name)
				}
			}
			slices.Sort(gotEnvFile)

			if tt.wantSuspicious == nil {
				tt.wantSuspicious = map[string][]string{}
			}
			assert.DeepEqual(t, tt.wantSuspicious, gotSuspicious)
			assert.DeepEqual(t, tt.wantEnvFile, gotEnvFile)
			assert.DeepEqual(t, tt.wantLiteralCfgs, findings.configsLiteralContent)
		})
	}
}

// --- checkEnvironmentVariables: prompt orchestration ---

type fakePrompt struct {
	answers []bool   // queued answers; consumed FIFO
	prompts []string // captured prompt messages
}

func (p *fakePrompt) handler(_ context.Context, message string, _ bool) (bool, error) {
	p.prompts = append(p.prompts, message)
	if len(p.answers) == 0 {
		return true, nil
	}
	a := p.answers[0]
	p.answers = p.answers[1:]
	return a, nil
}

func Test_checkEnvironmentVariables_silent_when_no_findings(t *testing.T) {
	project := loadProjectForTest(t, map[string]string{
		"compose.yaml": `name: test
services:
  web:
    image: alpine
    environment:
      LOG_LEVEL: info
      DB_HOST: "${DATABASE_HOST}"
`,
	})

	prompt := &fakePrompt{}
	svc := &Service{backend: &fakeBackend{prompt: prompt.handler}}

	err := svc.checkEnvironmentVariables(t.Context(), project, api.PublishOptions{})
	assert.NilError(t, err)
	assert.Equal(t, len(prompt.prompts), 0, "no prompt expected for benign config")
}

func Test_checkEnvironmentVariables_prompts_on_suspicious_literal(t *testing.T) {
	project := loadProjectForTest(t, map[string]string{
		"compose.yaml": `name: test
services:
  db:
    image: mysql
    environment:
      MYSQL_ROOT_PASSWORD: toto
`,
	})

	prompt := &fakePrompt{answers: []bool{true}}
	svc := &Service{backend: &fakeBackend{prompt: prompt.handler}}

	err := svc.checkEnvironmentVariables(t.Context(), project, api.PublishOptions{})
	assert.NilError(t, err)
	assert.Equal(t, len(prompt.prompts), 1, "exactly one env-related prompt")
	assert.Assert(t, strings.Contains(prompt.prompts[0], `"db"`))
	assert.Assert(t, strings.Contains(prompt.prompts[0], "MYSQL_ROOT_PASSWORD"))
}

func Test_checkEnvironmentVariables_decline_returns_ErrCanceled(t *testing.T) {
	project := loadProjectForTest(t, map[string]string{
		"compose.yaml": `name: test
services:
  db:
    image: mysql
    environment:
      MYSQL_ROOT_PASSWORD: toto
`,
	})

	prompt := &fakePrompt{answers: []bool{false}}
	svc := &Service{backend: &fakeBackend{prompt: prompt.handler}}

	err := svc.checkEnvironmentVariables(t.Context(), project, api.PublishOptions{})
	assert.Assert(t, errors.Is(err, api.ErrCanceled),
		"decline should return api.ErrCanceled, got: %v", err)
}

func Test_checkEnvironmentVariables_with_env_silences_env_prompt(t *testing.T) {
	// --with-env should silence env_file + literal-env prompts, but config.content
	// has its own prompt path that runs regardless.
	project := loadProjectForTest(t, map[string]string{
		"compose.yaml": `name: test
services:
  db:
    image: mysql
    environment:
      MYSQL_ROOT_PASSWORD: toto
  legacy:
    image: alpine
    env_file:
      - ./app.env
configs:
  cfg:
    content: |
      api_key=plaintext
`,
		"app.env": "FOO=bar\n",
	})

	prompt := &fakePrompt{answers: []bool{true}}
	svc := &Service{backend: &fakeBackend{prompt: prompt.handler}}

	err := svc.checkEnvironmentVariables(t.Context(), project, api.PublishOptions{WithEnvironment: true})
	assert.NilError(t, err)
	assert.Equal(t, len(prompt.prompts), 1, "only the config.content prompt should fire")
	assert.Assert(t, strings.Contains(prompt.prompts[0], `config "cfg"`))
}

func Test_checkEnvironmentVariables_two_prompts_when_env_and_config(t *testing.T) {
	project := loadProjectForTest(t, map[string]string{
		"compose.yaml": `name: test
services:
  db:
    image: mysql
    environment:
      MYSQL_ROOT_PASSWORD: toto
configs:
  cfg:
    content: |
      api_key=plaintext
`,
	})

	prompt := &fakePrompt{answers: []bool{true, true}}
	svc := &Service{backend: &fakeBackend{prompt: prompt.handler}}

	err := svc.checkEnvironmentVariables(t.Context(), project, api.PublishOptions{})
	assert.NilError(t, err)
	assert.Equal(t, len(prompt.prompts), 2, "expected env prompt then config.content prompt")
}

func Test_publish_decline_returns_ErrCanceled(t *testing.T) {
	project := &types.Project{
		Services: types.Services{
			"web": {
				Name: "web", ContainerSpec: types.ContainerSpec{
					Image: "nginx",
					Volumes: []types.ServiceVolumeConfig{
						{
							Type:   types.VolumeTypeBind,
							Source: "/host/path",
							Target: "/container/path",
						},
					},
				},
			},
		},
	}

	declined := func(_ context.Context, message string, defaultValue bool) (bool, error) {
		return false, nil
	}
	svc := &Service{backend: &fakeBackend{prompt: declined}}

	err := svc.Publish(t.Context(), project, "docker.io/myorg/myapp:latest", api.PublishOptions{})
	assert.Assert(t, errors.Is(err, api.ErrCanceled),
		"expected api.ErrCanceled when user declines, got: %v", err)
}

func Test_generateImageDigestsOverride_resolvesDependentImages(t *testing.T) {
	mockCtrl := gomock.NewController(t)
	defer mockCtrl.Finish()

	apiClient := mocks.NewMockAPIClient(mockCtrl)
	tested := &Service{backend: &fakeBackend{apiClient: apiClient, auth: configfile.New("")}}

	// distinct digests per resolved reference, so attaching a digest to the wrong image would fail
	const (
		serviceDigest = "sha256:aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
		hookDigest    = "sha256:bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
		volumeDigest  = "sha256:cccccccccccccccccccccccccccccccccccccccccccccccccccccccccccccccc"
	)
	project := &types.Project{
		Name: "test",
		Services: types.Services{
			"app": types.ServiceConfig{
				Name: "app",

				PreStart: []types.PreStartHook{{ContainerSpec: types.ContainerSpec{Image: "hookimage:latest"}}}, ContainerSpec: types.ContainerSpec{
					Image: "nginx:latest",

					Volumes: []types.ServiceVolumeConfig{
						{Type: types.VolumeTypeImage, Source: "someimage:latest", Target: "/data"},
					},
				},
			},
		},
	}

	// compose-go resolves dependent images (pre_start hooks, type: image volume sources)
	// in WithImagesResolved, so publish now resolves them too: expect one registry call
	// per dependent image
	apiClient.EXPECT().DistributionInspect(gomock.Any(), "docker.io/library/nginx:latest", gomock.Any()).
		Return(client.DistributionInspectResult{
			DistributionInspect: registrytypes.DistributionInspect{Descriptor: v1.Descriptor{Digest: serviceDigest}},
		}, nil)
	apiClient.EXPECT().DistributionInspect(gomock.Any(), "docker.io/library/hookimage:latest", gomock.Any()).
		Return(client.DistributionInspectResult{
			DistributionInspect: registrytypes.DistributionInspect{Descriptor: v1.Descriptor{Digest: hookDigest}},
		}, nil)
	apiClient.EXPECT().DistributionInspect(gomock.Any(), "docker.io/library/someimage:latest", gomock.Any()).
		Return(client.DistributionInspectResult{
			DistributionInspect: registrytypes.DistributionInspect{Descriptor: v1.Descriptor{Digest: volumeDigest}},
		}, nil)

	override, err := tested.generateImageDigestsOverride(t.Context(), project)
	assert.NilError(t, err)
	assert.Assert(t, strings.Contains(string(override), "docker.io/library/nginx:latest@"+serviceDigest))
}

// generateImageDigestsOverride only walks project.Services natively: jobs
// must be dressed as services to run through the exact same
// WithImagesResolved resolution, then folded back — so the published
// artifact is reproducible for jobs too, not just services.
func Test_generateImageDigestsOverride_resolvesJobImages(t *testing.T) {
	mockCtrl := gomock.NewController(t)
	defer mockCtrl.Finish()

	apiClient := mocks.NewMockAPIClient(mockCtrl)
	tested := &Service{backend: &fakeBackend{apiClient: apiClient, auth: configfile.New("")}}

	const jobDigest = "sha256:dddddddddddddddddddddddddddddddddddddddddddddddddddddddddddddddd"
	project := &types.Project{
		Name: "test",
		Jobs: types.Jobs{
			"migrate": types.JobConfig{
				Name:          "migrate",
				ContainerSpec: types.ContainerSpec{Image: "migrate:latest"},
			},
		},
	}

	apiClient.EXPECT().DistributionInspect(gomock.Any(), "docker.io/library/migrate:latest", gomock.Any()).
		Return(client.DistributionInspectResult{
			DistributionInspect: registrytypes.DistributionInspect{Descriptor: v1.Descriptor{Digest: jobDigest}},
		}, nil)

	override, err := tested.generateImageDigestsOverride(t.Context(), project)
	assert.NilError(t, err)
	assert.Assert(t, strings.Contains(string(override), "docker.io/library/migrate:latest@"+jobDigest))
}

// checkOnlyBuildSection must reject a job that only has a build section, the
// same as a build-only service: neither can be published as-is.
func Test_checkOnlyBuildSection_rejectsJobWithoutImage(t *testing.T) {
	project := &types.Project{
		Jobs: types.Jobs{
			"migrate": types.JobConfig{
				Name:         "migrate",
				WorkloadSpec: types.WorkloadSpec{Build: &types.BuildConfig{Context: "."}},
			},
		},
	}

	svc := &Service{}
	ok, err := svc.checkOnlyBuildSection(project)
	assert.Assert(t, !ok)
	assert.ErrorContains(t, err, `"migrate"`)
}

func Test_checkOnlyBuildSection_acceptsJobWithImage(t *testing.T) {
	project := &types.Project{
		Jobs: types.Jobs{
			"migrate": types.JobConfig{
				Name:          "migrate",
				ContainerSpec: types.ContainerSpec{Image: "migrate:latest"},
				WorkloadSpec:  types.WorkloadSpec{Build: &types.BuildConfig{Context: "."}},
			},
		},
	}

	svc := &Service{}
	ok, err := svc.checkOnlyBuildSection(project)
	assert.NilError(t, err)
	assert.Assert(t, ok)
}

// checkForBindMount must flag a job's bind mounts the same as a service's:
// a bind mount references the local filesystem, meaningless once published.
func Test_checkForBindMount_flagsJobBindMount(t *testing.T) {
	project := &types.Project{
		Jobs: types.Jobs{
			"migrate": types.JobConfig{
				Name: "migrate",
				ContainerSpec: types.ContainerSpec{
					Image: "migrate:latest",
					Volumes: []types.ServiceVolumeConfig{
						{Type: types.VolumeTypeBind, Source: "/host/data", Target: "/data"},
						{Type: types.VolumeTypeVolume, Source: "named", Target: "/named"},
					},
				},
			},
		},
	}

	svc := &Service{}
	findings := svc.checkForBindMount(project)
	assert.Equal(t, len(findings["migrate"]), 1)
	assert.Equal(t, findings["migrate"][0].Source, "/host/data")
}

// checkForSensitiveData must scan a job's env files, same as a service's.
func Test_checkForSensitiveData_jobEnvFile(t *testing.T) {
	dir := t.TempDir()
	envPath := filepath.Join(dir, "secrets.env")
	assert.NilError(t, os.WriteFile(envPath, []byte(`AWS_SECRET_ACCESS_KEY="wJalrXUtnFEMI/K7MDENG/bPxRfiCYEXAMPLEKEY"`), 0o600))

	project := &types.Project{
		Jobs: types.Jobs{
			"migrate": types.JobConfig{
				Name: "migrate",
				ContainerSpec: types.ContainerSpec{
					Image:    "migrate:latest",
					EnvFiles: []types.EnvFile{{Path: envPath, Required: false}},
				},
			},
		},
	}

	svc := &Service{}
	findings, err := svc.checkForSensitiveData(t.Context(), project)
	assert.NilError(t, err)
	assert.Assert(t, len(findings) > 0, "job env file should be scanned for secrets like a service's")
}

// pushApplicationIndex walks every service AND job image to reference them
// in the application index manifest — a job's image must be part of the
// published artifact just like a service's. Copying/pushing a real image
// needs a live registry, out of reach for a unit test, but each image is
// parsed as a docker reference before that: an invalid job image surfaces
// its own parse error, proving the job loop is reached (a service-only walk
// would report no error at all, or a different one from the valid service).
func Test_pushApplicationIndex_walksJobImages(t *testing.T) {
	// No services at all: if the job loop didn't feed into the same walk,
	// there would be nothing to process and this would return nil, not the
	// job's own reference error.
	project := &types.Project{
		Jobs: types.Jobs{
			"migrate": types.JobConfig{Name: "migrate", ContainerSpec: types.ContainerSpec{Image: "Invalid/Image:Name"}},
		},
	}

	named, err := reference.ParseNormalizedNamed("myorg/myapp:latest")
	assert.NilError(t, err)

	err = pushApplicationIndex(t.Context(), nil, named, v1.Descriptor{}, project)
	assert.ErrorContains(t, err, "must be lowercase")
}

// unresolvedProject writes the given files in a temp dir and returns a project
// carrying only what loadUnresolvedModel reads: publish inspects the compose
// files as written, before any interpolation, so the project is not loaded.
func unresolvedProject(t *testing.T, files map[string]string) *types.Project {
	t.Helper()
	dir := t.TempDir()
	for name, content := range files {
		assert.NilError(t, os.WriteFile(filepath.Join(dir, name), []byte(content), 0o600))
	}
	return &types.Project{
		Name:         "test",
		WorkingDir:   dir,
		Environment:  types.Mapping{},
		ComposeFiles: []string{filepath.Join(dir, "compose.yaml")},
	}
}

// https://github.com/docker/compose/issues/13672
// Values that interpolation turns into a typed value (port, size, duration,
// integer) are still strings while the file is inspected unresolved: publish
// must keep them symbolic instead of failing to decode them.
func Test_unresolvedVariablesInTypedFields(t *testing.T) {
	tests := []struct {
		name    string
		service string // appended to the service definition
		want    string // must survive verbatim in the published file
	}{
		{"port with variable host port", `    ports: ["${P}:3000"]`, "${P}:3000"},
		{"port with default host port", `    ports: ["${P:-3000}:3000"]`, "${P:-3000}:3000"},
		{"port with default container port", `    ports: ["8080:${T:-3000}"]`, "8080:${T:-3000}"},
		{"port with ip, protocol and defaults", `    ports: ["${IP:-127.0.0.1}:${P:-3000}:3000/tcp"]`, "${IP:-127.0.0.1}:${P:-3000}:3000/tcp"},
		{"literal short port", `    ports: ["3000:3000", "3000"]`, "3000"},
		{"long-form port with variable", "    ports:\n      - target: 3000\n        published: \"${P:-3000}\"", "${P:-3000}"},
		{"mem_limit", `    mem_limit: ${M:-1g}`, "${M:-1g}"},
		{"deploy.replicas", "    deploy:\n      replicas: ${R:-2}", "${R:-2}"},
		{"pids_limit", `    pids_limit: ${P:-256}`, "${P:-256}"},
		{"stop_grace_period", `    stop_grace_period: ${G:-5s}`, "${G:-5s}"},
		{"healthcheck.retries", "    healthcheck:\n      test: [\"CMD\", \"true\"]\n      retries: ${R:-3}", "${R:-3}"},
		{"short-form volume", `    volumes: ["${V:-data}:/data"]`, "${V:-data}"},
		{"expose", `    expose: ["${E:-3000}"]`, "${E:-3000}"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			project := unresolvedProject(t, map[string]string{
				"compose.yaml": "services:\n  web:\n    image: alpine\n" + tt.service + "\n",
			})

			_, err := collectEnvCheckFindings(t.Context(), project)
			assert.NilError(t, err)

			in, err := composeFileAsByteReader(t.Context(), project.ComposeFiles[0], project)
			assert.NilError(t, err)
			out, err := io.ReadAll(in)
			assert.NilError(t, err)
			assert.Assert(t, strings.Contains(string(out), tt.want), "published file lost %q:\n%s", tt.want, out)
		})
	}
}

// https://github.com/docker/compose/issues/13672
// The unresolved files go through the same checks whatever they reference:
// local extends parents are walked, and includes stay symbolic.
func Test_unresolvedVariables_extendsAndInclude(t *testing.T) {
	project := unresolvedProject(t, map[string]string{
		"compose.yaml": `include:
  - inc.yaml
services:
  web:
    extends:
      file: common.yaml
      service: base
`,
		"common.yaml": `services:
  base:
    image: alpine
    mem_limit: ${M:-1g}
    ports: ["${P:-3000}:3000"]
    environment:
      - DB_PASSWORD=toto
`,
		"inc.yaml": `services:
  other:
    image: alpine
    ports: ["${P:-3001}:3001"]
`,
	})

	findings, err := collectEnvCheckFindings(t.Context(), project)
	assert.NilError(t, err)
	assert.DeepEqual(t, findings.services["base"].sortedSuspiciousKeys(), []string{"DB_PASSWORD"})

	in, err := composeFileAsByteReader(t.Context(), project.ComposeFiles[0], project)
	assert.NilError(t, err)
	out, err := io.ReadAll(in)
	assert.NilError(t, err)
	assert.Assert(t, strings.Contains(string(out), "inc.yaml") && !strings.Contains(string(out), "3001"), "include must stay symbolic:\n%s", out)

	_, err = composeFileAsByteReader(t.Context(), filepath.Join(project.WorkingDir, "common.yaml"), project)
	assert.NilError(t, err)
}

// The published file is what the secret scanner reads: whatever the form of
// the declaration (list or string rather than map or argv), a secret must be
// found, with or without a variable elsewhere in the file.
func Test_checkForSensitiveData_canonicalForms(t *testing.T) {
	const (
		key   = "wJalrXUtnFEMI/K7MDENG/bPxRfiCYEXAMPLEKEY"
		token = "ghp_1234567890abcdefghijklmnopqrstuvwxyz"
	)
	tests := []struct {
		name string
		body string
	}{
		{"map form", `    environment:
      AWS_SECRET_ACCESS_KEY: "` + key + `"
`},
		{"list form", `    environment:
      - AWS_SECRET_ACCESS_KEY=` + key + `
`},
		{"map form next to a variable port", `    ports: ["${P:-3000}:3000"]
    environment:
      AWS_SECRET_ACCESS_KEY: "` + key + `"
`},
		{"list form next to a variable port", `    ports: ["${P:-3000}:3000"]
    environment:
      - AWS_SECRET_ACCESS_KEY=` + key + `
`},
		{"labels list form", `    labels:
      - GITHUB_TOKEN=` + token + `
`},
		{"build args list form", `    build:
      context: .
      args:
        - GITHUB_TOKEN=` + token + `
`},
		{"command string form", `    command: run --token ` + token + `
`},
		{"command string form with a variable", `    command: run ${X:-a b} --token ` + token + `
`},
		{"hook command string form", `    post_start:
      - command: run --token ` + token + `
`},
		{"hook environment list form", `    post_start:
      - command: ["run"]
        environment:
          - GITHUB_TOKEN=` + token + `
`},
		{"user keys named like fields are left alone", `    labels:
      command: "echo 'hi"
    build:
      context: .
      additional_contexts:
        command: "it's"
      ssh:
        entrypoint: "/tmp/it's"
    environment:
      GITHUB_TOKEN: ` + token + `
x-foo:
  entrypoint: "it's"
`},
		{"service named like an extension", `  x-ray:
    image: alpine
    environment:
      - GITHUB_TOKEN=` + token + `
`},
		{"service named like a field", `  args:
    image: alpine
    command: run --token ` + token + `
`},
		{"null value of a canonical field", `    environment:
    labels:
    command: run --token ` + token + `
`},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			project := unresolvedProject(t, map[string]string{
				"compose.yaml": "services:\n  web:\n    image: alpine\n" + tt.body,
			})
			findings, err := (&Service{}).checkForSensitiveData(t.Context(), project)
			assert.NilError(t, err)
			assert.Assert(t, len(findings) > 0, "secret not detected")
		})
	}
}

// canonicalizeModel only decodes the compose-go types of canonicalTypes, and
// follows the field names of compose-go. Both fail open, silently, when a
// compose-go bump changes them: the scanner then misses the secrets of the
// fields concerned. This test makes such a bump fail here instead.
func Test_canonicalizeModel_followsComposeGo(t *testing.T) {
	// types with a decoder that canonicalizeModel leaves alone: they either
	// decode a scalar, which fails while it still is a variable, or the scanner
	// reads their list and map forms alike.
	untouched := []reflect.Type{
		reflect.TypeFor[types.UnitBytes](), reflect.TypeFor[types.NanoCPUs](), reflect.TypeFor[types.DeviceCount](),
		reflect.TypeFor[types.Duration](), reflect.TypeFor[types.FileMode](), reflect.TypeFor[types.UlimitsConfig](),
		reflect.TypeFor[types.HostsList](), reflect.TypeFor[types.HealthCheckTest](), reflect.TypeFor[types.SSHConfig](),
		reflect.TypeFor[types.Options](), reflect.TypeFor[types.MultiOptions](),
		reflect.TypeFor[types.StringList](), reflect.TypeFor[types.StringOrNumberList](),
	}
	decoder := reflect.TypeFor[interface{ DecodeMapstructure(any) error }]()
	for _, typ := range canonicalTypes {
		assert.Assert(t, reflect.PointerTo(typ).Implements(decoder), "%v lost its DecodeMapstructure: canonicalizeModel can no longer decode it", typ)
	}
	properties := composeSpecProperties(t)
	reported := map[string]bool{}
	report := func(format string, args ...any) { // a type or key is reached through many paths: report it once
		if msg := fmt.Sprintf(format, args...); !reported[msg] {
			reported[msg] = true
			t.Error(msg)
		}
	}

	walkComposeTypes(reflect.TypeFor[types.Project](), nil, map[reflect.Type]bool{}, func(typ reflect.Type, keys []string) {
		switch {
		case slices.Contains(canonicalTypes, typ):
			for _, key := range keys {
				if !properties[key] {
					report("%q, on the way to %v, is not a property of the compose-spec", key, typ)
				}
			}
		case reflect.PointerTo(typ).Implements(decoder) && !slices.Contains(untouched, typ):
			report("%v has a decoder: add it to canonicalTypes if the scanner reads its list or string form differently, else to this test's untouched types", typ)
		}
	})
}

// walkComposeTypes calls visit for every type reachable from t, with the YAML
// keys leading to it. onStack stops the walk at recursive types.
func walkComposeTypes(t reflect.Type, keys []string, onStack map[reflect.Type]bool, visit func(reflect.Type, []string)) {
	for t.Kind() == reflect.Pointer {
		t = t.Elem()
	}
	visit(t, keys)
	if slices.Contains(canonicalTypes, t) || onStack[t] {
		return
	}
	onStack[t] = true
	defer delete(onStack, t)
	switch t.Kind() {
	case reflect.Struct:
		for key, field := range fieldTypes(t) {
			walkComposeTypes(field, append(slices.Clone(keys), key), onStack, visit)
		}
	case reflect.Slice, reflect.Map:
		walkComposeTypes(t.Elem(), keys, onStack, visit)
	}
}

// composeSpecProperties returns the name of every property of the compose-spec
// schema embedded in compose-go.
func composeSpecProperties(t *testing.T) map[string]bool {
	t.Helper()
	var doc any
	assert.NilError(t, json.Unmarshal([]byte(schema.Schema), &doc))
	properties := map[string]bool{}
	var collect func(node any)
	collect = func(node any) {
		switch n := node.(type) {
		case map[string]any:
			if props, ok := n["properties"].(map[string]any); ok {
				for name := range props {
					properties[name] = true
				}
			}
			for _, child := range n {
				collect(child)
			}
		case []any:
			for _, child := range n {
				collect(child)
			}
		}
	}
	collect(doc)
	return properties
}
