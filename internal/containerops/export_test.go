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

package containerops

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"gotest.tools/v3/assert"
)

var errStreamBoom = errors.New("stream boom")

// failAfterReader yields some bytes once, then fails, simulating a
// transfer interrupted mid-copy.
type failAfterReader struct {
	done bool
}

func (r *failAfterReader) Read(p []byte) (int, error) {
	if r.done {
		return 0, errStreamBoom
	}
	r.done = true
	return copy(p, "partial-archive-bytes"), nil
}

func writeExistingFile(t *testing.T, path string, content string) {
	t.Helper()
	assert.NilError(t, os.WriteFile(path, []byte(content), 0o600))
}

func assertDirContents(t *testing.T, dir string, want ...string) {
	t.Helper()
	entries, err := os.ReadDir(dir)
	assert.NilError(t, err)
	names := make([]string, 0, len(entries))
	for _, e := range entries {
		names = append(names, e.Name())
	}
	assert.DeepEqual(t, names, want)
}

func TestWriteExportFileCopyErrorPreservesExistingOutput(t *testing.T) {
	dir := t.TempDir()
	out := filepath.Join(dir, "archive.tar")
	writeExistingFile(t, out, "previous export")

	err := writeExportFile(context.Background(), out, &failAfterReader{})
	assert.ErrorIs(t, err, errStreamBoom)

	content, err := os.ReadFile(out)
	assert.NilError(t, err)
	assert.Equal(t, string(content), "previous export")
	assertDirContents(t, dir, "archive.tar")
}

func TestWriteExportFileSuccessReplacesExistingOutput(t *testing.T) {
	dir := t.TempDir()
	out := filepath.Join(dir, "archive.tar")
	writeExistingFile(t, out, "previous export")

	err := writeExportFile(context.Background(), out, strings.NewReader("new archive bytes"))
	assert.NilError(t, err)

	content, err := os.ReadFile(out)
	assert.NilError(t, err)
	assert.Equal(t, string(content), "new archive bytes")
	assertDirContents(t, dir, "archive.tar")
}

func TestWriteExportFileEmptyStreamLeavesDestination(t *testing.T) {
	dir := t.TempDir()
	out := filepath.Join(dir, "archive.tar")
	writeExistingFile(t, out, "previous export")

	err := writeExportFile(context.Background(), out, strings.NewReader(""))
	assert.NilError(t, err)

	content, err := os.ReadFile(out)
	assert.NilError(t, err)
	assert.Equal(t, string(content), "previous export")
	assertDirContents(t, dir, "archive.tar")
}

func TestWriteExportFileCreatesNewOutput(t *testing.T) {
	dir := t.TempDir()
	out := filepath.Join(dir, "archive.tar")

	err := writeExportFile(context.Background(), out, strings.NewReader("archive bytes"))
	assert.NilError(t, err)

	content, err := os.ReadFile(out)
	assert.NilError(t, err)
	assert.Equal(t, string(content), "archive bytes")
	assertDirContents(t, dir, "archive.tar")
}
