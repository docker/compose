package client

import (
	"testing"

	"gotest.tools/v3/assert"
)

func TestActionCLI(t *testing.T) {
	ref := Ref{Name: "shop", WorkingDir: "/x", ConfigFiles: []string{"/x/compose.yaml"}}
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
