//go:build e2e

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

package e2e

import (
	"syscall"
	"testing"
	"time"
)

// Regression tests for a captain-reported bug: a command waiting at a
// confirmation prompt ignored SIGTERM until its standard input closed, so
// `timeout 5 docker compose rm` returned after 30s in the report, while the
// engine CLI's own prompts stopped at once.

func TestRmPromptTerminated(t *testing.T) {
	NewScenario(t, "rm must stop waiting for its confirmation when terminated, and remove nothing").
		Step("up leaves a stopped container for rm to propose",
			ComposeCmd("up", "-d"),
			Eventually(ServiceState("app", "exited"), 10*time.Second)).
		Step("rm terminated at its prompt exits as a canceled command",
			ComposeCmd("rm").SignaledOnOutput(syscall.SIGTERM, "Going to remove").Within(10*time.Second).MayFail(),
			ExitCode(130),
			NotRecreated("app"),
			ServiceState("app", "exited"))
}

func TestUpVolumeRecreatePromptTerminated(t *testing.T) {
	s := NewScenario(t, "up must stop waiting for the confirmation to recreate a volume when terminated, and recreate nothing")

	s.Step("up creates the volume and the service",
		ComposeCmd("up", "-d"),
		Eventually(ServiceState("app", "running"), 10*time.Second)).
		FromFile("diverged.yaml").
		Step("up with a diverged volume, terminated at its prompt, exits as a canceled command",
			ComposeCmd("up", "-d").SignaledOnOutput(syscall.SIGTERM, "data will be lost").Within(10*time.Second).MayFail(),
			ExitCode(130),
			NotRecreated("app"),
			VolumeExists(s.Project()+"_data"))
}
