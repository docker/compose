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
