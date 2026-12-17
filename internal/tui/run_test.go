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

package tui

import (
	"bytes"
	"context"
	"errors"
	"io"
	"testing"
	"time"

	"go.uber.org/goleak"
	"gotest.tools/v3/assert"

	"github.com/docker/compose/v5/internal/tui/client"
	"github.com/docker/compose/v5/internal/tui/client/fake"
)

func TestMain(m *testing.M) {
	goleak.VerifyTestMain(m)
}

type panickyClient struct{ *fake.Fake }

func (panickyClient) Projects(context.Context) ([]client.ProjectSummary, error) {
	panic("boom in the engine adapter")
}

// A panic anywhere in the program is an error for the command (the terminal
// is restored by Bubble Tea), never a silent exit 0.
func TestRunReportsAPanic(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	in := io.NopCloser(bytes.NewReader(nil))
	var out bytes.Buffer
	err := Run(ctx, Options{Client: panickyClient{fake.Shop()}, Interactive: true, In: in, Out: &out})
	assert.Assert(t, err != nil, "a panic must not exit silently")
	assert.ErrorContains(t, err, "crashed")
}

func TestRunRefusesANonTerminal(t *testing.T) {
	err := Run(t.Context(), Options{Client: fake.Shop()})
	assert.Assert(t, errors.Is(err, ErrNotInteractive))
}

func TestCapabilities(t *testing.T) {
	env := func(kv map[string]string) func(string) string { return func(k string) string { return kv[k] } }
	assert.Equal(t, capabilities(env(nil)), termCaps{})
	assert.Equal(t, capabilities(env(map[string]string{"TERM": "dumb"})), termCaps{ascii: true, noColor: true, noMouse: true})
	assert.Equal(t, capabilities(env(map[string]string{"TERM": "linux"})), termCaps{ascii: true})
	assert.Equal(t, capabilities(env(map[string]string{"COMPOSE_TUI_NO_MOUSE": "1"})), termCaps{noMouse: true})
	assert.Equal(t, capabilities(env(map[string]string{"TERM": "xterm-256color", "COMPOSE_TUI_ASCII": "1"})), termCaps{ascii: true})
	assert.Equal(t, capabilities(env(map[string]string{"COMPOSE_TUI_ASCII": "0"})), termCaps{})
	assert.Equal(t, capabilities(env(map[string]string{"TERM": "xterm", "NO_COLOR": "1"})), termCaps{noColor: true})
}
