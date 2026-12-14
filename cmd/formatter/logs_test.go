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
	"bytes"
	"strconv"
	"strings"
	"sync"
	"testing"

	"gotest.tools/v3/assert"

	"github.com/docker/compose/v5/pkg/api"
)

// syncBuffer is a bytes.Buffer safe for concurrent writers, like a terminal.
type syncBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *syncBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *syncBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

// Containers register on their first log line, from one goroutine each: registrations
// and writes of other containers must be safe to run concurrently (run with -race).
func TestLogConsumerConcurrentRegistration(t *testing.T) {
	const containers, lines = 50, 20

	out := &syncBuffer{}
	consumer := NewLogConsumer(t.Context(), out, out, false, true, false)

	var wg sync.WaitGroup
	for i := range containers {
		name := "service" + strconv.Itoa(i) + "-1"
		wg.Add(1)
		go func() {
			defer wg.Done()
			for range lines {
				consumer.Log(name, "hello")
			}
		}()
	}
	wg.Wait()

	// once every container is registered, all the prefixes have the same width
	consumer.Log("service0-1", "last")
	consumer.Log("service49-1", "last")
	got := strings.Split(strings.TrimSuffix(out.String(), "\n"), "\n")
	assert.Equal(t, len(got), containers*lines+2)
	assert.Equal(t, got[len(got)-2], "service0-1   | last")
	assert.Equal(t, got[len(got)-1], "service49-1  | last")
}

func TestLogConsumerPrefix(t *testing.T) {
	type entry struct {
		container string
		message   string
	}
	// widths only grow: a line printed before a wider name registers keeps its narrower prefix
	entries := []entry{
		{"a", "1"},
		{"bbb", "2"},
		{"a", "3"},
		{"cc", "4"},
		{"bbb", "5\n6"},
		{api.WatchLogger, "7"},
		{"bbb exec", "8"},
		{"a", "9"},
		{"a", "10"},
		{"", "11"},
		{"dddddd", "12"},
		{"a", "13"},
		{api.WatchLogger, "14"},
		{"dddddd run", "15"},
		{"new-service-1 run", "16"},
		{"a", "17"},
	}

	tests := []struct {
		name   string
		prefix bool
		want   string
	}{
		{
			name:   "prefix",
			prefix: true,
			want: "a  | 1\n" +
				"bbb  | 2\n" +
				"a    | 3\n" +
				"cc   | 4\n" +
				"bbb  | 5\n" +
				"bbb  | 6\n" +
				"        ⦿ 7\n" +
				"bbb exec  | 8\n" +
				"a         | 9\n" +
				"a         | 10\n" +
				"          | 11\n" +
				"dddddd    | 12\n" +
				"a         | 13\n" +
				"          ⦿ 14\n" +
				"dddddd run  | 15\n" +
				"new-service-1 run  | 16\n" +
				"a                  | 17\n",
		},
		{
			name:   "no prefix",
			prefix: false,
			want:   "1\n2\n3\n4\n5\n6\n7\n8\n9\n10\n11\n12\n13\n14\n15\n16\n17\n",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var out bytes.Buffer
			consumer := NewLogConsumer(t.Context(), &out, &out, false, tt.prefix, false)
			for _, e := range entries {
				consumer.Log(e.container, e.message)
			}
			assert.Equal(t, out.String(), tt.want)
		})
	}
}
