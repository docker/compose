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

package client

import (
	"testing"

	"gotest.tools/v3/assert"
)

func TestActionCLI(t *testing.T) {
	ref := Ref{Name: "shop", WorkingDir: "/x/shop", ConfigFiles: []string{"/x/shop/compose.yaml"}}
	for _, tc := range []struct {
		act  Action
		want string
	}{
		{Action{Kind: OpUp}, "docker compose up -d"},
		{Action{Kind: OpBuild}, "docker compose up -d --build"},
		{Action{Kind: OpBuild, Services: []string{"agents", "gemma"}}, "docker compose up -d --build agents gemma"},
		{Action{Kind: OpUp, Build: BuildAlways}, "docker compose up -d --build"},
		{Action{Kind: OpUp, Build: BuildNever, Pull: PullAlways}, "docker compose up -d --no-build --pull always"},
		{Action{Kind: OpUp, Pull: PullNever, Services: []string{"web"}}, "docker compose up -d --pull never web"},
		{Action{Kind: OpRecreate, Services: []string{"db"}}, "docker compose up -d --force-recreate db"},
	} {
		assert.Equal(t, tc.act.CLI(ref), tc.want)
	}
}
