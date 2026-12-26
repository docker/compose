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

package publish

import (
	"bytes"
	"errors"
	"io"
	"strings"
	"unicode"

	"go.yaml.in/yaml/v4"
	xunicode "golang.org/x/text/encoding/unicode"
	"golang.org/x/text/transform"
)

// yamlComments returns the comments of a YAML stream, `#` markers included.
// Comment lines that follow each other at the same column are one comment.
//
// Comments are read from the source, as the ones yaml.Node holds are
// incomplete: some are overwritten by a later comment of the same node, and
// the ones outside of a document are dropped. The nodes are only used to
// locate the scalars, whose content may have a `#` that is not a comment.
func yamlComments(content []byte) ([]string, error) {
	scalars, err := yamlScalars(content)
	if err != nil {
		return nil, err
	}
	// Same as the YAML parser: UTF-8, unless a byte order mark tells otherwise
	content, _, err = transform.Bytes(xunicode.BOMOverride(transform.Nop), content)
	if err != nil {
		return nil, err
	}

	var (
		comments []string
		last     yamlPosition // of the last comment, if alone on its line
		scalar   *yaml.Node   // located, but its content is not reached yet
		lastLine int          // last line with something else than a comment
	)
	c := yamlCursor{src: []rune(string(content)), yamlPosition: yamlPosition{line: 1, column: 1}}
	readComment := func() {
		start := c.yamlPosition
		text := c.readLine()
		if last.line > 0 && start.line == last.line+1 && start.column == last.column && lastLine != start.line {
			comments[len(comments)-1] += "\n" + text
		} else {
			comments = append(comments, text)
		}
		last = yamlPosition{}
		if lastLine != start.line {
			last = start
		}
	}

	for !c.done() {
		if node, ok := scalars[c.yamlPosition]; ok {
			scalar = node
		}
		r := c.src[c.offset]
		if r == '#' {
			readComment()
			continue
		}
		if unicode.IsSpace(r) {
			c.advance()
			continue
		}
		lastLine = c.line
		switch {
		case strings.ContainsRune("&*!", r):
			// Anchor, alias or tag, which a scalar may start with
			c.skipProperty()
		case scalar == nil:
			c.advance()
		case scalar.Style&(yaml.SingleQuotedStyle|yaml.DoubleQuotedStyle) != 0:
			c.skipQuoted()
			scalar = nil
		case scalar.Style&(yaml.LiteralStyle|yaml.FoldedStyle) != 0:
			// The header of a block scalar may end with a comment
			for !c.done() && !isYAMLBreak(c.src[c.offset]) && c.src[c.offset] != '#' {
				c.advance()
			}
			if !c.done() && c.src[c.offset] == '#' {
				readComment()
			}
			c.skipWords(scalar.Value)
			scalar = nil
		default:
			c.skipWords(scalar.Value)
			scalar = nil
		}
		lastLine = c.line
	}
	return comments, nil
}

// yamlScalars returns the scalar nodes of all the documents of a YAML stream
// by position. Empty plain scalars have no content in the source, and share
// their position with what follows, so they are left out.
func yamlScalars(content []byte) (map[yamlPosition]*yaml.Node, error) {
	scalars := map[yamlPosition]*yaml.Node{}
	var walk func(node *yaml.Node)
	walk = func(node *yaml.Node) {
		const notPlain = yaml.SingleQuotedStyle | yaml.DoubleQuotedStyle | yaml.LiteralStyle | yaml.FoldedStyle
		if node.Kind == yaml.ScalarNode && (node.Value != "" || node.Style&notPlain != 0) {
			scalars[yamlPosition{line: node.Line, column: node.Column}] = node
		}
		for _, child := range node.Content {
			walk(child)
		}
	}
	decoder := yaml.NewDecoder(bytes.NewReader(content))
	for {
		var root yaml.Node
		if err := decoder.Decode(&root); err != nil {
			if errors.Is(err, io.EOF) {
				return scalars, nil
			}
			return nil, err
		}
		walk(&root)
	}
}

// yamlPosition is a position as yaml.Node reports it: 1-based, in characters
type yamlPosition struct {
	line, column int
}

// yamlCursor walks a YAML source, keeping track of the position
type yamlCursor struct {
	yamlPosition
	src    []rune
	offset int
}

func (c *yamlCursor) done() bool {
	return c.offset >= len(c.src)
}

func (c *yamlCursor) advance() {
	r := c.src[c.offset]
	c.offset++
	if isYAMLBreak(r) && (r != '\r' || c.done() || c.src[c.offset] != '\n') {
		c.line++
		c.column = 1
		return
	}
	c.column++
}

// readLine returns the rest of the line, and stops before the line break
func (c *yamlCursor) readLine() string {
	start := c.offset
	for !c.done() && !isYAMLBreak(c.src[c.offset]) {
		c.advance()
	}
	return string(c.src[start:c.offset])
}

// skipProperty skips an anchor, an alias or a tag
func (c *yamlCursor) skipProperty() {
	for !c.done() && !unicode.IsSpace(c.src[c.offset]) && !strings.ContainsRune(",[]{}", c.src[c.offset]) {
		c.advance()
	}
}

// skipQuoted skips a single or double quoted scalar
func (c *yamlCursor) skipQuoted() {
	quote := c.src[c.offset]
	c.advance()
	for !c.done() {
		r := c.src[c.offset]
		c.advance()
		switch {
		case r == '\\' && quote == '"' && !c.done():
			c.advance()
		case r == quote && quote == '\'' && !c.done() && c.src[c.offset] == quote:
			c.advance()
		case r == quote:
			return
		}
	}
}

// skipWords skips the content of a plain or block scalar. These have no
// escaping, so the source has the words of the value and only the spaces
// between them may differ.
func (c *yamlCursor) skipWords(value string) {
	for word := range strings.FieldsSeq(value) {
		for !c.done() && unicode.IsSpace(c.src[c.offset]) {
			c.advance()
		}
		if !strings.HasPrefix(string(c.src[c.offset:min(len(c.src), c.offset+len(word))]), word) {
			return
		}
		for range word {
			c.advance()
		}
	}
}

// isYAMLBreak tells if r is a line break for the YAML parser
func isYAMLBreak(r rune) bool {
	return strings.ContainsRune("\n\r\u0085\u2028\u2029", r)
}
