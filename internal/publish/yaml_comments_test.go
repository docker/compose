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
	"testing"

	"golang.org/x/text/encoding/unicode"
	"gotest.tools/v3/assert"
)

func Test_yamlComments(t *testing.T) {
	tests := []struct {
		name string
		yaml string
		want []string
	}{
		{
			name: "no document",
			yaml: "# one\n# two\n\n# three\n",
			want: []string{"# one\n# two", "# three"},
		},
		{
			name: "around documents",
			yaml: "%TAG !e! tag:e, # one\n--- # two\na: b\n# three\n... # four\n\n# five\n---\n# six\n",
			want: []string{"# one", "# two", "# three", "# four", "# five", "# six"},
		},
		{
			name: "flow collections",
			yaml: "a: [ # one\n  b, # two\n  'c', # three\n  {d: e} # four\n  # five\n] # six\n",
			want: []string{"# one", "# two", "# three", "# four", "# five", "# six"},
		},
		{
			name: "lines of a block share a column",
			yaml: "a: # one\n   # two\n   # three\n  # four\n  b: c\n",
			want: []string{"# one", "# two\n# three", "# four"},
		},
		{
			name: "plain scalars",
			yaml: "a: b#no\nc: d,#no\ne: https://f/#no # one\ng: h\n  i#no # two\nj:\nk: # three\n",
			want: []string{"# one", "# two", "# three"},
		},
		{
			name: "quoted scalars",
			yaml: `a: 'it''s # no' # one
b: "\" # no
  # no \\" # two
"c # no": '' # three
`,
			want: []string{"# one", "# two", "# three"},
		},
		{
			name: "block scalars",
			yaml: "a: |2- # one\n    # no\n  b\n\n  # no\n\n # two\nc: >\n  # no\n  d # no\n# three\ne: |\n# four\n",
			want: []string{"# one", "# two", "# three", "# four"},
		},
		{
			name: "node properties",
			yaml: "a: &b#no !!str # one\n  \"c # no\"\nd: !e |\n  # no\nf: *b#no # two\n",
			want: []string{"# one", "# two"},
		},
		{
			name: "wide characters and CRLF line breaks",
			yaml: "é: '日本 # no' # one\r\n# two\r\n# three\r\nü: |\r\n  # no\r\n",
			want: []string{"# one", "# two\n# three"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := yamlComments([]byte(tt.yaml))
			assert.NilError(t, err)
			assert.DeepEqual(t, got, tt.want)
		})
	}
}

func Test_yamlComments_encoding(t *testing.T) {
	const content = "a: 'b # no' # one\n"
	for name, encoding := range map[string]interface {
		String(string) (string, error)
	}{
		"UTF-8 with a byte order mark": unicode.UTF8BOM.NewEncoder(),
		"UTF-16LE":                     unicode.UTF16(unicode.LittleEndian, unicode.UseBOM).NewEncoder(),
		"UTF-16BE":                     unicode.UTF16(unicode.BigEndian, unicode.UseBOM).NewEncoder(),
	} {
		t.Run(name, func(t *testing.T) {
			encoded, err := encoding.String(content)
			assert.NilError(t, err)
			got, err := yamlComments([]byte(encoded))
			assert.NilError(t, err)
			assert.DeepEqual(t, got, []string{"# one"})
		})
	}
}
