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
	"context"
	"testing"

	"github.com/docker/compose/v5/internal/tui/client"
)

type crashingLogs struct{ client.Client }

func (crashingLogs) Logs(context.Context, client.Ref, client.LogsOpts, func(client.LogLine)) error {
	panic("log decoder exploded")
}

// A panic in a stream's producer ends that stream and is shown; the cockpit stays up.
func TestAPanickingLogStreamIsReportedNotFatal(t *testing.T) {
	h := newHarness(t, harnessOpts{w: 120, h: 40, dark: true, wrap: func(c client.Client) client.Client { return crashingLogs{c} }})
	h.key("enter")
	h.waitContain("the log stream crashed")
	h.mustContain("log decoder exploded")
	h.mustContain("api") // the strip is still there
	h.key("r")
	h.mustContain("restart › which service?")
}
