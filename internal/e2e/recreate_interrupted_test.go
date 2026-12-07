//go:build e2e

/*
   Copyright 2022 Docker Compose CLI authors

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

package e2e

import (
	"syscall"
	"testing"
	"time"
)

// https://github.com/docker/compose/issues/13611: a recreate interrupted while
// it stops the old container leaves the replacement under its temporary
// <old id>_<name>, and nothing renamed it afterwards.
func TestRecreateInterruptedRestoresName(t *testing.T) {
	NewScenario(t, "up must restore the canonical name of a replacement left under a temporary one by an interrupted recreate").
		Step("up starts the service",
			ComposeCmd("up", "-d"),
			Eventually(ServiceState("app", "running"), 10*time.Second)).
		Step("a recreate interrupted while it stops the old container leaves the replacement under a temporary name",
			ComposeCmd("up", "-d").WithEnv("V=2").SignaledOnOutput(syscall.SIGINT, "Recreate").SignalAfter(3*time.Second).Within(30*time.Second).MayFail(),
			ServiceScale("app", 2)).
		Step("up removes the old container and renames the replacement",
			ComposeCmd("up", "-d").WithEnv("V=2"),
			ServiceScale("app", 1),
			CanonicalNames("app")).
		Step("the service runs under that name, and up leaves it alone",
			ComposeCmd("up", "-d").WithEnv("V=2"),
			Eventually(ServiceState("app", "running"), 10*time.Second),
			CanonicalNames("app"),
			NotRecreated("app"))
}
