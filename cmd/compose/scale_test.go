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
	"errors"
	"testing"

	"github.com/docker/compose/v5/pkg/api"
	"gotest.tools/v3/assert"
)

func TestParseServicesReplicasArgs(t *testing.T) {
	tests := []struct {
		name    string
		args    []string
		want    map[string]int
		wantErr string
	}{
		{
			name: "single service",
			args: []string{"web=2"},
			want: map[string]int{"web": 2},
		},
		{
			name: "multiple services",
			args: []string{"web=2", "db=1"},
			want: map[string]int{"web": 2, "db": 1},
		},
		{
			name: "zero replicas is allowed",
			args: []string{"web=0"},
			want: map[string]int{"web": 0},
		},
		{
			name:    "negative replicas is rejected",
			args:    []string{"web=-1"},
			wantErr: "invalid option (scale): web=-1: replica count must be greater than or equal to 0",
		},
		{
			name:    "one negative among valid services is rejected",
			args:    []string{"web=2", "db=-3"},
			wantErr: "invalid option (scale): db=-3: replica count must be greater than or equal to 0",
		},
		{
			name:    "missing equals sign",
			args:    []string{"web"},
			wantErr: "invalid scale specifier: web",
		},
		{
			name:    "empty value",
			args:    []string{"web="},
			wantErr: "invalid scale specifier: web=",
		},
		{
			name:    "non numeric value",
			args:    []string{"web=abc"},
			wantErr: "invalid scale specifier: can't parse replica value as int: web=abc",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := parseServicesReplicasArgs(tt.args)
			if tt.wantErr != "" {
				assert.ErrorContains(t, err, tt.wantErr)
				assert.Assert(t, got == nil, "a rejected specifier must not return partial results")
				return
			}
			assert.NilError(t, err)
			assert.DeepEqual(t, got, tt.want)
		})
	}
}

// TestParseServicesReplicasArgsNegativeIsInvalidOption pins the error kind the
// rest of the package relies on, so the CLI failure is indistinguishable from
// the same rejection made through the SDK options.
func TestParseServicesReplicasArgsNegativeIsInvalidOption(t *testing.T) {
	_, err := parseServicesReplicasArgs([]string{"web=-1"})
	assert.Assert(t, errors.Is(err, api.ErrInvalidOption))

	var invalid *api.InvalidOptionError
	assert.Assert(t, errors.As(err, &invalid))
	assert.Equal(t, invalid.Option, "scale")
}

// TestScaleOptionsValidate covers the SDK path, which bypasses the CLI parser
// entirely. api.Compose.Scale must refuse a negative count before touching the
// project model.
func TestScaleOptionsValidate(t *testing.T) {
	tests := []struct {
		name     string
		replicas map[string]int
		wantErr  bool
	}{
		{name: "empty is valid", replicas: nil},
		{name: "positive is valid", replicas: map[string]int{"web": 2}},
		{name: "zero is valid", replicas: map[string]int{"web": 0}},
		{name: "negative is rejected", replicas: map[string]int{"web": -1}, wantErr: true},
		{name: "one negative among valid is rejected", replicas: map[string]int{"web": 2, "db": -1}, wantErr: true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := api.ScaleOptions{Replicas: tt.replicas}.Validate()
			if !tt.wantErr {
				assert.NilError(t, err)
				return
			}
			assert.Assert(t, errors.Is(err, api.ErrInvalidOption))
			var invalid *api.InvalidOptionError
			assert.Assert(t, errors.As(err, &invalid))
			assert.Equal(t, invalid.Option, "Replicas")
		})
	}
}
