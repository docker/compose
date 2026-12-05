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
	"context"
	"errors"
	"testing"

	"github.com/compose-spec/compose-go/v2/types"
	"github.com/docker/compose/v5/pkg/api"
	"gotest.tools/v3/assert"
)

func TestApplyReplicas(t *testing.T) {
	project := &types.Project{
		Services: types.Services{
			"web": types.ServiceConfig{Name: "web"},
			"db":  types.ServiceConfig{Name: "db"},
		},
	}

	err := applyReplicas(project, map[string]int{"web": 3})
	assert.NilError(t, err)
	web := project.Services["web"]
	db := project.Services["db"]
	assert.Equal(t, web.GetScale(), 3)
	assert.Equal(t, db.GetScale(), 1, "untargeted service keeps its default scale")

	err = applyReplicas(project, map[string]int{"unknown": 1})
	assert.ErrorContains(t, err, "no such service: unknown")
}

// TestScaleRejectsNegativeReplicasBeforeSideEffects asserts the SDK entry point
// refuses a negative replica count itself, before it mutates the project model
// or reaches the backend. The CLI parser is not in this path.
func TestScaleRejectsNegativeReplicasBeforeSideEffects(t *testing.T) {
	project := &types.Project{
		Services: types.Services{
			"web": types.ServiceConfig{Name: "web"},
		},
	}

	svc := &composeService{}
	err := svc.Scale(context.Background(), project, api.ScaleOptions{
		Replicas: map[string]int{"web": -1},
	})

	assert.Assert(t, err != nil, "a negative replica count must be refused")
	assert.Assert(t, errors.Is(err, api.ErrInvalidOption))

	var invalid *api.InvalidOptionError
	assert.Assert(t, errors.As(err, &invalid))
	assert.Equal(t, invalid.Option, "Replicas")

	// The project model must be untouched: SetScale must not have run.
	service, err := project.GetService("web")
	assert.NilError(t, err)
	assert.Assert(t, service.Scale == nil, "Scale must not be applied when the options are invalid")
}
