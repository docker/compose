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
	"testing"

	"github.com/compose-spec/compose-go/v2/types"
	"go.uber.org/mock/gomock"
	"gotest.tools/v3/assert"

	"github.com/docker/compose/v5/internal/tui/client"
	"github.com/docker/compose/v5/pkg/api"
	"github.com/docker/compose/v5/pkg/mocks"
)

// The profiles, env files and flags of the settings overlay reach the model
// the SDK loads, and a change of settings is never answered from the cache.
func TestModelHonoursTheSettingsAndReloadsWhenTheyChange(t *testing.T) {
	ctrl := gomock.NewController(t)
	mock := mocks.NewMockCompose(ctrl)
	var seen []api.ProjectLoadOptions
	mock.EXPECT().LoadProject(gomock.Any(), gomock.Any()).DoAndReturn(func(_ any, o api.ProjectLoadOptions) (*types.Project, error) {
		seen = append(seen, o)
		return &types.Project{Name: "shop"}, nil
	}).Times(3)
	c := &Client{read: mock, models: map[string]modelAt{}}
	ref := client.Ref{Name: "shop", WorkingDir: "/x", ConfigFiles: []string{"/x/compose.yaml"}}
	_, err := c.model(t.Context(), ref, false)
	assert.NilError(t, err)
	_, err = c.model(t.Context(), ref, false) // cached
	assert.NilError(t, err)
	assert.Equal(t, len(seen), 1)

	ref.Settings = client.Settings{Profiles: []string{"debug"}, EnvFiles: []string{"staging.env"}, Compatibility: true, AllResources: true}
	_, err = c.model(t.Context(), ref, false) // other profiles: not the cached model
	assert.NilError(t, err)
	assert.Equal(t, len(seen), 2)
	assert.DeepEqual(t, seen[1].Profiles, []string{"debug"})
	assert.DeepEqual(t, seen[1].EnvFiles, []string{"staging.env"})
	assert.Assert(t, seen[1].Compatibility && seen[1].All)
	_, err = c.model(t.Context(), ref, false)
	assert.NilError(t, err)
	assert.Equal(t, len(seen), 2) // cached under the new settings

	ref.Settings = client.Settings{DryRun: true} // dry-run does not change how the model loads
	_, err = c.model(t.Context(), ref, false)
	assert.NilError(t, err)
	assert.Equal(t, len(seen), 3)
}
