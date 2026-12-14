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

import (
	"encoding/json"
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"sync"
	"testing"

	composeloader "github.com/compose-spec/compose-go/v2/loader"
	composetypes "github.com/compose-spec/compose-go/v2/types"
	"github.com/google/go-cmp/cmp/cmpopts"
	"github.com/moby/moby/api/types/container"
	mountTypes "github.com/moby/moby/api/types/mount"
	"github.com/moby/moby/api/types/network"
	"github.com/moby/moby/client"
	logrustest "github.com/sirupsen/logrus/hooks/test"
	"go.uber.org/mock/gomock"
	"gotest.tools/v3/assert"
	"gotest.tools/v3/assert/cmp"

	"github.com/docker/compose/v5/pkg/api"
)

func TestBuildBindMount(t *testing.T) {
	project := composetypes.Project{}
	volume := composetypes.ServiceVolumeConfig{
		Type:   composetypes.VolumeTypeBind,
		Source: "",
		Target: "/data",
	}
	mount, err := buildMount(project, volume)
	assert.NilError(t, err)
	assert.Assert(t, filepath.IsAbs(mount.Source))
	_, err = os.Stat(mount.Source)
	assert.NilError(t, err)
	assert.Equal(t, mount.Type, mountTypes.TypeBind)
}

func TestBuildNamedPipeMount(t *testing.T) {
	project := composetypes.Project{}
	volume := composetypes.ServiceVolumeConfig{
		Type:   composetypes.VolumeTypeNamedPipe,
		Source: "\\\\.\\pipe\\docker_engine_windows",
		Target: "\\\\.\\pipe\\docker_engine",
	}
	mount, err := buildMount(project, volume)
	assert.NilError(t, err)
	assert.Equal(t, mount.Type, mountTypes.TypeNamedPipe)
}

func TestBuildVolumeMount(t *testing.T) {
	project := composetypes.Project{
		Name: "myProject",
		Volumes: composetypes.Volumes(map[string]composetypes.VolumeConfig{
			"myVolume": {
				Name: "myProject_myVolume",
			},
		}),
	}
	volume := composetypes.ServiceVolumeConfig{
		Type:   composetypes.VolumeTypeVolume,
		Source: "myVolume",
		Target: "/data",
	}
	mount, err := buildMount(project, volume)
	assert.NilError(t, err)
	assert.Equal(t, mount.Source, "myProject_myVolume")
	assert.Equal(t, mount.Type, mountTypes.TypeVolume)
}

func TestServiceImageName(t *testing.T) {
	assert.Equal(t, api.GetImageNameOrDefault(composetypes.ServiceConfig{ContainerSpec: composetypes.ContainerSpec{Image: "myImage"}}, "myProject"), "myImage")
	assert.Equal(t, api.GetImageNameOrDefault(composetypes.ServiceConfig{Name: "aService"}, "myProject"), "myProject-aService")
}

func TestPrepareNetworkLabels(t *testing.T) {
	project := composetypes.Project{
		Name:     "myProject",
		Networks: composetypes.Networks(map[string]composetypes.NetworkConfig{"skynet": {}}),
	}
	prepareNetworks(&project)
	assert.DeepEqual(t, project.Networks["skynet"].CustomLabels, composetypes.Labels(map[string]string{
		"com.docker.compose.network": "skynet",
		"com.docker.compose.project": "myProject",
		"com.docker.compose.version": api.ComposeVersion,
	}))
}

func TestBuildContainerMountOptions(t *testing.T) {
	project := composetypes.Project{
		Name: "myProject",
		Services: composetypes.Services{
			"myService": {
				Name: "myService", ContainerSpec: composetypes.ContainerSpec{Volumes: []composetypes.ServiceVolumeConfig{
					{
						Type:   composetypes.VolumeTypeVolume,
						Target: "/var/myvolume1",
					},
					{
						Type:   composetypes.VolumeTypeVolume,
						Target: "/var/myvolume2",
					},
					{
						Type:   composetypes.VolumeTypeVolume,
						Source: "myVolume3",
						Target: "/var/myvolume3",
						Volume: &composetypes.ServiceVolumeVolume{
							Subpath: "etc",
						},
					},
					{
						Type:   composetypes.VolumeTypeNamedPipe,
						Source: "\\\\.\\pipe\\docker_engine_windows",
						Target: "\\\\.\\pipe\\docker_engine",
					},
				}},
			},
		},
		Volumes: composetypes.Volumes(map[string]composetypes.VolumeConfig{
			"myVolume1": {
				Name: "myProject_myVolume1",
			},
			"myVolume2": {
				Name: "myProject_myVolume2",
			},
		}),
	}

	inherit := &container.Summary{
		Mounts: []container.MountPoint{
			{
				Type:        composetypes.VolumeTypeVolume,
				Destination: "/var/myvolume1",
			},
			{
				Type:        composetypes.VolumeTypeVolume,
				Destination: "/var/myvolume2",
			},
		},
	}

	mockCtrl := gomock.NewController(t)
	defer mockCtrl.Finish()

	mock, cli := prepareMocks(mockCtrl)
	s := composeService{
		dockerCli: cli,
	}
	// The image is inspected once per call, not once per inherited mount.
	mock.EXPECT().ImageInspect(gomock.Any(), "myProject-myService").Times(2).Return(client.ImageInspectResult{}, nil)

	mounts, err := s.buildContainerMountOptions(t.Context(), project, project.Services["myService"], inherit)
	assert.NilError(t, err)
	assert.Assert(t, len(mounts) == 4)
	assert.Equal(t, mounts[0].Target, "/var/myvolume1")
	assert.Equal(t, mounts[1].Target, "/var/myvolume2")
	assert.Equal(t, mounts[2].Target, "/var/myvolume3")
	assert.Equal(t, mounts[2].VolumeOptions.Subpath, "etc")
	assert.Equal(t, mounts[3].Target, "\\\\.\\pipe\\docker_engine")

	mounts, err = s.buildContainerMountOptions(t.Context(), project, project.Services["myService"], inherit)
	assert.NilError(t, err)
	assert.Assert(t, len(mounts) == 4)
	assert.Equal(t, mounts[0].Target, "/var/myvolume1")
	assert.Equal(t, mounts[1].Target, "/var/myvolume2")
	assert.Equal(t, mounts[2].Target, "/var/myvolume3")
	assert.Equal(t, mounts[2].VolumeOptions.Subpath, "etc")
	assert.Equal(t, mounts[3].Target, "\\\\.\\pipe\\docker_engine")
}

func TestBuildContainerMountOptionsImageVolumes(t *testing.T) {
	tests := []struct {
		name     string
		inherit  []container.MountPoint
		image    string
		inspects int
		expected []mountTypes.Mount
	}{
		{
			name: "tmpfs only does not inspect the image",
			inherit: []container.MountPoint{
				{Type: mountTypes.TypeTmpfs, Destination: "/run"},
			},
			inspects: 0,
			expected: []mountTypes.Mount{},
		},
		{
			name: "image volume is inherited",
			inherit: []container.MountPoint{
				{Type: mountTypes.TypeTmpfs, Destination: "/run"},
				{Type: mountTypes.TypeVolume, Name: "anonymous", Destination: "/data", RW: true},
				{Type: mountTypes.TypeBind, Source: "/host", Destination: "/host", RW: true},
			},
			image:    `{"Config": {"Volumes": {"/data": {}}}}`,
			inspects: 1,
			expected: []mountTypes.Mount{
				{Type: mountTypes.TypeVolume, Source: "anonymous", Target: "/data"},
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			project := composetypes.Project{
				Name: "myProject",
				Services: composetypes.Services{
					"myService": {Name: "myService"},
				},
			}

			var img client.ImageInspectResult
			if tt.image != "" {
				assert.NilError(t, json.Unmarshal([]byte(tt.image), &img.InspectResponse))
			}

			mockCtrl := gomock.NewController(t)
			mock, cli := prepareMocks(mockCtrl)
			s := composeService{dockerCli: cli}
			mock.EXPECT().ImageInspect(gomock.Any(), "myProject-myService").Times(tt.inspects).Return(img, nil)

			mounts, err := s.buildContainerMountOptions(t.Context(), project, project.Services["myService"], &container.Summary{Mounts: tt.inherit})
			assert.NilError(t, err)
			assert.DeepEqual(t, mounts, tt.expected)
		})
	}
}

func TestDefaultNetworkSettings(t *testing.T) {
	t.Run("returns the network with the highest priority as primary when service has multiple networks", func(t *testing.T) {
		service := composetypes.ServiceConfig{
			Name: "myService", ContainerSpec: composetypes.ContainerSpec{Networks: map[string]*composetypes.ServiceNetworkConfig{
				"myNetwork1": {
					Priority: 10,
				},
				"myNetwork2": {
					Priority: 1000,
				},
			}},
		}
		project := composetypes.Project{
			Name: "myProject",
			Services: composetypes.Services{
				"myService": service,
			},
			Networks: composetypes.Networks(map[string]composetypes.NetworkConfig{
				"myNetwork1": {
					Name: "myProject_myNetwork1",
				},
				"myNetwork2": {
					Name: "myProject_myNetwork2",
				},
			}),
		}

		networkMode, networkConfig, err := defaultNetworkSettings(&project, service, 1, nil, true, "1.44")
		assert.NilError(t, err)
		assert.Equal(t, string(networkMode), "myProject_myNetwork2")
		assert.Check(t, cmp.Len(networkConfig.EndpointsConfig, 2))
		assert.Check(t, cmp.Contains(networkConfig.EndpointsConfig, "myProject_myNetwork1"))
		assert.Check(t, cmp.Contains(networkConfig.EndpointsConfig, "myProject_myNetwork2"))
	})

	t.Run("returns default network when service has no networks", func(t *testing.T) {
		service := composetypes.ServiceConfig{
			Name: "myService",
		}
		project := composetypes.Project{
			Name: "myProject",
			Services: composetypes.Services{
				"myService": service,
			},
			Networks: composetypes.Networks(map[string]composetypes.NetworkConfig{
				"myNetwork1": {
					Name: "myProject_myNetwork1",
				},
				"myNetwork2": {
					Name: "myProject_myNetwork2",
				},
				"default": {
					Name: "myProject_default",
				},
			}),
		}

		networkMode, networkConfig, err := defaultNetworkSettings(&project, service, 1, nil, true, "1.44")
		assert.NilError(t, err)
		assert.Equal(t, string(networkMode), "myProject_default")
		assert.Check(t, cmp.Len(networkConfig.EndpointsConfig, 1))
		assert.Check(t, cmp.Contains(networkConfig.EndpointsConfig, "myProject_default"))
	})

	t.Run("returns none if project has no networks", func(t *testing.T) {
		service := composetypes.ServiceConfig{
			Name: "myService",
		}
		project := composetypes.Project{
			Name: "myProject",
			Services: composetypes.Services{
				"myService": service,
			},
		}

		networkMode, networkConfig, err := defaultNetworkSettings(&project, service, 1, nil, true, "1.44")
		assert.NilError(t, err)
		assert.Equal(t, string(networkMode), "none")
		assert.Check(t, cmp.Nil(networkConfig))
	})

	t.Run("returns only primary network in EndpointsConfig for API < 1.44", func(t *testing.T) {
		service := composetypes.ServiceConfig{
			Name: "myService", ContainerSpec: composetypes.ContainerSpec{Networks: map[string]*composetypes.ServiceNetworkConfig{
				"myNetwork1": {Priority: 10},
				"myNetwork2": {Priority: 1000},
			}},
		}
		project := composetypes.Project{
			Name:     "myProject",
			Services: composetypes.Services{"myService": service},
			Networks: composetypes.Networks(map[string]composetypes.NetworkConfig{
				"myNetwork1": {Name: "myProject_myNetwork1"},
				"myNetwork2": {Name: "myProject_myNetwork2"},
			}),
		}

		networkMode, networkConfig, err := defaultNetworkSettings(&project, service, 1, nil, true, "1.43")
		assert.NilError(t, err)
		assert.Equal(t, string(networkMode), "myProject_myNetwork2")
		assert.Check(t, cmp.Len(networkConfig.EndpointsConfig, 1))
		assert.Check(t, cmp.Contains(networkConfig.EndpointsConfig, "myProject_myNetwork2"))
	})

	t.Run("returns defined network mode if explicitly set", func(t *testing.T) {
		service := composetypes.ServiceConfig{
			Name: "myService", ContainerSpec: composetypes.ContainerSpec{NetworkMode: "host"},
		}
		project := composetypes.Project{
			Name:     "myProject",
			Services: composetypes.Services{"myService": service},
			Networks: composetypes.Networks(map[string]composetypes.NetworkConfig{
				"default": {
					Name: "myProject_default",
				},
			}),
		}

		networkMode, networkConfig, err := defaultNetworkSettings(&project, service, 1, nil, true, "1.44")
		assert.NilError(t, err)
		assert.Equal(t, string(networkMode), "host")
		assert.Check(t, cmp.Nil(networkConfig))
	})
}

func TestCreateEndpointSettings(t *testing.T) {
	eps, err := createEndpointSettings(&composetypes.Project{
		Name: "projName",
	}, composetypes.ServiceConfig{
		Name:          "serviceName",
		ContainerName: "containerName", ContainerSpec: composetypes.ContainerSpec{Networks: map[string]*composetypes.ServiceNetworkConfig{
			"netName": {
				Priority:     100,
				Aliases:      []string{"alias1", "alias2"},
				Ipv4Address:  "10.16.17.18",
				Ipv6Address:  "fdb4:7a7f:373a:3f0c::42",
				LinkLocalIPs: []string{"169.254.10.20"},
				MacAddress:   "02:00:00:00:00:01",
				DriverOpts: composetypes.Options{
					"driverOpt1": "optval1",
					"driverOpt2": "optval2",
				},
			},
		}},
	}, 0, "netName", []string{"link1", "link2"}, true)
	assert.NilError(t, err)
	macAddr, _ := net.ParseMAC("02:00:00:00:00:01")
	assert.Check(t, cmp.DeepEqual(eps, &network.EndpointSettings{
		IPAMConfig: &network.EndpointIPAMConfig{
			IPv4Address:  netip.MustParseAddr("10.16.17.18").Unmap(),
			IPv6Address:  netip.MustParseAddr("fdb4:7a7f:373a:3f0c::42"),
			LinkLocalIPs: []netip.Addr{netip.MustParseAddr("169.254.10.20").Unmap()},
		},
		Links:      []string{"link1", "link2"},
		Aliases:    []string{"containerName", "serviceName", "alias1", "alias2"},
		MacAddress: network.HardwareAddr(macAddr),
		DriverOpts: map[string]string{
			"driverOpt1": "optval1",
			"driverOpt2": "optval2",
		},

		// FIXME(robmry) - IPAddress and IPv6Gateway are "operational data" fields...
		//  - The IPv6 address here is the container's address, not the gateway.
		//  - Both fields will be cleared by the daemon, but they could be removed from
		//    the request.
		IPAddress:   netip.MustParseAddr("10.16.17.18").Unmap(),
		IPv6Gateway: netip.MustParseAddr("fdb4:7a7f:373a:3f0c::42"),
	}, cmpopts.EquateComparable(netip.Addr{})))
}

// TestCreateEndpointSettingsServiceMacAddress verifies that the service-level
// mac_address goes to the primary network only, and that a mac_address set on
// the network wins.
func TestCreateEndpointSettingsServiceMacAddress(t *testing.T) {
	tests := []struct {
		name       string
		primaryMac string
		networkKey string
		expected   string
	}{
		{name: "primary network gets the service-level mac_address", networkKey: "primary", expected: "02:00:00:00:00:01"},
		{name: "other networks do not", networkKey: "secondary", expected: ""},
		{name: "a mac_address set on the primary network wins", primaryMac: "02:00:00:00:00:02", networkKey: "primary", expected: "02:00:00:00:00:02"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			service := composetypes.ServiceConfig{
				Name: "serviceName",
				ContainerSpec: composetypes.ContainerSpec{
					MacAddress: "02:00:00:00:00:01",
					Networks: map[string]*composetypes.ServiceNetworkConfig{
						"primary":   {Priority: 100, MacAddress: tt.primaryMac},
						"secondary": nil,
					},
				},
			}
			eps, err := createEndpointSettings(&composetypes.Project{Name: "projName"}, service, 1, tt.networkKey, nil, true)
			assert.NilError(t, err)
			assert.Equal(t, eps.MacAddress.String(), tt.expected)
		})
	}
}

func TestCreateEndpointSettingsLeavesSharedDriverOptsAlone(t *testing.T) {
	const ifname = "com.docker.network.endpoint.ifname"
	shared := &composetypes.ServiceNetworkConfig{
		InterfaceName: "eth9",
		DriverOpts:    composetypes.Options{"foo": "bar"},
	}
	project := &composetypes.Project{Name: "projName"}
	service := composetypes.ServiceConfig{Name: "web"}
	service.Networks = map[string]*composetypes.ServiceNetworkConfig{"n": shared}

	var wg sync.WaitGroup
	for replica := 1; replica <= 3; replica++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			eps, err := createEndpointSettings(project, service, replica, "n", nil, true)
			assert.Check(t, err)
			assert.Check(t, cmp.Equal(eps.DriverOpts[ifname], "eth9"))
		}()
	}
	wg.Wait()

	assert.Check(t, cmp.Equal(shared.DriverOpts[ifname], ""))
}

// The network config is shared by all the replicas of a service, and by every
// copy of it: validating the service-level mac_address must not write into it.
func TestPrepareContainerMACAddressLeavesTheNetworkConfigAlone(t *testing.T) {
	mainNw := &composetypes.ServiceNetworkConfig{}
	service := composetypes.ServiceConfig{Name: "web"}
	service.MacAddress = "02:00:00:00:00:01"

	err := (&composeService{}).prepareContainerMACAddress(service, mainNw, "primary")
	assert.NilError(t, err)
	assert.Equal(t, mainNw.MacAddress, "")
}

func TestGetAliases(t *testing.T) {
	enabled, disabled := true, false
	tests := []struct {
		name              string
		cfg               *composetypes.ServiceNetworkConfig
		useNetworkAliases bool
		expected          []string
	}{
		{
			name:              "no network config",
			useNetworkAliases: true,
			expected:          []string{"containerName", "serviceName"},
		},
		{
			name:              "use_service_name_alias unset",
			cfg:               &composetypes.ServiceNetworkConfig{Aliases: []string{"alias1"}},
			useNetworkAliases: true,
			expected:          []string{"containerName", "serviceName", "alias1"},
		},
		{
			name:              "use_service_name_alias true",
			cfg:               &composetypes.ServiceNetworkConfig{Aliases: []string{"alias1"}, UseServiceNameAlias: &enabled},
			useNetworkAliases: true,
			expected:          []string{"containerName", "serviceName", "alias1"},
		},
		{
			name:              "use_service_name_alias false keeps the container name and the aliases",
			cfg:               &composetypes.ServiceNetworkConfig{Aliases: []string{"alias1"}, UseServiceNameAlias: &disabled},
			useNetworkAliases: true,
			expected:          []string{"containerName", "alias1"},
		},
		{
			name:              "network aliases disabled for the run",
			cfg:               &composetypes.ServiceNetworkConfig{Aliases: []string{"alias1"}},
			useNetworkAliases: false,
			expected:          []string{"containerName"},
		},
	}
	service := composetypes.ServiceConfig{Name: "serviceName", ContainerName: "containerName"}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			aliases := getAliases(&composetypes.Project{Name: "projName"}, service, 0, tt.cfg, tt.useNetworkAliases)
			assert.DeepEqual(t, aliases, tt.expected)
		})
	}
}

func Test_buildContainerVolumes(t *testing.T) {
	pwd, err := os.Getwd()
	assert.NilError(t, err)

	tests := []struct {
		name   string
		yaml   string
		binds  []string
		mounts []mountTypes.Mount
	}{
		{
			name: "bind mount local path",
			yaml: `
services:
  test:
    volumes:
      - ./data:/data
`,
			binds:  []string{filepath.Join(pwd, "data") + ":/data:rw"},
			mounts: nil,
		},
		{
			name: "bind mount, not create host path",
			yaml: `
services:
  test:
    volumes:
      - type: bind
        source: ./data
        target: /data
        bind:
          create_host_path: false
`,
			binds: nil,
			mounts: []mountTypes.Mount{
				{
					Type:        "bind",
					Source:      filepath.Join(pwd, "data"),
					Target:      "/data",
					BindOptions: &mountTypes.BindOptions{CreateMountpoint: false},
				},
			},
		},
		{
			name: "mount volume",
			yaml: `
services:
  test:
    volumes:
      - data:/data
volumes:
  data:
    name: my_volume
`,
			binds:  []string{"my_volume:/data:rw"},
			mounts: nil,
		},
		{
			name: "mount volume, readonly",
			yaml: `
services:
  test:
    volumes:
      - data:/data:ro
volumes:
  data:
    name: my_volume
`,
			binds:  []string{"my_volume:/data:ro"},
			mounts: nil,
		},
		{
			name: "mount volume subpath",
			yaml: `
services:
  test:
    volumes:
      - type: volume
        source: data
        target: /data
        volume:
          subpath: test/
volumes:
  data: 
    name: my_volume
`,
			binds: nil,
			mounts: []mountTypes.Mount{
				{
					Type:          "volume",
					Source:        "my_volume",
					Target:        "/data",
					VolumeOptions: &mountTypes.VolumeOptions{Subpath: "test/"},
				},
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			p, err := composeloader.LoadWithContext(t.Context(), composetypes.ConfigDetails{
				ConfigFiles: []composetypes.ConfigFile{
					{
						Filename: "test",
						Content:  []byte(tt.yaml),
					},
				},
			}, func(options *composeloader.Options) {
				options.SkipValidation = true
				options.SkipConsistencyCheck = true
			})
			assert.NilError(t, err)
			s := &composeService{}
			binds, mounts, err := s.buildContainerVolumes(t.Context(), *p, p.Services["test"], nil)
			assert.NilError(t, err)
			assert.DeepEqual(t, tt.binds, binds)
			assert.DeepEqual(t, tt.mounts, mounts)
		})
	}
}

func TestSetBlkio(t *testing.T) {
	resources := &container.Resources{}
	setBlkio(&composetypes.BlkioConfig{
		Weight:         300,
		WeightDevice:   []composetypes.WeightDevice{{Path: "/dev/sda", Weight: 400}},
		DeviceReadBps:  []composetypes.ThrottleDevice{{Path: "/dev/sda", Rate: 1}},
		DeviceReadIOps: []composetypes.ThrottleDevice{{Path: "/dev/sdb", Rate: 2}},
		DeviceWriteBps: []composetypes.ThrottleDevice{{Path: "/dev/sdc", Rate: 3}},
	}, resources)
	assert.Equal(t, resources.BlkioWeight, uint16(300))
	assert.Equal(t, len(resources.BlkioWeightDevice), 1)
	assert.Equal(t, resources.BlkioDeviceReadBps[0].Path, "/dev/sda")
	assert.Equal(t, resources.BlkioDeviceReadBps[0].Rate, uint64(1))
	assert.Equal(t, resources.BlkioDeviceReadIOps[0].Rate, uint64(2))
	assert.Equal(t, resources.BlkioDeviceWriteBps[0].Rate, uint64(3))
	assert.Assert(t, resources.BlkioDeviceWriteIOps == nil)
}

func TestBuildMountOptionsNamedVolumeSELinux(t *testing.T) {
	hook := logrustest.NewGlobal()

	buildMountOptions(composetypes.ServiceVolumeConfig{
		Type:   composetypes.VolumeTypeVolume,
		Source: "probevol",
		Target: "/data",
		Bind:   &composetypes.ServiceVolumeBind{SELinux: "z"},
		Volume: &composetypes.ServiceVolumeVolume{},
	})

	assert.Equal(t, len(hook.AllEntries()), 0, "a relabel flag on a named volume should not warn")

	// anything other than the relabel flag is still reported
	hook = logrustest.NewGlobal()

	buildMountOptions(composetypes.ServiceVolumeConfig{
		Type:   composetypes.VolumeTypeVolume,
		Source: "probevol",
		Target: "/data",
		Bind:   &composetypes.ServiceVolumeBind{SELinux: "z", Propagation: "rshared"},
		Volume: &composetypes.ServiceVolumeVolume{},
	})

	entries := hook.AllEntries()
	assert.Equal(t, len(entries), 1)
	assert.Equal(t, entries[0].Message, "mount of type `volume` should not define `bind` option")
}
