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

package sdk

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/compose-spec/compose-go/v2/types"
	"gotest.tools/v3/assert"
)

func TestServicesFollowTheOrderOfTheFiles(t *testing.T) {
	dir := t.TempDir()
	base := filepath.Join(dir, "compose.yaml")
	over := filepath.Join(dir, "compose.override.yaml")
	assert.NilError(t, os.WriteFile(base, []byte("name: x\nservices:\n  web:\n    image: a\n  api:\n    image: b\n  db:\n    image: c\n"), 0o644))
	assert.NilError(t, os.WriteFile(over, []byte("services:\n  cache:\n    image: d\n  api:\n    environment: [A=1]\n"), 0o644))
	order := fileOrder([]string{base, over})
	assert.DeepEqual(t, order, []string{"web", "api", "db", "cache"})
	names := []string{"zeta", "api", "cache", "alpha", "web", "db"}
	sortServices(names, order)
	assert.DeepEqual(t, names, []string{"web", "api", "db", "cache", "alpha", "zeta"}) // the unknown ones last, alphabetically
	// unreadable or invalid files contribute nothing
	assert.Equal(t, len(fileOrder([]string{filepath.Join(dir, "nope.yaml")})), 0)
	assert.NilError(t, os.WriteFile(base, []byte("services: [unclosed"), 0o644))
	assert.Equal(t, len(fileOrder([]string{base})), 0)
}

func TestOwnedResourcesSkipsExternalOnes(t *testing.T) {
	p := &types.Project{
		Volumes:  types.Volumes{"data": {Name: "shop_data"}, "shared": {Name: "shared", External: true}, "bare": {}},
		Networks: types.Networks{"default": {Name: "shop_default"}, "edge": {Name: "edge", External: true}},
	}
	v, n := ownedResources(p)
	assert.DeepEqual(t, v, []string{"bare", "shop_data"})
	assert.DeepEqual(t, n, []string{"shop_default"})
}
