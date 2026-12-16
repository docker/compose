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
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/charmbracelet/x/ansi"
)

// Strings that come from outside — compose files, the engine, paths, container
// output — can hold raw escape bytes. They must neither move the cursor, set
// the window title or clear the screen, nor forge the marks that make a cell
// clickable. Three defences: log lines and command output are cleaned when they
// come in (cleanLine); the marks carry a secret nonce no outside string can
// know (hit.go); and the finished frame is cut down to text and SGR colours
// (sanitizeFrame), whatever got through.

// cleanLine makes a line of output safe to draw: no escape sequence, no control
// character, a carriage return keeps what was written last (progress lines),
// tabs are spaces.
func cleanLine(s string) string {
	if !strings.ContainsAny(s, "\x1b\r\t\x7f") && !hasControl(s) {
		return s
	}
	s = ansi.Strip(s)
	if i := strings.LastIndex(s, "\r"); i >= 0 {
		if rest := s[i+1:]; rest != "" {
			s = rest
		} else {
			s = strings.TrimRight(s[:i], "\r")
		}
	}
	s = strings.ReplaceAll(s, "\t", "    ")
	return dropControls(s, false)
}

// safeSGR: colours and styles only; not conceal (8) nor blink (5, 6), which could hide part of the screen.
// Parameters are numbers whatever their padding ("08" is 8); an empty one is 0; an extended colour
// (38, 48, 58) is followed by 5;n or 2;r;g;b, and anything else after it is not a colour. The renderer
// parses the frame its own way, so: no sub-parameters, at most 32 parameters, numbers of at most 3 digits,
// and an extended colour must be complete.
func safeSGR(params string) bool {
	if strings.Trim(params, "0123456789;") != "" { // no ':' either: the renderer reads sub-parameters its own way
		return false
	}
	ps := strings.Split(params, ";") // empty parameters kept: "38;;8" is not "38;8"
	if len(ps) > 32 {                // the renderer keeps 32 parameters: a colour cut there is read as attributes
		return false
	}
	for _, p := range ps {
		if len(strings.TrimLeft(p, "0")) > 3 { // the renderer wraps big numbers: 4294967304 is 8
			return false
		}
	}
	num := func(i int) int {
		if i >= len(ps) {
			return 0
		}
		n, err := strconv.Atoi(ps[i])
		if err != nil {
			return 0
		}
		return n
	}
	for i := 0; i < len(ps); i++ {
		switch num(i) {
		case 38, 48, 58:
			switch num(i + 1) {
			case 5:
				if i+2 >= len(ps) {
					return false
				}
				i += 2
			case 2:
				if i+4 >= len(ps) {
					return false
				}
				i += 4
			default:
				return false
			}
		case 5, 6, 8:
			return false
		}
	}
	return true
}

func hasControl(s string) bool {
	if !utf8.ValidString(s) {
		return true
	}
	for i := 0; i < len(s); i++ {
		switch {
		case s[i] < 0x20 || s[i] == 0x7f || (s[i] == 0xc2 && i+1 < len(s) && s[i+1] <= 0x9f): // C0, DEL, C1
			return true
		case s[i] == 0xe2 && i+2 < len(s) && (s[i+1] == 0x80 && s[i+2] >= 0xaa && s[i+2] <= 0xae || s[i+1] == 0x81 && s[i+2] >= 0xa6 && s[i+2] <= 0xa9):
			return true // a bidi override
		}
	}
	return false
}

// dropControls removes C0 and C1 control characters (and bytes that are not
// UTF-8); keepNL keeps the line feeds of a whole frame.
func dropControls(s string, keepNL bool) string {
	var b strings.Builder
	for i := 0; i < len(s); {
		r, n := utf8.DecodeRuneInString(s[i:])
		switch {
		case r == utf8.RuneError && n == 1:
		case r == '\n' && keepNL:
			b.WriteByte('\n')
		case r < 0x20, r == 0x7f, r >= 0x80 && r <= 0x9f, r >= 0x202a && r <= 0x202e, r >= 0x2066 && r <= 0x2069: // C0, C1, bidi overrides
		default:
			b.WriteString(s[i : i+n])
		}
		i += n
	}
	return b.String()
}

// sanitizeFrame keeps text and SGR (colours and styles) and drops every other
// escape sequence — CSI that is not SGR, OSC, DCS, APC, PM, SOS, two-byte
// escapes — and every control character but the line feed.
func sanitizeFrame(s string) string {
	if !strings.ContainsAny(s, "\x1b\r\t\x07\x08\x7f") && !hasControl(s) {
		return s
	}
	var b strings.Builder
	b.Grow(len(s))
	start := 0
	flush := func(end int) {
		if end > start {
			b.WriteString(dropControls(s[start:end], true))
		}
	}
	for i := 0; i < len(s); {
		if s[i] != 0x1b {
			i++
			continue
		}
		flush(i)
		end, keep := escapeEnd(s, i)
		if keep {
			b.WriteString(s[i:end])
		}
		i, start = end, end
	}
	flush(len(s))
	return b.String()
}

// escapeEnd returns where the escape sequence that starts at i ends, and whether it is an SGR.
func escapeEnd(s string, i int) (end int, sgr bool) {
	if i+1 >= len(s) {
		return i + 1, false
	}
	switch s[i+1] {
	case '[': // CSI: parameters, intermediates, a final byte 0x40–0x7e
		j := i + 2
		for j < len(s) && s[j] >= 0x20 && s[j] <= 0x3f {
			j++
		}
		if j >= len(s) {
			return len(s), false
		}
		if s[j] < 0x40 || s[j] > 0x7e { // malformed: drop the introducer only
			return j, false
		}
		return j + 1, s[j] == 'm' && safeSGR(s[i+2:j])
	case ']', 'P', '_', '^', 'X': // a string, ended by BEL or ST; like a terminal, never across a line or past another ESC
		for j := i + 2; j < len(s); j++ {
			switch s[j] {
			case 0x07:
				return j + 1, false
			case '\n':
				return j, false
			case 0x1b:
				if j+1 < len(s) && s[j+1] == '\\' {
					return j + 2, false
				}
				return j, false
			}
		}
		return len(s), false
	}
	if s[i+1] >= 0x20 && s[i+1] <= 0x7e { // a two-byte escape
		return i + 2, false
	}
	return i + 1, false // an escape followed by anything else: the escape alone
}
