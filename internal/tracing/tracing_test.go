/*
   Copyright 2023 Docker Compose CLI authors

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

package tracing_test

import (
	"testing"

	"github.com/docker/cli/cli/command"
	"github.com/docker/cli/cli/context/store"
	"go.opentelemetry.io/otel/trace"
	"gotest.tools/v3/assert"

	"github.com/docker/compose/v5/internal/tracing"
)

var testStoreCfg = store.NewConfig(
	func() any {
		return &map[string]any{}
	},
)

func TestExtractOtelFromContext(t *testing.T) {
	if testing.Short() {
		t.Skip("Requires filesystem access")
	}

	dir := t.TempDir()

	st := store.New(dir, testStoreCfg)
	err := st.CreateOrUpdate(store.Metadata{
		Name: "test",
		Metadata: command.DockerContext{
			Description: t.Name(),
			AdditionalFields: map[string]any{
				"otel": map[string]any{
					"OTEL_EXPORTER_OTLP_ENDPOINT": "localhost:1234",
				},
			},
		},
		Endpoints: make(map[string]any),
	})
	assert.NilError(t, err)

	cfg, err := tracing.ConfigFromDockerContext(st, "test")
	assert.NilError(t, err)
	assert.Equal(t, "localhost:1234", cfg.Endpoint)
}

func TestContextFromEnv(t *testing.T) {
	t.Setenv("TRACEPARENT", "00-0af7651916cd43dd8448eb211c80319c-b7ad6b7169203331-01")
	t.Setenv("TRACESTATE", "vendor=value")

	sc := trace.SpanContextFromContext(tracing.ContextFromEnv(t.Context()))

	assert.Assert(t, sc.IsValid())
	assert.Assert(t, sc.IsRemote())
	assert.Equal(t, sc.TraceID().String(), "0af7651916cd43dd8448eb211c80319c")
	assert.Equal(t, sc.SpanID().String(), "b7ad6b7169203331")
	assert.Assert(t, sc.IsSampled())
	assert.Equal(t, sc.TraceState().String(), "vendor=value")
}

func TestContextFromEnvWithoutTraceparent(t *testing.T) {
	t.Setenv("TRACEPARENT", "")
	t.Setenv("TRACESTATE", "vendor=value")

	sc := trace.SpanContextFromContext(tracing.ContextFromEnv(t.Context()))

	assert.Assert(t, !sc.IsValid())
}

func TestContextFromEnvIgnoresInvalidTraceparent(t *testing.T) {
	t.Setenv("TRACEPARENT", "not-a-traceparent")

	sc := trace.SpanContextFromContext(tracing.ContextFromEnv(t.Context()))

	assert.Assert(t, !sc.IsValid())
}
