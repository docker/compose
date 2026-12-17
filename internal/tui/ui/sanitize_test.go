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
	"reflect"
	"slices"
	"strings"
	"testing"

	"gotest.tools/v3/assert"

	"github.com/docker/compose/v5/internal/tui/client"
	"github.com/docker/compose/v5/internal/tui/client/fake"
)

// What compose files, the engine, paths and container output can hold: escape
// sequences that move the cursor, clear the screen, set the title, switch the
// screen, and a forged click mark.
const hostile = "\x1b]777;h;0\x07\x1b[2J\x1b[1;1H\x1b]0;pwned\x07\x1b[?1049l\x1bP1$r\x1b\\\x1b_Gi=1\x1b\\\r\b\x07\x1b[31m"

// taint puts the hostile prefix in front of every string reachable from v.
func taint(v reflect.Value) {
	switch v.Kind() {
	case reflect.String:
		if v.CanSet() {
			v.SetString(hostile + v.String())
		}
	case reflect.Pointer, reflect.Interface:
		if !v.IsNil() {
			taint(v.Elem())
		}
	case reflect.Struct:
		for i := 0; i < v.NumField(); i++ {
			if v.Type().Field(i).IsExported() {
				taint(v.Field(i))
			}
		}
	case reflect.Slice, reflect.Array:
		for i := 0; i < v.Len(); i++ {
			taint(v.Index(i))
		}
	}
}

// onlyTextAndColours fails when the frame holds anything the terminal could act on.
func onlyTextAndColours(t *testing.T, what, frame string) {
	t.Helper()
	for i := 0; i < len(frame); i++ {
		c := frame[i]
		switch {
		case c == 0x1b:
			j := i + 1
			assert.Assert(t, j < len(frame) && frame[j] == '[', "%s: an escape that is not a CSI at %q", what, frame[max(i-10, 0):min(i+20, len(frame))])
			j++
			for j < len(frame) && (frame[j] >= '0' && frame[j] <= '9' || frame[j] == ';' || frame[j] == ':') {
				j++
			}
			assert.Assert(t, j < len(frame) && frame[j] == 'm', "%s: a CSI that is not a colour at %q", what, frame[max(i-10, 0):min(i+20, len(frame))])
			i = j
		case c < 0x20 && c != '\n', c == 0x7f:
			t.Fatalf("%s: control character %#x at %q", what, c, frame[max(i-10, 0):min(i+20, len(frame))])
		}
	}
	assert.Assert(t, !strings.Contains(frame, "]777;") && !strings.Contains(frame, "pwned"), what)
}

func hostileFake(t *testing.T) *fake.Fake {
	t.Helper()
	f := fake.New()
	ref := fake.ShopRef
	ref.ConfigFiles = slices.Clone(ref.ConfigFiles) // the fixture is shared: never taint it in place
	sum := client.ProjectSummary{Ref: ref, Status: "running(9)", Running: 9}
	snap := fake.Shop().Snapshots("shop")
	snap.Ref = ref // not the shared fixture
	in := client.Inspection{Container: "c", Status: "unhealthy", StateError: "e", Probe: client.Probe{Test: "t"}, Probes: []client.ProbeResult{{Output: "o"}}}
	taint(reflect.ValueOf(&ref))
	taint(reflect.ValueOf(&sum))
	taint(reflect.ValueOf(&snap))
	taint(reflect.ValueOf(&in))
	snap.Ref, sum.Ref = ref, ref
	logs := []client.LogLine{{Service: snap.Services[0].Name, Replica: "r", Text: "log line"}, {Service: snap.Services[1].Name, Text: "second", Stderr: true}}
	for i := range logs {
		taint(reflect.ValueOf(&logs[i]))
	}
	f.AddProject(sum, snap, logs, ref.ConfigFiles...)
	f.SetHere(&ref)
	f.SetInspection(ref.Name, snap.Services[0].Name, in)
	f.EnvInfo = client.Env{Context: hostile + "ctx", Host: hostile + "host", ServerVersion: hostile + "1"}
	f.SetOutput("docker compose ps", 0, hostile+"NAME", hostile+"shop-api-1")
	f.SetOutput((client.Action{Command: "ps"}).CLI(ref), 0, hostile+"NAME", hostile+"shop-api-1")
	return f
}

func TestNoStringFromOutsideCanTouchTheScreenOrForgeAClick(t *testing.T) {
	for _, sz := range [][2]int{{80, 24}, {200, 50}} {
		h := newHarness(t, harnessOpts{w: sz[0], h: sz[1], dark: true, fake: hostileFake(t)})
		check := func(what string) {
			t.Helper()
			onlyTextAndColours(t, what, h.m.View().Content)
		}
		check("projects")
		h.key("enter")
		h.waitFor("the logs", func() bool { return h.m.ck.buf.Len() >= 2 })
		h.advance(3 * 1e9)
		check("cockpit")
		for i := 0; i < len(tabNames); i++ {
			h.advance(1e9)
			check("tab " + tabNames[i])
			h.key("]")
		}
		screens := [][]string{{"enter"}, {"esc", "!"}, {"esc", "U"}, {"esc", "b"}, {"esc", "D"}, {"esc", "r"}}
		screens = append(screens, []string{"esc", "@"}, []string{"esc", "?"}, []string{"esc", ","}, []string{"esc", "ctrl+p"}, []string{"esc", "/"}, []string{"esc", "esc"})
		for _, keys := range screens {
			h.keysSeq(keys...)
			check(strings.Join(keys, " "))
		}
		h.keysSeq("ctrl+p")
		h.typeText("ps list")
		h.key("enter")
		h.waitContain("exit 0")
		check("viewer")
		h.key("esc")
		h.keysSeq("ctrl+p")
		h.typeText("exec execute")
		h.key("tab")
		check("form")
		h.key("esc")
		h.key("P")
		check("projects again")
	}
}

func TestAFilenameWithEscapesDoesNotTouchTheBrowser(t *testing.T) {
	root := t.TempDir()
	assert.NilError(t, os.MkdirAll(filepath.Join(root, "evil"+hostile+"dir"), 0o755))
	assert.NilError(t, os.WriteFile(filepath.Join(root, "compose"+hostile+".yaml"), nil, 0o644))
	h := newHarness(t, harnessOpts{w: 120, h: 40, dark: true, home: root, start: root})
	h.key("o")
	h.waitContain("evil")
	onlyTextAndColours(t, "browser", h.m.View().Content)
}

func TestAForgedMarkIsNotAClickableRegion(t *testing.T) {
	reg := &hitReg{acts: []hitAct{{kind: hitKeys, keys: []string{"D"}}}}
	forged := "\x1b]777;h;0\x07boom\x1b]777;e\x07 and \x1b]777;h;" + "deadbeef" + ";0\x07boom2\x1b]777;e;deadbeef\x07"
	clean, rects := extractHits(forged, reg)
	assert.Equal(t, len(rects), 0)
	assert.Equal(t, strings.Contains(sanitizeFrame(clean), "777"), false)
	assert.Equal(t, sanitizeFrame("a\x1b[2Jb\x1b[31mc\x1b]0;t\x07d\x1bPq\x1b\\e\x07\x08f\tg"), "ab\x1b[31mcdefg")
	assert.Equal(t, cleanLine("a\x1b[2Jb\x1b]0;t\x07c\x01d\u0085e"), "abcde")
}

func TestTheSanitiserNeverCrossesALineOrKeepsAConcealingStyle(t *testing.T) {
	// an unterminated string ends at the line, the rest of the frame is intact
	assert.Equal(t, sanitizeFrame("row1 \x1b]0;evil\nrow2 \x1b[31mred\x1b[0m\nrow3"), "row1 \nrow2 \x1b[31mred\x1b[0m\nrow3")
	// a lone ESC does not eat the line feed, nor the escape that follows it
	assert.Equal(t, sanitizeFrame("a\x1b\nb"), "a\nb")
	assert.Equal(t, sanitizeFrame("a\x1b\x1b[31mb"), "a\x1b[31mb")
	// conceal and blink are not colours; extended colours are
	assert.Equal(t, sanitizeFrame("x\x1b[8mhidden\x1b[5mblink\x1b[38;5;5mok\x1b[38;2;8;5;6mrgb\x1b[1;7mrev"), "xhiddenblink\x1b[38;5;5mok\x1b[38;2;8;5;6mrgb\x1b[1;7mrev")
	// padded numbers are numbers, an unknown extended-colour mode is not a colour argument
	assert.Equal(t, sanitizeFrame("a\x1b[08mb\x1b[005mc\x1b[38;5;1;08md\x1b[38;1;8me\x1b[38;;8mf\x1b[mg\x1b[;mh"), "abcdef\x1b[mg\x1b[;mh")
	// what the renderer reads differently is dropped: a wrapped number, a truncated or sub-parameter colour, more than 32 parameters
	assert.Equal(t, sanitizeFrame("a\x1b[4294967304mb\x1b[38;5mc\x1b[38;2;8md\x1b[38:5;31me\x1b["+strings.Repeat("0;", 32)+"1mf\x1b[38;5;5mg\x1b[38;2;1;2;3mh"), "abcdef\x1b[38;5;5mg\x1b[38;2;1;2;3mh")
	// an extended colour of an unknown mode is not a colour either
	assert.Equal(t, sanitizeFrame("a\x1b[38mb\x1b[38;3;100mc\x1b[1md"), "abc\x1b[1md")
	// printable Latin-1 is not a C1 control
	assert.Assert(t, !hasControl("© 12 °C ½"))
	// bidi overrides and bytes that are not UTF-8
	assert.Equal(t, sanitizeFrame("a\u202eb\x80c"), "abc")
	assert.Equal(t, cleanLine("a\u2066b"), "ab")
}

func TestUpDialogGenericPathHonoursDryRunAndReadOnly(t *testing.T) {
	h := newHarness(t, harnessOpts{w: 120, h: 40, dark: true, fake: stoppedShop()})
	h.keysSeq("enter", ",", "down", "down", "space", "enter", "U", "w", "p", "enter")
	h.waitContain("exit 0")
	h.mustContain("$ docker compose --dry-run up -d --pull always --wait")
	assert.Equal(t, len(h.fake.Calls()), 0)

	ro := newHarness(t, harnessOpts{w: 120, h: 40, dark: true, fake: stoppedShop(), readOnly: true})
	ro.keysSeq("enter", "U")
	ro.mustContain("read-only")
	assert.Assert(t, ro.m.ov.kind == ovNone)
}

func TestUpDialogFKeepsThePullChoiceWithAGenericOption(t *testing.T) {
	h := newHarness(t, harnessOpts{w: 120, h: 40, dark: true, fake: stoppedShop()})
	h.keysSeq("enter", "U", "p", "w", "f")
	h.mustContain("$ docker compose up -d --pull always --wait")
}
