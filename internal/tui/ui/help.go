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
	"fmt"

	"charm.land/lipgloss/v2"
)

func sizeMsg(width, height int) string {
	return fmt.Sprintf("%d×%d — docker compose tui needs at least %d×%d", width, height, minW, minH)
}

func placeCenter(s string, width, height int) string {
	return lipgloss.Place(width, height, lipgloss.Center, lipgloss.Center, s)
}

type helpRow struct{ keys, what string }

type helpSection struct {
	title string
	rows  []helpRow
}

// helpSections is the single source of the `?` overlay. A guard test checks
// that every key shown in a footer is listed here.
func helpSections(screen screenID) []helpSection {
	switch screen {
	case scrProjects:
		return []helpSection{
			{"Projects", []helpRow{
				{"↑ ↓  j k", "move"},
				{"enter", "open the project in the cockpit"},
				{"o", "browse folders and open a compose file"},
				{"/", "filter by name or folder"},
				{"U  S  D", "up, stop or down the selected project, after a confirmation; the output opens in a viewer"},
				{"r", "refresh the list"},
			}},
			{"Any command (ctrl+p, then its name)", []helpRow{
				{"enter", "read-only commands (ps, top, config, images, logs…) run at once; the output opens in a viewer"},
				{"tab", "the form of the command: one field per flag, the exact command shown below it"},
				{"viewer", "↑↓ pgup g G scroll · / search · n N next · w wrap · y copy command · c copy output · r again · esc closes and stops it"},
				{"hand-off", "exec, run, attach and a foreground up give you the terminal back when they end"},
			}},
			{"Anywhere", []helpRow{{"?", "this help"}, {"q  ctrl+c", "quit"}}},
		}
	case scrBrowser:
		return []helpSection{
			{"Moving", []helpRow{
				{"↑ ↓  j k", "move in the folder"},
				{"enter  → l", "enter a folder, or open a .yaml file"},
				{"← h  backspace", "parent folder, up to the drive root"},
				{"home  end", "first / last entry"},
			}},
			{"Jumping", []helpRow{
				{"~", "home folder"},
				{"/", "root of the drive"},
				{"c", "the folder the TUI was started in"},
				{"g", "type a path (tab completes)"},
				{"1-9", "folders of projects known to the engine"},
				{".", "show / hide hidden entries"},
			}},
			{"Opening", []helpRow{{"o", "open the compose file of this folder"}, {"esc", "back to the project list"}}},
			{"Anywhere", []helpRow{{"?", "this help"}, {"q  ctrl+c", "quit"}}},
		}
	}
	return []helpSection{
		{"Look around", []helpRow{
			{"tab  shift+tab", "move between the services, the logs and, on a wide terminal, the details"},
			{"← →", "another service (services), another tab (details)"},
			{"1-9", "show only that service's logs (more digits add or remove)"},
			{"0  esc", "all services"},
			{"@", "pick the services whose logs are shown"},
			{"l", "solo the focused service's logs"},
			{"enter", "details of the focused service in a popup (a wide terminal shows them beside the logs)"},
			{"]  [", "next / previous tab of the focus card (Diagnosis, Logs, Health, Stats, Config, Inspect)"},
			{"!", "why is it failing? (probe log, errors, dependencies); again = next problem"},
		}},
		{"Act (a verb opens a picker: enter = focused, digit = that service, * = all)", []helpRow{
			{"r", "restart"},
			{"s  S", "stop · start"},
			{"p", "pause · unpause"},
			{"e", "shell in the service"},
			{"o", "open the first published port in the browser"},
			{"R", "force-recreate (asks)"},
			{"x", "remove stopped containers (asks)"},
			{"ctrl+k", "kill (asks)"},
		}},
		{"The project", []helpRow{
			{"U  u", "up…: opens on plain docker compose up -d; pick the services (space marks, a all), build / pull, recreate, no-deps, orphans, wait; the command is shown, enter runs it"},
			{"b", "build…: the same dialog, rebuilding (up --build); f opens the full form of up"},
			{"W", "watch on / off (starts the stack first if needed)"},
			{"D", "down — asks; v adds volumes, i images"},
		}},
		{"Logs", []helpRow{
			{"/", "search (enter keeps it, esc clears)"},
			{"↑ ↓  pgup pgdn", "scroll: pauses following"},
			{"G  end", "resume following"},
			{"f", "follow on / off"},
			{"w", "wrap long lines on / off (continuation rows start with ↳)"},
			{"t", "timestamps"},
		}},
		{"Anywhere", []helpRow{
			{"ctrl+p", "palette: every action and every docker compose command by name; enter runs, tab opens its flags"},
			{"mouse", "click a tile, row, tab, keycap, button or checkbox · double click opens · wheel scrolls · shift+drag selects text"},
			{"", "click outside or right click closes an overlay (not a running command or an edited form)"},
			{",", "settings: profiles, env files, dry-run, parallel, progress — applied to everything"},
			{"P", "back to the project list"},
			{"?", "this help"},
			{"q  ctrl+c", "quit (asks when operations run)"},
		}},
	}
}

func (m Model) helpLines(r rend) []string {
	t := r.t
	about := r.sp(1) + r.bold(t.fg, "About") + r.txt(t.muted, "  compose ") + r.txt(t.sub, orDefault(m.env.ComposeVersion, "unknown version"))
	if v := m.env.ServerVersion; v != "" {
		about += r.txt(t.muted, "  ·  engine ") + r.txt(t.sub, v)
	}
	if ctx := m.env.Context; ctx != "" {
		about += r.txt(t.muted, "  ·  context ") + r.txt(t.sub, ctx)
	}
	out := []string{about}
	for _, sec := range helpSections(m.screen) {
		out = append(out, "", r.sp(1)+r.bold(t.fg, sec.title))
		for _, row := range sec.rows {
			keys := padRight(row.keys, 16)
			out = append(out, r.sp(2)+r.bold(t.accent, keys)+r.txt(t.sub, row.what))
		}
	}
	return out
}

// helpMaxTop is how far the help can scroll.
func (m Model) helpMaxTop() int {
	return max(len(m.helpLines(rend{t: m.th}))-(min(m.height-2, 40)-4), 0)
}

func (m Model) viewHelp(r rend) string {
	t := r.t
	p := r.with(t.panel)
	width := min(m.width-6, 96)
	height := min(m.height-2, 40)
	all := m.helpLines(p)
	inner := height - 4
	top := min(m.ov.helpTop, max(len(all)-inner, 0))
	end := min(top+inner, len(all))
	body := append([]string{}, all[top:end]...)
	more := ""
	if len(all) > inner {
		more = fmt.Sprintf("%d–%d of %d · ↑↓ scroll", top+1, end, len(all))
	}
	body = append(body, "", p.sp(1)+p.keycap("esc")+p.txt(t.sub, " close   ")+p.txt(t.muted, more))
	title := p.bold(t.fg, "Keys") + p.txt(t.muted, " · "+map[screenID]string{scrProjects: "project list", scrBrowser: "folder browser", scrCockpit: "cockpit"}[m.screen])
	return p.box(title, "", body, width, min(height, len(body)+2), t.accent)
}
