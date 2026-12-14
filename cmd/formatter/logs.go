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

package formatter

import (
	"context"
	"fmt"
	"io"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/buger/goterm"
	"github.com/moby/moby/client/pkg/jsonmessage"

	"github.com/docker/compose/v5/pkg/api"
)

// LogConsumer consume logs from services and format them
type logConsumer struct {
	ctx        context.Context
	presenters sync.Map // map[string]*presenter
	// registration serialises register: it guards width and the (re)computation of every presenter's prefix.
	registration sync.Mutex
	width        int
	stdout       io.Writer
	stderr       io.Writer
	color        bool
	prefix       bool
	timestamp    bool
}

// NewLogConsumer creates a new LogConsumer
func NewLogConsumer(ctx context.Context, stdout, stderr io.Writer, color, prefix, timestamp bool) api.LogConsumer {
	return &logConsumer{
		ctx:        ctx,
		presenters: sync.Map{},
		width:      0,
		stdout:     stdout,
		stderr:     stderr,
		color:      color,
		prefix:     prefix,
		timestamp:  timestamp,
	}
}

func (l *logConsumer) register(name string) *presenter {
	l.registration.Lock()
	defer l.registration.Unlock()
	return l.registerLocked(name)
}

// registerLocked must be called with l.registration held.
func (l *logConsumer) registerLocked(name string) *presenter {
	if p, ok := l.presenters.Load(name); ok { // already registered, e.g. by a concurrent writer
		return p.(*presenter)
	}
	var p *presenter
	root, _, found := strings.Cut(name, " ")
	if found {
		parent := l.registerLocked(root)
		p = &presenter{
			colors: parent.colors,
			name:   name,
		}
	} else {
		cf := monochrome
		if l.color {
			switch name {
			case "":
				cf = monochrome
			case api.WatchLogger:
				cf = makeColorFunc("92")
			default:
				cf = nextColor()
			}
		}
		p = &presenter{
			colors: cf,
			name:   name,
		}
	}
	// the width only grows: other presenters need a new prefix only then
	if width := len(name) + 1; width > l.width {
		l.width = width
		if l.prefix {
			l.presenters.Range(func(key, value any) bool {
				value.(*presenter).setPrefix(l.width)
				return true
			})
		}
	}
	if l.prefix {
		p.setPrefix(l.width)
	}
	l.presenters.Store(name, p)
	return p
}

func (l *logConsumer) getPresenter(container string) *presenter {
	p, ok := l.presenters.Load(container)
	if !ok { // should have been registered, but ¯\_(ツ)_/¯
		return l.register(container)
	}
	return p.(*presenter)
}

// Log formats a log message as received from name/container
func (l *logConsumer) Log(container, message string) {
	l.write(l.stdout, container, message)
}

// Err formats a log message as received from name/container
func (l *logConsumer) Err(container, message string) {
	l.write(l.stderr, container, message)
}

func (l *logConsumer) write(w io.Writer, container, message string) {
	if l.ctx.Err() != nil {
		return
	}
	p := l.getPresenter(container)
	prefix := p.getPrefix()
	timestamp := time.Now().Format(jsonmessage.RFC3339NanoFixed)
	for line := range strings.SplitSeq(message, "\n") {
		if l.timestamp {
			_, _ = fmt.Fprintf(w, "%s%s %s\n", prefix, timestamp, line)
		} else {
			_, _ = fmt.Fprintf(w, "%s%s\n", prefix, line)
		}
	}
}

func (l *logConsumer) Status(container, msg string) {
	p := l.getPresenter(container)
	s := p.colors(fmt.Sprintf("%s%s %s\n", goterm.RESET_LINE, container, msg))
	l.stdout.Write([]byte(s)) //nolint:errcheck
}

type presenter struct {
	colors colorFunc
	name   string
	prefix atomic.Pointer[string] // read by every write, replaced when the width grows
}

func (p *presenter) getPrefix() string {
	if prefix := p.prefix.Load(); prefix != nil {
		return *prefix
	}
	return ""
}

func (p *presenter) setPrefix(width int) {
	var prefix string
	if p.name == api.WatchLogger {
		prefix = p.colors(strings.Repeat(" ", width) + " ⦿ ")
	} else {
		prefix = p.colors(fmt.Sprintf("%-"+strconv.Itoa(width)+"s | ", p.name))
	}
	p.prefix.Store(&prefix)
}

type logDecorator struct {
	decorated api.LogConsumer
	Before    func()
	After     func()
}

func (l logDecorator) Log(containerName, message string) {
	l.Before()
	l.decorated.Log(containerName, message)
	l.After()
}

func (l logDecorator) Err(containerName, message string) {
	l.Before()
	l.decorated.Err(containerName, message)
	l.After()
}

func (l logDecorator) Status(container, msg string) {
	l.Before()
	l.decorated.Status(container, msg)
	l.After()
}
