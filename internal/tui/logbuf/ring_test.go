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

package logbuf

import (
	"fmt"
	"testing"
	"time"

	"gotest.tools/v3/assert"
)

var t0 = time.Date(2026, 12, 14, 14, 0, 0, 0, time.UTC)

func line(svc string, sec int, text string) Line {
	return Line{Service: svc, Time: t0.Add(time.Duration(sec) * time.Second), Text: text}
}

func texts(ls []Line) []string {
	out := make([]string, 0, len(ls))
	for _, l := range ls {
		out = append(out, l.Text)
	}
	return out
}

func TestMergesServicesByTimeEvenWhenFetchedOneAfterTheOther(t *testing.T) {
	b := New(10)
	// tails arrive container by container
	b.Add(line("db", 1, "db1"), line("db", 4, "db4"))
	b.Add(line("web", 2, "web2"), line("web", 3, "web3"))
	got, _ := b.Window(Filter{}, 10, 0)
	assert.DeepEqual(t, texts(got), []string{"db1", "web2", "web3", "db4"})
}

func TestEachServiceIsCappedIndependently(t *testing.T) {
	b := New(3)
	for i := 0; i < 100; i++ {
		b.Add(line("chatty", i, fmt.Sprintf("c%d", i)))
	}
	b.Add(line("quiet", 200, "q"))
	assert.Equal(t, b.Len(), 4) // 3 chatty + the quiet one survived
	got, _ := b.Window(Filter{}, 10, 0)
	assert.DeepEqual(t, texts(got), []string{"c97", "c98", "c99", "q"})
	assert.Equal(t, b.Total(), uint64(101))
}

func TestFilterAndScroll(t *testing.T) {
	b := New(100)
	for i := 0; i < 10; i++ {
		b.Add(line("a", i, fmt.Sprintf("a-ERROR-%d", i)), line("b", i, fmt.Sprintf("b-ok-%d", i)))
	}
	got, _ := b.Window(Filter{Services: map[string]bool{"a": true}, Query: "error"}, 3, 2)
	assert.DeepEqual(t, texts(got), []string{"a-ERROR-5", "a-ERROR-6", "a-ERROR-7"})
	assert.Equal(t, b.Count(Filter{Query: "ok"}), 10)
	assert.DeepEqual(t, texts(b.Recent("b", 2)), []string{"b-ok-8", "b-ok-9"})
}
