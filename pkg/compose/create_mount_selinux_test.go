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

package compose

import (
	"bytes"
	"testing"

	"github.com/compose-spec/compose-go/v2/types"
	"github.com/sirupsen/logrus"
	"gotest.tools/v3/assert"
)

func TestBuildMountOptionsNamedVolumeSELinux(t *testing.T) {
	origOut := logrus.StandardLogger().Out
	defer logrus.SetOutput(origOut)

	t.Run("named volume with only selinux does not warn", func(t *testing.T) {
		var buf bytes.Buffer
		logrus.SetOutput(&buf)

		buildMountOptions(types.ServiceVolumeConfig{
			Type:   types.VolumeTypeVolume,
			Source: "probevol",
			Target: "/data",
			Bind:   &types.ServiceVolumeBind{SELinux: "z"},
		})

		assert.Check(t, !bytes.Contains(buf.Bytes(), []byte("should not define `bind` option")), "unexpected warning: %s", buf.String())
	})

	t.Run("named volume with unsupported bind propagation still warns", func(t *testing.T) {
		var buf bytes.Buffer
		logrus.SetOutput(&buf)

		buildMountOptions(types.ServiceVolumeConfig{
			Type:   types.VolumeTypeVolume,
			Source: "probevol",
			Target: "/data",
			Bind:   &types.ServiceVolumeBind{SELinux: "z", Propagation: "rprivate"},
		})

		assert.Check(t, bytes.Contains(buf.Bytes(), []byte("mount of type `volume` should not define `bind` option")), "expected warning, got: %s", buf.String())
	})

	t.Run("tmpfs mount with bind selinux still warns", func(t *testing.T) {
		var buf bytes.Buffer
		logrus.SetOutput(&buf)

		buildMountOptions(types.ServiceVolumeConfig{
			Type:   types.VolumeTypeTmpfs,
			Target: "/tmp",
			Bind:   &types.ServiceVolumeBind{SELinux: "z"},
		})

		assert.Check(t, bytes.Contains(buf.Bytes(), []byte("mount of type `tmpfs` should not define `bind` option")), "expected warning, got: %s", buf.String())
	})
}
