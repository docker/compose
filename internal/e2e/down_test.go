//go:build e2e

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

package e2e

import "testing"

func TestDownRemovesTheContainersAndTheNetworkAndKeepsTheRest(t *testing.T) {
	s := NewScenario(t, "a plain down must remove what the project runs, the containers, stopped ones included, and its network, and keep what it stores, the volumes and the images")
	image := s.Project() + "-image"
	s.Env("IMAGE="+image).
		Defer(DockerCmd("image", "rm", "-f", image).MayFail()).
		Step("pull an image for the services",
			DockerCmd("pull", "-q", "alpine:3.22")).
		Step("tag it with the name the services ask for",
			DockerCmd("tag", "alpine:3.22", image)).
		Step("up starts a service and runs another that exits at once",
			ComposeCmd("up", "-d"),
			ServiceState("web", "running"),
			ServiceState("done", "exited"),
			NetworkExists(s.Project()+"_default"),
			VolumeExists(s.Project()+"_data")).
		Step("down removes both containers and the network, and keeps the volume and the image",
			ComposeCmd("down"),
			ServiceNotCreated("web"),
			ServiceNotCreated("done"),
			NetworkAbsent(s.Project()+"_default"),
			VolumeExists(s.Project()+"_data"),
			ImageExists(image))
}

func TestDownRmiLocalRemovesTheImagesComposeBuilt(t *testing.T) {
	s := NewScenario(t, "down --rmi local must remove the images Compose built, whatever their tag, and keep the ones it pulled")
	built, tagged, pulled := s.Project()+"-built", s.Project()+"-custom", s.Project()+"-pulled"
	s.Env("TAGGED_IMAGE="+tagged, "PULLED_IMAGE="+pulled).
		Defer(DockerCmd("image", "rm", "-f", built, tagged, pulled).MayFail()).
		Step("pull the image of the service that is not built",
			DockerCmd("pull", "-q", "alpine:3.22")).
		Step("tag it with the name that service asks for",
			DockerCmd("tag", "alpine:3.22", pulled)).
		Step("up builds the two services that have a build and starts the three",
			ComposeCmd("up", "-d", "--build"),
			ServiceState("built", "running"),
			ServiceState("tagged", "running"),
			ServiceState("pulled", "running"),
			ImageExists(built), ImageExists(tagged), ImageExists(pulled)).
		Step("down --rmi local removes the two images it built and keeps the one it pulled",
			ComposeCmd("down", "--rmi", "local"),
			ServiceNotCreated("built"),
			ImageAbsent(built), ImageAbsent(tagged), ImageExists(pulled))
}

func TestDownRmiAllRemovesTheImagesOfEveryService(t *testing.T) {
	s := NewScenario(t, "down --rmi all must remove the images of every service, the ones Compose pulled included")
	built, tagged, pulled := s.Project()+"-built", s.Project()+"-custom", s.Project()+"-pulled"
	s.Env("TAGGED_IMAGE="+tagged, "PULLED_IMAGE="+pulled).
		Defer(DockerCmd("image", "rm", "-f", built, tagged, pulled).MayFail()).
		Step("pull the image of the service that is not built",
			DockerCmd("pull", "-q", "alpine:3.22")).
		Step("tag it with the name that service asks for",
			DockerCmd("tag", "alpine:3.22", pulled)).
		Step("up builds the two services that have a build and starts the three",
			ComposeCmd("up", "-d", "--build"),
			ImageExists(built), ImageExists(tagged), ImageExists(pulled)).
		Step("down --rmi all removes the three images",
			ComposeCmd("down", "--rmi", "all"),
			ServiceNotCreated("built"),
			ImageAbsent(built), ImageAbsent(tagged), ImageAbsent(pulled))
}

func TestDownWithoutComposeFile(t *testing.T) {
	s := NewScenario(t, "down must tear a project down from its project name alone, once the compose file is gone")
	s.Step("up starts the project",
		ComposeCmd("up", "-d"),
		ServiceState("web", "running"),
		ServiceState("db", "running"),
		NetworkExists(s.Project()+"_default"),
		VolumeExists(s.Project()+"_data")).
		Step("down by project name removes the containers and the network, and keeps the volume",
			ComposeCmd("down").WithoutComposeFile(),
			ServiceNotCreated("web"),
			ServiceNotCreated("db"),
			NetworkAbsent(s.Project()+"_default"),
			VolumeExists(s.Project()+"_data")).
		Step("up starts the project again",
			ComposeCmd("up", "-d"),
			ServiceState("web", "running")).
		Step("down -v by project name also removes the volume",
			ComposeCmd("down", "-v").WithoutComposeFile(),
			ServiceNotCreated("web"),
			ServiceNotCreated("db"),
			NetworkAbsent(s.Project()+"_default"),
			VolumeAbsent(s.Project()+"_data"))
}

func TestDownRemoveOrphans(t *testing.T) {
	NewScenario(t, "down must leave the containers of a service the model no longer has, and the one-off containers, alone unless it is asked to remove orphans").
		Step("up starts the two services",
			ComposeCmd("up", "-d"),
			ServiceState("app", "running"),
			ServiceState("gone", "running")).
		FromFile("compose-app-only.yaml").
		Step("run leaves a one-off container running",
			ComposeCmd("run", "-d", "app", "sleep", "infinity"),
			OneOffState("app", "running")).
		Step("down removes the service and leaves the orphan and the one-off container",
			ComposeCmd("down"),
			ServiceScale("app", 0),
			OneOffState("app", "running"),
			ServiceState("gone", "running")).
		Step("down --remove-orphans removes them too",
			ComposeCmd("down", "--remove-orphans"),
			ServiceNotCreated("app"),
			ServiceNotCreated("gone"))
}

func TestDownKeepsWhatIsStillInUse(t *testing.T) {
	s := NewScenario(t, "down must succeed and keep the network and the volume that a container outside the project still uses")
	external := s.Project() + "-external"
	network, volume := s.Project()+"_default", s.Project()+"_data"
	// registered after the scenario's own cleanup, so it runs before it: the project
	// can only be taken down once nothing outside it holds its network and its volume
	t.Cleanup(func() { s.CLI().RunDockerOrExitError(t, "rm", "-f", external) })
	s.Step("up starts the project",
		ComposeCmd("up", "-d"),
		ServiceState("app", "running")).
		Step("a container outside the project joins its network and its volume",
			DockerCmd("run", "-d", "--name", external, "--network", network, "-v", volume+":/data", "alpine", "sleep", "infinity")).
		Step("down -v removes the project's container and keeps what the other one uses",
			ComposeCmd("down", "-v"),
			ServiceNotCreated("app"),
			NetworkExists(network),
			VolumeExists(volume)).
		Step("the other container goes away",
			DockerCmd("rm", "-f", external)).
		Step("down -v then removes what is left",
			ComposeCmd("down", "-v"),
			NetworkAbsent(network),
			VolumeAbsent(volume))
}

func TestDownLeavesTheServicesOfInactiveProfilesRunning(t *testing.T) {
	NewScenario(t, "down must leave the containers of the services of a profile it is not given running").
		Step("up with the profile starts both services",
			ComposeCmd("--profile", "debug", "up", "-d"),
			ServiceState("app", "running"),
			ServiceState("debug", "running")).
		Step("down without the profile removes the service that has none and leaves the other running",
			ComposeCmd("down"),
			ServiceNotCreated("app"),
			ServiceState("debug", "running"),
			NotRestarted("debug"))
}

func TestDownByProjectNameRemovesTheServicesOfEveryProfile(t *testing.T) {
	NewScenario(t, "down by project name must remove the containers of the services of every profile").
		Step("up with the profile starts both services",
			ComposeCmd("--profile", "debug", "up", "-d"),
			ServiceState("app", "running"),
			ServiceState("debug", "running")).
		Step("down by project name, which knows no profile, removes both",
			ComposeCmd("down").WithoutComposeFile(),
			ServiceNotCreated("app"),
			ServiceNotCreated("debug"))
}

func TestDownStopsADependentBeforeItsDependencies(t *testing.T) {
	NewScenario(t, "down must stop a service before the services it depends on").
		Step("up starts the chain web, api, db",
			ComposeCmd("up", "-d"),
			ServiceState("web", "running"),
			ServiceState("api", "running"),
			ServiceState("db", "running")).
		Step("down stops web first, then api, then db",
			ComposeCmd("down"),
			ServiceNotCreated("web"),
			ServiceNotCreated("api"),
			ServiceNotCreated("db"),
			StoppedInOrder("web", "api", "db"))
}

func TestDownByProjectNameOfAProjectWithNothingToRemove(t *testing.T) {
	NewScenario(t, "down by project name must say that there is nothing to remove when the project holds nothing").
		Step("down finds nothing to remove and still succeeds",
			ComposeCmd("down").WithoutComposeFile(),
			ServiceNotCreated("app"),
			// the warning is the whole observable: there is no resource left to read
			StderrContains("No resource found to remove"))
}
