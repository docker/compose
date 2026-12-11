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

package compose

// Docker Engine API version constants.
// These versions correspond to specific Docker Engine releases and their features.
const (
	// apiVersion144 represents Docker Engine API version 1.44 (Engine v25.0).
	//
	// New features in this version:
	//  - ContainerCreate API accepts multiple EndpointsConfig entries
	//
	// Before this version:
	//  - Only a single EndpointsConfig entry was accepted in ContainerCreate
	//  - Extra networks must be connected individually after container creation via NetworkConnect
	apiVersion144 = "1.44"

	// apiVersion148 represents Docker Engine API version 1.48 (Engine v28.0).
	// internal/images declares the same constant: keep the two in sync.
	//
	// New features in this version:
	//  - Volume mounts with type=image support
	//
	// Before this version:
	//  - Only bind, volume, and tmpfs mount types were supported
	apiVersion148 = "1.48"

	// apiVersion149 represents Docker Engine API version 1.49 (Engine v28.1).
	// internal/images declares the same constant: keep the two in sync.
	//
	// New features in this version:
	//  - Network interface_name configuration
	//  - Platform parameter in ImageList API
	//
	// Before this version:
	//  - interface_name was not configurable
	//  - ImageList didn't support platform filtering
	apiVersion149 = "1.49"

	// apiVersion151 represents Docker Engine API version 1.51 (Engine v28.3).
	//
	// New features in this version:
	//  - The port allocator no longer gives the same host port twice to a
	//    container publishing several random ports on different addresses
	//    (moby/moby#50054)
	//
	// Before this version:
	//  - Compose serializes the container starts of a plan, see lockStart
	apiVersion151 = "1.51"

	// apiVersion156 represents Docker Engine API version 1.56 (Engine v29.8).
	//
	// New features in this version:
	//  - HostConfig.Umask in ContainerCreate
	//
	// Before this version:
	//  - The daemon silently ignores HostConfig.Umask, so the container would
	//    run with the runtime's default umask instead of the requested one
	apiVersion156 = "1.56"

	// apiVersionJobs is the first Docker Engine API version of an engine
	// shipping the jobs extension (one-shot and scheduled jobs). The extension
	// is disabled by default (dockerd --extension-enable org.mobyproject.jobs.v0),
	// so this version only says it is compiled in: jobsAvailability probes it.
	//
	// Before this version, or with the extension disabled:
	//  - Scheduled jobs cannot be registered, they are refused
	//  - Manual jobs run as one-off service containers
	apiVersionJobs = "1.57"
)

// Docker Engine version strings for user-facing error messages.
// These should be used in error messages to provide clear version requirements.
const (
	// dockerEngineV28 is the major version string for Docker Engine 28.x
	dockerEngineV28 = "v28"

	// DockerEngineV28_1 is the specific version string for Docker Engine 28.1
	DockerEngineV28_1 = "v28.1"

	// dockerEngineV29_8 is the specific version string for Docker Engine 29.8
	dockerEngineV29_8 = "v29.8"
)
