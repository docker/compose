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
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"

	"charm.land/bubbles/v2/filepicker"
	"charm.land/bubbles/v2/key"
	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/docker/compose/v5/internal/tui/client"
)

// The directory browser is the Bubbles filepicker, wrapped with what Compose
// needs: it can reach any directory (parents up to the drive root, ~, /, a typed
// path, the folders of known projects), shows which folder holds a compose file
// and opens it with one key.

type browserState struct {
	fp       filepicker.Model
	started  bool
	dir      string
	hidden   bool
	composes []string // compose files found in dir, primary first
	scanErr  string
	path     input // typed path
	known    []string
	pickerH  int
	screenH  int
	screenW  int
	count    int // entries of the folder, to size the list to its content
}

const maxPickerH = 22

func pickerHeight(screenH int) int { return max(min(screenH-11, maxPickerH), 5) }

func newPicker(dir string, hidden bool, height int) filepicker.Model {
	fp := filepicker.New()
	fp.CurrentDirectory = dir
	fp.ShowPermissions = false
	fp.ShowSize = false
	fp.ShowHidden = hidden
	fp.FileAllowed = true
	fp.DirAllowed = false
	fp.AllowedTypes = []string{".yaml", ".yml"}
	fp.AutoHeight = false
	fp.Cursor = ">"
	fp.KeyMap.Back = key.NewBinding(key.WithKeys("h", "backspace", "left"), key.WithHelp("h", "parent folder"))
	fp.KeyMap.GoToTop = key.NewBinding(key.WithKeys("home"), key.WithHelp("home", "first"))
	fp.KeyMap.GoToLast = key.NewBinding(key.WithKeys("end"), key.WithHelp("end", "last"))
	fp.KeyMap.Down = key.NewBinding(key.WithKeys("j", "down"), key.WithHelp("↓", "down"))
	fp.KeyMap.Up = key.NewBinding(key.WithKeys("k", "up"), key.WithHelp("↑", "up"))
	fp.SetHeight(height)
	return fp
}

func themedPicker(fp filepicker.Model, t Theme) filepicker.Model {
	st := lipgloss.NewStyle
	fp.Styles.Cursor = st().Foreground(t.accent).Bold(true)
	fp.Styles.Selected = st().Foreground(t.accent).Bold(true)
	fp.Styles.DisabledCursor = st().Foreground(t.muted)
	fp.Styles.DisabledSelected = st().Foreground(t.sub)
	fp.Styles.Directory = st().Foreground(t.svc[0]).Bold(true)
	fp.Styles.File = st().Foreground(t.fg)
	fp.Styles.DisabledFile = st().Foreground(t.muted)
	fp.Styles.Symlink = st().Foreground(t.svc[3])
	fp.Styles.EmptyDirectory = st().Foreground(t.muted).PaddingLeft(2).SetString("Empty folder — ← goes to the parent folder.")
	return fp
}

func (b browserState) resize(width, height int) browserState {
	b.screenW, b.screenH = width, height
	return b.fit()
}

// fit sizes the list to the folder: tall enough for its entries, within what
// the screen offers, so that a small folder is not a giant empty box.
func (b browserState) fit() browserState {
	b.pickerH = min(pickerHeight(b.screenH), max(b.count+1, 6))
	if b.started {
		b.fp.SetHeight(b.pickerH)
		// the picker only widens its window on a resize message (AutoHeight is off)
		b.fp, _ = b.fp.Update(tea.WindowSizeMsg{Width: b.screenW, Height: b.screenH})
	}
	return b
}

var (
	primaryNames  = []string{"compose.yaml", "compose.yml", "docker-compose.yaml", "docker-compose.yml"}
	composeLike   = regexp.MustCompile(`^(docker-)?compose(\..+)?\.ya?ml$`)
	overrideNames = map[string]string{
		"compose.yaml": "compose.override.yaml", "compose.yml": "compose.override.yml",
		"docker-compose.yaml": "docker-compose.override.yaml", "docker-compose.yml": "docker-compose.override.yml",
	}
)

// composeFilesIn picks the compose files among names: the first primary file
// (in Compose's own precedence), then its override when present, then the
// other compose-looking files.
func composeFilesIn(names []string) []string {
	set := map[string]bool{}
	for _, n := range names {
		set[n] = true
	}
	var out []string
	for _, p := range primaryNames {
		if set[p] {
			out = append(out, p)
			if o := overrideNames[p]; set[o] {
				out = append(out, o)
			}
			break
		}
	}
	var rest []string
	for _, n := range names {
		if composeLike.MatchString(n) && !contains(out, n) {
			rest = append(rest, n)
		}
	}
	sort.Strings(rest)
	return append(out, rest...)
}

func contains(l []string, s string) bool {
	for _, x := range l {
		if x == s {
			return true
		}
	}
	return false
}

func scanCmd(path string, hidden bool) tea.Cmd {
	return func() tea.Msg {
		entries, err := os.ReadDir(path)
		if err != nil {
			return dirMsg{path: path, err: err}
		}
		var names []string
		count := 0
		for _, e := range entries {
			if !e.IsDir() {
				names = append(names, e.Name())
			}
			if hidden || !strings.HasPrefix(e.Name(), ".") {
				count++
			}
		}
		return dirMsg{path: path, composes: composeFilesIn(names), count: count}
	}
}

type gotoMsg struct {
	path string
	dir  bool
	err  error
}

func gotoCmd(path string) tea.Cmd {
	return func() tea.Msg {
		fi, err := os.Stat(path)
		if err != nil {
			return gotoMsg{path: path, err: err}
		}
		return gotoMsg{path: path, dir: fi.IsDir()}
	}
}

func rootOf(p string) string {
	if v := filepath.VolumeName(p); v != "" {
		return v + string(filepath.Separator)
	}
	return string(filepath.Separator)
}

func expandPath(p, home, cwd string) string {
	p = strings.TrimSpace(p)
	switch {
	case p == "~":
		p = home
	case strings.HasPrefix(p, "~/"), strings.HasPrefix(p, "~"+string(filepath.Separator)):
		p = filepath.Join(home, p[2:])
	case !filepath.IsAbs(p):
		p = filepath.Join(cwd, p)
	}
	return filepath.Clean(p)
}

// enterBrowser opens the browser on the working directory (or where it was).
func (m Model) enterBrowser() (tea.Model, tea.Cmd) {
	m.prev = m.screen
	m.screen = scrBrowser
	m.br.known = knownDirs(m.proj.list, m.proj.here)
	dir := m.br.dir
	if !m.br.started {
		dir = m.opts.StartDir
		if dir == "" {
			dir = m.opts.Home
		}
		if dir == "" {
			dir = rootOf("")
		}
	}
	return m.gotoDir(dir)
}

func knownDirs(list []client.ProjectSummary, here *client.Ref) []string {
	seen := map[string]bool{}
	var out []string
	add := func(d string) {
		if d != "" && !seen[d] {
			seen[d] = true
			out = append(out, d)
		}
	}
	if here != nil {
		add(here.WorkingDir)
	}
	for _, s := range list {
		add(s.Ref.WorkingDir)
	}
	sort.Strings(out)
	return out
}

// gotoDir points the picker at dir: a fresh filepicker (so that its back
// stack is reset) plus a scan for compose files.
func (m Model) gotoDir(dir string) (tea.Model, tea.Cmd) {
	m.br.screenW, m.br.screenH, m.br.count = m.width, m.height, 0
	m.br = m.br.fit()
	m.br.fp = newPicker(dir, m.br.hidden, m.br.pickerH)
	m.br.started, m.br.dir = true, dir
	m.br.composes, m.br.scanErr = nil, ""
	return m, tea.Batch(m.br.fp.Init(), scanCmd(dir, m.br.hidden))
}

func (m Model) keysBrowser(k tea.KeyPressMsg) (tea.Model, tea.Cmd) {
	if m.br.path.on {
		switch k.String() {
		case "esc":
			m.br.path = input{}
		case "enter":
			p := expandPath(m.br.path.val, m.opts.Home, m.opts.StartDir)
			m.br.path = input{}
			return m, gotoCmd(p)
		case "tab":
			m.br.path.val = completeDir(expandPath(m.br.path.val, m.opts.Home, m.opts.StartDir), m.br.path.val)
		default:
			m.br.path = m.br.path.handle(k)
		}
		return m, nil
	}
	switch s := k.String(); s {
	case "esc":
		m.screen = m.prev
		if m.screen == scrBrowser {
			m.screen = scrProjects
		}
		return m, nil
	case "~":
		return m.gotoDir(m.opts.Home)
	case "/":
		return m.gotoDir(rootOf(m.br.dir))
	case "c":
		return m.gotoDir(m.opts.StartDir)
	case "g":
		m.br.path = input{on: true, val: m.br.dir + string(filepath.Separator)}
		return m, nil
	case ".":
		m.br.hidden = !m.br.hidden
		return m.gotoDir(m.br.dir)
	case "o":
		return m.openHere()
	case "1", "2", "3", "4", "5", "6", "7", "8", "9":
		if i := int(s[0] - '1'); i < len(m.br.known) {
			return m.gotoDir(m.br.known[i])
		}
		return m, nil
	}
	return m.updateBrowser(k)
}

// completeDir extends a typed path to the unique matching sub-directory.
func completeDir(abs, typed string) string {
	if strings.HasSuffix(typed, string(filepath.Separator)) {
		return typed
	}
	parent, base := filepath.Dir(abs), filepath.Base(abs)
	entries, err := os.ReadDir(parent)
	if err != nil {
		return typed
	}
	var match []string
	for _, e := range entries {
		if e.IsDir() && strings.HasPrefix(e.Name(), base) {
			match = append(match, e.Name())
		}
	}
	if len(match) == 1 {
		return filepath.Join(parent, match[0]) + string(filepath.Separator)
	}
	return typed
}

func (m Model) openHere() (tea.Model, tea.Cmd) {
	if len(m.br.composes) == 0 {
		return m.toast("no compose file in this folder — open a .yaml with enter, or move to another folder", true)
	}
	var paths []string
	for _, f := range m.br.composes {
		if len(paths) == 0 || overrideNames[m.br.composes[0]] == f {
			paths = append(paths, filepath.Join(m.br.dir, f))
		}
	}
	return m, openCmd(m.opts.Context, m.opts.Client, paths)
}

// updateBrowser feeds the picker and reacts to what it reports.
func (m Model) updateBrowser(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case dirMsg:
		if msg.path == m.br.dir {
			m.br.count = msg.count
			m.br = m.br.fit()
			m.br.composes = msg.composes
			m.br.scanErr = ""
			if msg.err != nil {
				m.br.scanErr = firstLine(msg.err.Error())
			}
		}
		return m, nil
	case gotoMsg:
		switch {
		case msg.err != nil:
			return m.toast(firstLine(msg.err.Error()), true)
		case msg.dir:
			return m.gotoDir(msg.path)
		default:
			return m, openCmd(m.opts.Context, m.opts.Client, []string{msg.path})
		}
	}
	if !m.br.started {
		return m, nil
	}
	before := m.br.fp.CurrentDirectory
	var cmd tea.Cmd
	m.br.fp, cmd = m.br.fp.Update(msg)
	cmds := []tea.Cmd{cmd}
	if after := m.br.fp.CurrentDirectory; after != before {
		m.br.dir = after
		m.br.composes, m.br.scanErr = nil, ""
		cmds = append(cmds, scanCmd(after, m.br.hidden))
	}
	if ok, p := m.br.fp.DidSelectFile(msg); ok {
		cmds = append(cmds, openCmd(m.opts.Context, m.opts.Client, []string{p}))
		m.br.fp.Path = ""
	}
	return m, tea.Batch(cmds...)
}

// ───────────────────────────── view ─────────────────────────────

func (m Model) browserHints() []keyHint {
	if m.br.path.on {
		return []keyHint{{"enter", "go", 0, 0}, {"tab", "complete", 1, 0}, {"esc", "cancel", 0, 0}}
	}
	return []keyHint{
		{"o", "open here", 0, 0},
		{"enter", "open", 1, 0},
		{"←", "up", 1, 0},
		{"~", "home", 3, 1},
		{"/", "root", 4, 1},
		{"g", "path", 2, 1},
		{".", "hidden", 5, 1},
		{"esc", "back", 1, 2},
		{"?", "help", 0, 2},
		{"q", "quit", 0, 2},
	}
}

func (m Model) viewBrowser(r rend) string {
	t := r.t
	width, height := m.width, m.height
	lines := []string{m.header(r, "open a compose file", width), r.sp(width)}
	wide := width >= 120
	sideW := 0
	mainW := width
	if wide {
		sideW = min(56, width*3/10)
		mainW = width - sideW - 1
	}
	pickerH := m.br.pickerH
	if pickerH == 0 {
		pickerH = pickerHeight(height)
	}
	fp := themedPicker(m.br.fp, t)
	var body []string
	// path line
	if m.br.path.on {
		body = append(body, r.txt(t.accent, "go to ")+r.txt(t.fg, m.br.path.val)+r.txt(t.accent, t.ch("▏", "_")))
	} else {
		body = append(body, r.txt(t.muted, "in ")+r.bold(t.fg, shortPath(m.br.dir, m.opts.Home)))
	}
	body = append(body, m.composeLine(r))
	for i, l := range strings.Split(strings.TrimRight(fp.View(), "\n"), "\n") {
		body = append(body, r.hit(hitAct{kind: hitCursor, n: i}, r.pad(l, mainW-4))) // the whole row is clickable
	}
	panelH := pickerH + 4
	main := r.box(r.bold(t.fg, "Folders"), r.txt(t.muted, "any folder on this machine"), body, mainW, panelH, t.accent)
	col := main
	if rest := height - 2 - panelH - 4; rest >= 6 {
		col = lipgloss.JoinVertical(lipgloss.Left, main, m.browserTips(r, mainW, min(rest, 8)))
	}
	out := col
	if wide {
		out = lipgloss.JoinHorizontal(lipgloss.Top, col, " ", m.placesPanel(r, sideW, max(panelH, 12)))
	}
	lines = append(lines, out)
	s := strings.Join(lines, "\n")
	if gap := height - lipgloss.Height(s) - 2; gap > 0 {
		s += strings.Repeat("\n", gap)
	}
	return s + "\n" + r.footer(m.browserHints(), width) + "\n" + m.statusLine(r, width)
}

func (m Model) composeLine(r rend) string {
	t := r.t
	switch {
	case m.br.scanErr != "":
		return r.txt(t.err, t.ch("✗", "x")+" "+m.br.scanErr)
	case len(m.br.composes) > 0:
		here := r.txt(t.ok, t.ch("◆", "*")+" compose project here: ") + r.bold(t.fg, strings.Join(m.br.composes, " + "))
		return here + r.txt(t.sub, "   press ") + r.hitKey("o", r.keycap("o")) + r.txt(t.sub, " to open it")
	}
	return r.txt(t.muted, "no compose file in this folder — go into a folder, or "+"open a .yaml with enter")
}

func (m Model) placesPanel(r rend, width, height int) string {
	t := r.t
	row := func(k, label, path string) string {
		return r.hitKey(k, r.sp(1)+r.keycap(k)+r.sp(1)+r.txt(t.fg, padRight(label, 9))+r.txt(t.muted, shortPath(path, m.opts.Home)))
	}
	body := []string{
		"",
		row("~", "home", m.opts.Home),
		row("/", "root", rootOf(m.br.dir)),
		row("c", "start", m.opts.StartDir),
		row("g", "type", "a path, tab completes"),
	}
	if len(m.br.known) > 0 {
		body = append(body, "", r.sp(1)+r.txt(t.muted, "projects known to the engine"))
		for i, d := range m.br.known {
			if i >= 9 {
				break
			}
			body = append(body, r.hitKey(itoa(i+1), r.sp(1)+r.keycap(itoa(i+1))+r.sp(1)+r.txt(t.sub, shortPath(d, m.opts.Home))))
		}
	}
	return r.box(r.bold(t.fg, "Places"), r.txt(t.muted, "jump anywhere"), body, width, height, t.border)
}

func (m Model) browserTips(r rend, width, height int) string {
	t := r.t
	body := []string{
		"",
		r.sp(1) + r.txt(t.sub, "Folders show first, then files; only ") + r.bold(t.fg, ".yaml/.yml") + r.txt(t.sub, " files can be opened."),
		r.sp(1) + r.keycap("←") + r.txt(t.sub, " goes up to the root of the drive — a project can be anywhere on disk."),
		r.sp(1) + r.keycap("o") + r.txt(t.sub, " opens the compose file of the folder you are in (with its override file when present)."),
	}
	return r.box(r.bold(t.fg, "How it works"), "", body, width, height, t.border)
}

// cursorLine is the row of the folder list the cursor is on.
func (m Model) cursorLine() int {
	fp := themedPicker(m.br.fp, m.th)
	for i, l := range strings.Split(strings.TrimRight(ansi.Strip(fp.View()), "\n"), "\n") {
		if strings.HasPrefix(l, ">") {
			return i
		}
	}
	return 0
}
