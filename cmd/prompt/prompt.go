/*
   Copyright 2020 Docker Compose CLI authors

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

package prompt

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"strings"
	"unicode"

	"github.com/docker/cli/cli/streams"

	"github.com/docker/compose/v5/pkg/api"
	"github.com/docker/compose/v5/pkg/utils"
)

//go:generate mockgen -destination=./prompt_mock.go -self_package "github.com/docker/compose/v5/pkg/prompt" -package=prompt . UI

// errInterrupt is a Ctrl+C typed at the prompt. It is a cancellation, like the
// SIGINT it replaces while the terminal is in raw mode.
var errInterrupt = fmt.Errorf("interrupt: %w", api.ErrCanceled)

// UI - prompt user input
type UI interface {
	Confirm(ctx context.Context, message string, defaultValue bool) (bool, error)
}

func NewPrompt(stdin *streams.In, stdout *streams.Out) UI {
	if stdin.IsTerminal() {
		return User{stdin: stdin, reader: bufio.NewReader(stdin), stdout: stdout}
	}
	return Pipe{stdin: stdin, stdout: stdout}
}

// User - in a terminal
type User struct {
	stdout io.Writer
	stdin  *streams.In
	reader *bufio.Reader
}

// Confirm asks for yes or no input. It returns ctx.Err() as soon as ctx is
// canceled, restoring the terminal on the way out.
func (u User) Confirm(ctx context.Context, message string, defaultValue bool) (bool, error) {
	if err := u.stdin.SetRawTerminal(); err != nil {
		return false, err
	}
	defer u.stdin.RestoreTerminal()

	prompt := " [y/N]: "
	if defaultValue {
		prompt = " [Y/n]: "
	}

	for {
		_, _ = fmt.Fprint(u.stdout, message+prompt)

		answer, err := readOrCancel(ctx, u.stdout, "\r\n", func() (string, error) {
			return readLine(u.reader, u.stdout)
		})
		if err != nil {
			return false, err
		}

		switch strings.ToLower(strings.TrimSpace(answer)) {
		case "":
			return defaultValue, nil
		case "y", "yes":
			return true, nil
		case "n", "no":
			return false, nil
		}
	}
}

func readLine(in io.RuneReader, out io.Writer) (string, error) {
	var line []rune

	for {
		ch, _, err := in.ReadRune()
		if err != nil {
			return "", err
		}

		switch ch {
		case 3: // Ctrl+C
			_, _ = fmt.Fprint(out, "\r\n")
			return "", errInterrupt

		case 4: // Ctrl+D
			return "", io.EOF

		case '\r', '\n':
			_, _ = fmt.Fprint(out, "\r\n")
			return string(line), nil

		case 127: // Backspace
			if len(line) > 0 {
				line = line[:len(line)-1]
				_, _ = fmt.Fprint(out, "\b \b")
			}

		default:
			if unicode.IsControl(ch) {
				continue
			}
			line = append(line, ch)
			_, _ = fmt.Fprintf(out, "%c", ch)
		}
	}
}

// Pipe - aggregates prompt methods
type Pipe struct {
	stdout io.Writer
	stdin  io.Reader
}

// Confirm asks for yes or no input. It returns ctx.Err() as soon as ctx is canceled.
func (u Pipe) Confirm(ctx context.Context, message string, defaultValue bool) (bool, error) {
	_, _ = fmt.Fprint(u.stdout, message)
	answer, err := readOrCancel(ctx, u.stdout, "\n", func() (string, error) {
		var answer string
		_, _ = fmt.Fscanln(u.stdin, &answer)
		return answer, nil
	})
	if err != nil {
		return false, err
	}
	return utils.StringToBool(answer), nil
}

// readOrCancel runs read, which blocks on stdin and cannot be interrupted, and
// stops waiting for it as soon as ctx is canceled, ending the prompt line with
// newline. The abandoned read keeps running until stdin delivers something or
// the process exits.
func readOrCancel(ctx context.Context, out io.Writer, newline string, read func() (string, error)) (string, error) {
	type result struct {
		answer string
		err    error
	}
	done := make(chan result, 1)
	go func() {
		answer, err := read()
		done <- result{answer, err}
	}()

	select {
	case <-ctx.Done():
		_, _ = fmt.Fprint(out, newline)
		return "", ctx.Err()
	case r := <-done:
		return r.answer, r.err
	}
}
