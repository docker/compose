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
	"fmt"
	"maps"
	"math/rand/v2"
	"slices"
	"testing"

	"github.com/compose-spec/compose-go/v2/types"
	"gotest.tools/v3/assert"

	"github.com/docker/compose/v5/internal/depgraph"
)

// legacyVisitVertices is the previous implementation of visitVertices, kept as
// the reference the heap based one must reproduce: repeatedly scan the sorted
// keys for the first vertex whose predecessors have all been visited.
func (r *reconciler) legacyVisitVertices(g *depgraph.Graph, precedes func(*depgraph.Vertex) map[string]*depgraph.Vertex, visit func(types.ServiceConfig) error) error {
	visited := map[string]bool{}
	keys := slices.Sorted(maps.Keys(g.Vertices))
	for {
		var next *depgraph.Vertex
		for _, k := range keys {
			v := g.Vertices[k]
			if visited[v.Key] {
				continue
			}
			allPredecessorsVisited := true
			for _, predecessor := range precedes(v) {
				if !visited[predecessor.Key] {
					allPredecessorsVisited = false
					break
				}
			}
			if allPredecessorsVisited {
				next = v
				break
			}
		}
		if next == nil {
			break
		}
		visited[next.Key] = true

		service, err := r.project.GetService(next.Service)
		if err != nil {
			return err
		}
		if err := visit(service); err != nil {
			return err
		}
	}
	return nil
}

// visitGraph builds a project and a dependency graph from the dependencies
// (service -> services it depends on), without any cycle detection.
func visitGraph(t *testing.T, dependencies map[string][]string) (*reconciler, *depgraph.Graph) {
	t.Helper()
	project := &types.Project{Services: types.Services{}}
	g := &depgraph.Graph{Vertices: map[string]*depgraph.Vertex{}}
	for name := range dependencies {
		project.Services[name] = types.ServiceConfig{Name: name}
		g.AddVertex(name, name, depgraph.ServiceStopped)
	}
	for name, deps := range dependencies {
		for _, dep := range deps {
			assert.NilError(t, g.AddEdge(name, dep))
		}
	}
	return &reconciler{project: project}, g
}

type visitFunc func(*depgraph.Graph, func(types.ServiceConfig) error) error

// visitOrder runs visit and returns the names of the visited services.
func visitOrder(visit visitFunc, g *depgraph.Graph, failOn string) ([]string, error) {
	var order []string
	err := visit(g, func(s types.ServiceConfig) error {
		order = append(order, s.Name)
		if s.Name == failOn {
			return errors.New("visit failed")
		}
		return nil
	})
	return order, err
}

// visitFuncs returns the heap based and the legacy implementations, in each direction.
func visitFuncs(r *reconciler) map[string][2]visitFunc {
	return map[string][2]visitFunc{
		"dependency order": {
			r.visitInDependencyOrder,
			func(g *depgraph.Graph, visit func(types.ServiceConfig) error) error {
				return r.legacyVisitVertices(g, vertexChildren, visit)
			},
		},
		"reverse dependency order": {
			r.visitInReverseDependencyOrder,
			func(g *depgraph.Graph, visit func(types.ServiceConfig) error) error {
				return r.legacyVisitVertices(g, vertexParents, visit)
			},
		},
	}
}

// randomDAG returns the dependencies of n services named in an order unrelated to
// the dependencies, with edges between random pairs of services (none for p=0,
// which leaves everything disconnected, so every pick is a tie).
func randomDAG(rng *rand.Rand, n int, p float64) map[string][]string {
	names := make([]string, n)
	for i := range names {
		names[i] = fmt.Sprintf("svc-%02d", i)
	}
	rng.Shuffle(n, func(i, j int) { names[i], names[j] = names[j], names[i] })

	// names[i] may only depend on names[j] with j > i: acyclic by construction
	dependencies := make(map[string][]string, n)
	for i, name := range names {
		dependencies[name] = nil
		for _, dep := range names[i+1:] {
			if rng.Float64() < p {
				dependencies[name] = append(dependencies[name], dep)
			}
		}
	}
	return dependencies
}

func TestVisitVerticesMatchesLegacyOrder(t *testing.T) {
	for seed := range uint64(300) {
		rng := rand.New(rand.NewPCG(seed, seed))
		n := 1 + rng.IntN(40)
		p := []float64{0, 0.05, 0.3}[seed%3]
		r, g := visitGraph(t, randomDAG(rng, n, p))

		for name, impls := range visitFuncs(r) {
			got, err := visitOrder(impls[0], g, "")
			assert.NilError(t, err)
			want, err := visitOrder(impls[1], g, "")
			assert.NilError(t, err)
			assert.Equal(t, len(got), n, "seed %d, %s: every service must be visited", seed, name)
			assert.DeepEqual(t, got, want)
		}
	}
}

func TestVisitVerticesIsInDependencyOrder(t *testing.T) {
	r, g := visitGraph(t, map[string][]string{
		"a": {"b", "c"},
		"b": {"d"},
		"c": {"d"},
		"d": nil,
		"e": nil,
	})
	got, err := visitOrder(r.visitInDependencyOrder, g, "")
	assert.NilError(t, err)
	assert.DeepEqual(t, got, []string{"d", "b", "c", "a", "e"})

	got, err = visitOrder(r.visitInReverseDependencyOrder, g, "")
	assert.NilError(t, err)
	assert.DeepEqual(t, got, []string{"a", "b", "c", "d", "e"})
}

func TestVisitVerticesStopsSilentlyOnCycle(t *testing.T) {
	r, g := visitGraph(t, map[string][]string{
		"a": {"b"}, "b": {"a"}, // cycle
		"c": {"a"},      // depends on the cycle
		"d": nil,        // independent
		"e": {"e", "d"}, // self loop
		"f": {"d"},      // depends on an independent service
		"g": nil,
	})
	// "missing" is not a vertex: dependencies on it can never be satisfied
	g.Vertices["g"].Children["missing"] = &depgraph.Vertex{Key: "missing", Service: "missing"}

	for name, impls := range visitFuncs(r) {
		got, err := visitOrder(impls[0], g, "")
		assert.NilError(t, err, name)
		want, err := visitOrder(impls[1], g, "")
		assert.NilError(t, err, name)
		assert.DeepEqual(t, got, want)
	}
	got, err := visitOrder(r.visitInDependencyOrder, g, "")
	assert.NilError(t, err)
	assert.DeepEqual(t, got, []string{"d", "f"})
}

func TestVisitVerticesStopsOnVisitError(t *testing.T) {
	rng := rand.New(rand.NewPCG(7, 7))
	r, g := visitGraph(t, randomDAG(rng, 20, 0.2))

	for name, impls := range visitFuncs(r) {
		all, err := visitOrder(impls[1], g, "")
		assert.NilError(t, err)
		failOn := all[len(all)/2]

		got, err := visitOrder(impls[0], g, failOn)
		assert.Error(t, err, "visit failed", name)
		want, err := visitOrder(impls[1], g, failOn)
		assert.Error(t, err, "visit failed", name)
		assert.DeepEqual(t, got, want)
		assert.Equal(t, got[len(got)-1], failOn)
	}
}
