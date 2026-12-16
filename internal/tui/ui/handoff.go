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

package ui

import (
	"errors"
	"fmt"
	"os/exec"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"

	"github.com/docker/compose/v5/internal/tui/client"
)

// An interactive command (exec, run, attach, a foreground up) gets the terminal:
// the TUI is suspended, the classic command runs, the TUI comes back when it ends.

type handoffMsg struct {
	cli     string
	kind    string
	target  string
	started time.Time
	err     error
}

func (m Model) handoff(act client.Action) (Model, tea.Cmd) {
	ref := m.refNow()
	cmd, err := m.opts.Client.Command(ref, act)
	if err != nil {
		return m.toast(err.Error(), true)
	}
	return m.handoffCmd(cmd, act.CLI(ref), firstWord(act.Command), strings.Join(act.Services, ", "))
}

func (m Model) handoffCmd(cmd *exec.Cmd, cli, kind, target string) (Model, tea.Cmd) {
	run := m.opts.Exec
	if run == nil {
		run = tea.ExecProcess
	}
	started := m.opts.Clock()
	return m, run(cmd, func(err error) tea.Msg {
		return handoffMsg{cli: cli, kind: kind, target: target, started: started, err: err}
	})
}

func (m Model) onHandoff(msg handoffMsg) (Model, tea.Cmd) {
	now := m.opts.Clock()
	code, text, bad := 0, "", false
	var ee *exec.ExitError
	switch {
	case errors.As(msg.err, &ee):
		code, bad = ee.ExitCode(), true
	case msg.err != nil:
		code, bad, text = -1, true, firstLine(msg.err.Error())
	}
	if text == "" {
		text = fmt.Sprintf("exit %d · %s", code, since(now.Sub(msg.started)))
	}
	if m.ck != nil && m.screen == scrCockpit {
		c := m.ck.clone()
		st := client.StateHealthy
		if bad {
			st = client.StateFailed
		}
		c.addActivity(activity{at: msg.started, end: now, kind: msg.kind, target: msg.target, state: st, text: text, pct: -1, cli: msg.cli})
		c.refreshDue = true
		m.ck = c
	}
	return m.toast(msg.kind+": "+text, bad)
}
