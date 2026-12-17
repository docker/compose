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
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
	"gotest.tools/v3/assert"

	"github.com/docker/compose/v5/internal/tui/client"
)

// at is the cell where s starts on the screen.
func (h *harness) at(s string) (int, int) {
	h.t.Helper()
	for y, line := range strings.Split(h.screen(), "\n") {
		if i := strings.Index(line, s); i >= 0 {
			return ansi.StringWidth(line[:i]), y
		}
	}
	h.t.Fatalf("%q is not on the screen:\n%s", s, h.screen())
	return 0, 0
}

func (h *harness) clickAt(x, y int) {
	h.t.Helper()
	h.screen() // the frame the user sees: it holds what is clickable
	h.send(tea.MouseClickMsg{X: x, Y: y, Button: tea.MouseLeft})
	h.settle()
}

// atClickable is the first place where s is on the screen and something can be clicked.
func (h *harness) atClickable(s string) (int, int) {
	h.t.Helper()
	for y, line := range strings.Split(h.screen(), "\n") {
		for from := 0; ; {
			i := strings.Index(line[from:], s)
			if i < 0 {
				break
			}
			x := ansi.StringWidth(line[:from+i])
			if a, ok := h.m.hits.at(x+1, y); ok && a.kind != hitInside {
				return x, y
			}
			from += i + 1
		}
	}
	h.t.Fatalf("nothing clickable shows %q:\n%s", s, h.screen())
	return 0, 0
}

// click presses the left button on the first cell of s, a second after the last click.
func (h *harness) click(s string) {
	h.t.Helper()
	h.advance(time.Second)
	x, y := h.atClickable(s)
	h.clickAt(x+1, y)
}

func (h *harness) doubleClick(s string) {
	h.t.Helper()
	h.advance(time.Second)
	x, y := h.atClickable(s)
	h.clickAt(x+1, y)
	h.clickAt(x+1, y)
}

func (h *harness) wheel(s string, up bool) {
	h.t.Helper()
	x, y := h.at(s)
	b := tea.MouseWheelDown
	if up {
		b = tea.MouseWheelUp
	}
	h.screen()
	h.send(tea.MouseWheelMsg{X: x, Y: y, Button: b})
	h.settle()
}

var mouseSizes = [][2]int{{80, 24}, {200, 50}}

func TestClickingATileFocusesItAndDoubleClickOpensIt(t *testing.T) {
	for _, sz := range mouseSizes {
		h := newHarness(t, harnessOpts{w: sz[0], h: sz[1], dark: true})
		h.key("enter")
		assert.Equal(t, h.m.ck.focus, 0)
		// the tile of the cache service (second): its name is on the strip
		h.click("cache")
		assert.Equal(t, h.m.ck.snap.Services[h.m.ck.focus].Name, "cache", "%dx%d", sz[0], sz[1])
		h.doubleClick("db")
		if h.m.detailsInline() { // the details are already on screen: nothing to open
			assert.Assert(t, h.m.ov.kind == ovNone, "%dx%d", sz[0], sz[1])
			assert.Equal(t, h.m.ck.snap.Services[h.m.ck.focus].Name, "db")
			continue
		}
		assert.Assert(t, h.m.ov.kind == ovCard, "%dx%d: a double click opens the details", sz[0], sz[1])
		assert.Equal(t, h.m.ov.service, "db")
	}
}

func TestClickingAKeycapPressesTheKey(t *testing.T) {
	for _, sz := range mouseSizes {
		h := newHarness(t, harnessOpts{w: sz[0], h: sz[1], dark: true})
		h.key("enter")
		h.click("restart") // the label next to the keycap r
		assert.Assert(t, h.m.ov.kind == ovPicker, "%dx%d: the picker of r", sz[0], sz[1])
		h.key("esc")
		h.click("help")
		assert.Assert(t, h.m.ov.kind == ovHelp, "%dx%d", sz[0], sz[1])
		// a click outside the overlay closes it
		h.clickAt(0, h.m.height-1)
		assert.Assert(t, h.m.ov.kind == ovNone)
	}
}

func TestClickingATabSwitchesTheFocusCardTab(t *testing.T) {
	h := newHarness(t, harnessOpts{w: 200, h: 50, dark: true})
	h.key("enter")
	h.click("Stats")
	assert.Equal(t, h.m.ck.tab, 3)
	h.click("Config")
	assert.Equal(t, h.m.ck.tab, 4)
	h.click("Diagnosis")
	assert.Equal(t, h.m.ck.tab, 0)
}

func TestProjectListRowsAreClickable(t *testing.T) {
	for _, sz := range mouseSizes {
		h := newHarness(t, harnessOpts{w: sz[0], h: sz[1], dark: true})
		h.click("mailer")
		assert.Equal(t, h.m.proj.rows[h.m.proj.cursor].sum.Ref.Name, "mailer", "%dx%d", sz[0], sz[1])
		assert.Assert(t, h.m.screen == scrProjects)
		h.doubleClick("mailer")
		assert.Assert(t, h.m.screen == scrCockpit)
		assert.Equal(t, h.m.ck.ref.Name, "mailer")
	}
}

func TestWheelScrollsTheLogsAndTheViewer(t *testing.T) {
	h := newHarness(t, harnessOpts{w: 120, h: 40, dark: true})
	h.key("enter")
	h.waitFor("the log tail", func() bool { return h.m.ck.buf.Len() >= 23 })
	assert.Assert(t, h.m.ck.follow)
	h.wheel("logs", true)
	assert.Assert(t, !h.m.ck.follow, "scrolling up leaves the tail")
	assert.Equal(t, h.m.ck.skip, wheelLines)
	h.wheel("logs", false)
	assert.Assert(t, h.m.ck.follow)

	var lines []string
	for i := 0; i < 100; i++ {
		lines = append(lines, "line "+itoa(i))
	}
	h.fake.SetOutput("docker compose config", 0, lines...)
	h.key("ctrl+p")
	h.typeText("config parse")
	h.key("enter")
	h.waitContain("exit 0")
	h.mustContain("line 99")
	h.wheel("line 99", true)
	assert.Assert(t, !h.contains("line 99"), "the wheel scrolled the viewer up")
	for i := 0; i < 30; i++ {
		h.wheel("line", false)
	}
	h.mustContain("line 99")
}

func TestUpDialogIsMouseDrivenAndTheMouseCanLeaveIt(t *testing.T) {
	h := newHarness(t, harnessOpts{w: 120, h: 40, dark: true, fake: stoppedShop()})
	h.keysSeq("enter", "u")
	h.click("cache") // a click marks a service
	h.click("queue")
	assert.DeepEqual(t, h.m.ov.up.targets(), []string{"cache", "queue"})
	h.click("pull ") // the pull line cycles the policy
	assert.Equal(t, h.m.ov.up.pull, client.PullAlways)
	h.click("all") // the keycap a
	assert.Equal(t, len(h.m.ov.up.targets()), 0, "all marked is every service")
	h.click("run") // enter
	assert.DeepEqual(t, h.fake.Calls(), []string{"docker compose up -d --pull always"})

	h2 := newHarness(t, harnessOpts{w: 120, h: 40, dark: true, fake: stoppedShop()})
	h2.keysSeq("enter", "b")
	h2.clickAt(0, h2.m.height-1) // outside
	assert.Assert(t, h2.m.ov.kind == ovNone)
	assert.Equal(t, len(h2.fake.Calls()), 0)
}

func TestConfirmButtonsAreClickableAndStayArmed(t *testing.T) {
	h := newHarness(t, harnessOpts{w: 120, h: 40, dark: true})
	h.keysSeq("enter", "D")
	h.click("delete volumes") // the checkbox
	assert.Assert(t, h.m.ov.cf.act.Volumes)
	h.click("Down")
	assert.Equal(t, len(h.fake.Calls()), 0, "not armed yet: the click is ignored")
	h.send(armMsg{id: h.m.ov.cf.id})
	h.click("Down")
	assert.Assert(t, h.m.ov.kind == ovNone)
	assert.DeepEqual(t, h.fake.Calls(), []string{"docker compose down --remove-orphans --volumes"})

	h2 := newHarness(t, harnessOpts{w: 120, h: 40, dark: true})
	h2.keysSeq("enter", "D")
	h2.click("Cancel")
	assert.Assert(t, h2.m.ov.kind == ovNone)
}

func TestPaletteItemsAreClickableAndRunAtOnce(t *testing.T) {
	h := newHarness(t, harnessOpts{w: 120, h: 40, dark: true})
	h.keysSeq("enter", "ctrl+p")
	h.typeText("restart worker")
	h.click("restart worker")
	assert.DeepEqual(t, h.fake.Calls(), []string{"docker compose restart worker"})
}

func TestFormFieldsAreClickable(t *testing.T) {
	h := newHarness(t, harnessOpts{w: 120, h: 40, dark: true})
	h.keysSeq("enter", "ctrl+p")
	h.typeText("up create")
	h.key("tab")
	h.click("--build")
	assert.Assert(t, h.m.ov.fm.field("build").on == false)
	x, y := h.atClickable("--build")
	h.clickAt(x+26, y) // the switch itself
	assert.Assert(t, h.m.ov.fm.field("build").on)
	h.mustContain("$ docker compose up --build -d")
	x, y = h.atClickable("○ cache")
	h.clickAt(x, y) // a service chip
	h.mustContain("cache")
	assert.Assert(t, h.m.ov.fm.fields[0].marks["cache"])
}

func TestMouseCanBeSwitchedOff(t *testing.T) {
	h := newHarness(t, harnessOpts{w: 120, h: 40, dark: true})
	assert.Equal(t, h.m.View().MouseMode, tea.MouseModeCellMotion)
	h.m.opts.NoMouse = true
	assert.Equal(t, h.m.View().MouseMode, tea.MouseModeNone)
	h.key("enter")
	h.click("cache")
	assert.Equal(t, h.m.ck.focus, 0)
}

func TestTheMarksNeverReachTheTerminal(t *testing.T) {
	for _, sz := range mouseSizes {
		h := newHarness(t, harnessOpts{w: sz[0], h: sz[1], dark: true})
		h.key("enter")
		for _, keys := range [][]string{nil, {"ctrl+p"}, {"esc", "u"}, {"esc", "D"}, {"esc", "?"}} {
			h.keysSeq(keys...)
			assert.Assert(t, !strings.Contains(h.m.View().Content, "]777;"), "%dx%d after %v", sz[0], sz[1], keys)
		}
	}
}

func TestExtractHitsHandlesNestingWideCharsAndTruncation(t *testing.T) {
	reg := &hitReg{}
	r := rend{t: NewTheme(true), reg: reg}
	line := "ab" + r.hit(hitAct{kind: hitFocus, n: 1}, "日本"+r.hit(hitAct{kind: hitTab, n: 2}, "x")) + "cd"
	clean, rects := extractHits(line, reg)
	assert.Equal(t, clean, "ab日本xcd")
	assert.Equal(t, len(rects), 2)
	inner, outer := rects[0], rects[1]
	assert.Equal(t, inner.x0, 6) // two wide characters take four cells
	assert.Equal(t, inner.x1, 7)
	assert.Equal(t, outer.x0, 2)
	assert.Equal(t, outer.x1, 7)
	// a mark whose end was cut off by a truncation runs to the end of the line
	cut := "ab" + r.hit(hitAct{kind: hitFocus}, "xyz")
	cut, _, _ = strings.Cut(cut, "\x1b]777;e")
	_, rects = extractHits(cut, reg)
	assert.Equal(t, len(rects), 1)
	assert.Equal(t, rects[0].x1, 5)
	// without a register nothing is marked at all
	assert.Equal(t, rend{t: NewTheme(true)}.hit(hitAct{}, "s"), "s")
	var box hitBox
	box.set(rects)
	_, ok := box.at(1, 0)
	assert.Assert(t, !ok)
	_, ok = box.at(3, 0)
	assert.Assert(t, ok)
}

func TestTheProblemBannerIsClickable(t *testing.T) {
	for _, sz := range mouseSizes {
		h := newHarness(t, harnessOpts{w: sz[0], h: sz[1], dark: true})
		h.key("enter")
		h.click("api is unhealthy")
		assert.Assert(t, h.m.ov.kind == ovDiag, "%dx%d: the diagnosis", sz[0], sz[1])
		h.clickAt(0, h.m.height-1)
		assert.Assert(t, h.m.ov.kind == ovNone)
	}
}

func TestBrowserRowsAndPlacesAreClickable(t *testing.T) {
	root := t.TempDir()
	for _, d := range []string{"alpha", "beta", "gamma"} {
		assert.NilError(t, os.MkdirAll(filepath.Join(root, d, "sub"), 0o755))
	}
	for _, sz := range mouseSizes {
		h := newHarness(t, harnessOpts{w: sz[0], h: sz[1], dark: true, home: root, start: root})
		h.key("o")
		h.waitContain("gamma")
		h.click("gamma") // the cursor goes to the row
		assert.Equal(t, h.m.cursorLine(), 2, "%dx%d", sz[0], sz[1])
		h.click("alpha")
		assert.Equal(t, h.m.cursorLine(), 0)
		h.doubleClick("beta") // a double click goes into the folder
		h.waitContain("sub")
		assert.Equal(t, filepath.Base(h.m.br.dir), "beta")
		h.wheel("sub", false) // the wheel moves in the list
		h.click("help")
		assert.Assert(t, h.m.ov.kind == ovHelp)
	}
}

func TestClickOnAServiceWhileFilteringMarksItWithoutTypingASpace(t *testing.T) {
	h := newHarness(t, harnessOpts{w: 120, h: 40, dark: true, fake: stoppedShop()})
	h.keysSeq("enter", "u", "/", "c")
	h.click("cache")
	assert.Equal(t, h.m.ov.up.filter, "c")
	assert.DeepEqual(t, h.m.ov.up.targets(), []string{"cache"})
}

func TestAStrayClickDoesNotInterruptACommandOrDiscardAForm(t *testing.T) {
	h := newHarness(t, harnessOpts{w: 120, h: 40, dark: true})
	h.fake.BlockOutput()
	h.keysSeq("enter", "ctrl+p")
	h.typeText("stop services")
	h.key("tab")
	h.key("enter")
	h.waitContain("running")
	h.clickAt(0, h.m.height-1)
	assert.Assert(t, h.m.ov.kind == ovViewer, "a running command that changes things is not closed by a stray click")
	h.key("esc")

	f := newHarness(t, harnessOpts{w: 120, h: 40, dark: true})
	f.keysSeq("enter", "ctrl+p")
	f.typeText("stop services")
	f.keysSeq("tab", "down", "5")
	f.clickAt(0, f.m.height-1)
	assert.Assert(t, f.m.ov.kind == ovForm, "a form with something typed in it is not discarded by a stray click")
	f.key("esc")

	g := newHarness(t, harnessOpts{w: 120, h: 40, dark: true})
	g.keysSeq("enter", "ctrl+p")
	g.typeText("stop services")
	g.key("tab")
	g.clickAt(0, g.m.height-1)
	assert.Assert(t, g.m.ov.kind == ovNone, "an untouched form closes")
}

func TestTheWheelInHelpNeverRunsPastTheEnd(t *testing.T) {
	h := newHarness(t, harnessOpts{w: 80, h: 24, dark: true})
	h.keysSeq("enter", "?")
	for i := 0; i < 30; i++ {
		h.wheel("Keys", false)
	}
	assert.Assert(t, h.m.ov.helpTop <= h.m.helpMaxTop())
	before := h.screen()
	h.wheel("Keys", true)
	assert.Assert(t, h.screen() != before, "one notch up moves at once")
}

func TestASecondClickOnSomethingElseIsNotADoubleClick(t *testing.T) {
	h := newHarness(t, harnessOpts{w: 120, h: 40, dark: true})
	h.key("enter")
	h.advance(time.Second)
	x, y := h.atClickable("restart")
	h.clickAt(x+1, y) // opens the picker
	assert.Assert(t, h.m.ov.kind == ovPicker)
	h.clickAt(x+1, y) // same cell, at once: whatever is there now, it is a first click
	assert.Assert(t, !h.m.click.at.IsZero())
	assert.Equal(t, h.m.click.ov, ovPicker)
}

func TestTheMarksNeverReachTheTerminalOnAnyScreen(t *testing.T) {
	for _, noColor := range []bool{false, true} {
		for _, sz := range [][2]int{{80, 24}, {100, 30}, {200, 50}} {
			h := newHarness(t, harnessOpts{w: sz[0], h: sz[1], dark: true, noColor: noColor, home: t.TempDir()})
			check := func(what string) {
				assert.Assert(t, !strings.Contains(h.m.View().Content, "]777;"), "%dx%d noColor=%v: %s", sz[0], sz[1], noColor, what)
			}
			check("projects")
			h.key("o")
			check("browser")
			h.key("esc")
			h.keysSeq("enter")
			for _, step := range [][]string{{"ctrl+p"}, {"esc", ","}, {"esc", "enter", "enter"}, {"esc", "!"}, {"esc", "b"}, {"esc", "D"}, {"esc", "q"}} {
				h.keysSeq(step...)
				check(strings.Join(step, " "))
			}
			h.key("esc")
			h.keysSeq("ctrl+p")
			h.typeText("stop services")
			h.key("tab")
			check("form")
			h.key("esc")
			h.keysSeq("ctrl+p")
			h.typeText("ps list")
			h.key("enter")
			h.waitContain("exit 0")
			check("viewer")
		}
	}
}
