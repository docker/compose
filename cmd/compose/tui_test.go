/*
   Copyright 2026 Docker Compose CLI authors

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

package compose

import (
	"os"
	"runtime/debug"
	"testing"

	"github.com/docker/cli/cli-plugins/metadata"
	"gotest.tools/v3/assert"
)

func TestTuiSelfIsThisBinaryStandaloneAndDockerComposeAsAPlugin(t *testing.T) {
	t.Setenv(metadata.ReexecEnvvar, "")
	exe, err := os.Executable()
	assert.NilError(t, err)
	assert.DeepEqual(t, tuiSelf(), []string{exe})
	t.Setenv(metadata.ReexecEnvvar, "/usr/bin/docker")
	assert.DeepEqual(t, tuiSelf(), []string{"/usr/bin/docker", "compose"})
}

func TestTuiVersionIsWhatComposeVersionPrintsAndDegradesForDevBuilds(t *testing.T) {
	none := func() (*debug.BuildInfo, bool) { return nil, false }
	assert.Equal(t, tuiVersion("v2.40.3", none), "v2.40.3")
	assert.Equal(t, tuiVersion("1da84f7.m", none), "1da84f7.m")
	assert.Equal(t, tuiVersion("dev", none), "dev")
	assert.Equal(t, tuiVersion("", none), "dev")
	withVCS := func(modified string) func() (*debug.BuildInfo, bool) {
		return func() (*debug.BuildInfo, bool) {
			return &debug.BuildInfo{Settings: []debug.BuildSetting{{Key: "vcs.revision", Value: "0123456789abcdef"}, {Key: "vcs.modified", Value: modified}}}, true
		}
	}
	assert.Equal(t, tuiVersion("dev", withVCS("false")), "dev 0123456")
	assert.Equal(t, tuiVersion("dev", withVCS("true")), "dev 0123456+")
	assert.Equal(t, tuiVersion("v2.40.3", withVCS("true")), "v2.40.3")
}
