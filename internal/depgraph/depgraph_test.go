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

package depgraph

import (
	"context"
	"sort"
	"strconv"
	"sync"
	"testing"
	"time"

	"github.com/compose-spec/compose-go/v2/types"
	"gotest.tools/v3/assert"
	is "gotest.tools/v3/assert/cmp"

	"github.com/docker/compose/v5/pkg/utils"
)

func createTestProject() *types.Project {
	return &types.Project{
		Services: types.Services{
			"test1": {
				Name: "test1", WorkloadSpec: types.WorkloadSpec{DependsOn: map[string]types.ServiceDependency{
					"test2": {},
				}},
			},
			"test2": {
				Name: "test2", WorkloadSpec: types.WorkloadSpec{DependsOn: map[string]types.ServiceDependency{
					"test3": {},
				}},
			},
			"test3": {
				Name: "test3",
			},
		},
	}
}

func TestTraversalWithMultipleParents(t *testing.T) {
	dependent := types.ServiceConfig{
		Name: "dependent", WorkloadSpec: types.WorkloadSpec{DependsOn: make(types.DependsOnConfig)},
	}

	project := types.Project{
		Services: types.Services{"dependent": dependent},
	}

	for i := range 100 {
		name := "svc_" + strconv.Itoa(i+1)
		dependent.DependsOn[name] = types.ServiceDependency{}
		project.Services[name] = types.ServiceConfig{Name: name}
	}

	svc := make(chan string, 10)
	seen := make(map[string]int)
	done := make(chan struct{})
	go func() {
		for service := range svc {
			seen[service]++
		}
		done <- struct{}{}
	}()

	err := InDependencyOrder(t.Context(), &project, func(ctx context.Context, service string) error {
		svc <- service
		return nil
	})
	assert.NilError(t, err, "Error during iteration")
	close(svc)
	<-done

	assert.Check(t, is.Len(seen, 101))
	for svc, count := range seen {
		assert.Equal(t, 1, count, "Service: %s", svc)
	}
}

func TestInDependencyUpCommandOrder(t *testing.T) {
	var order []string
	err := InDependencyOrder(t.Context(), createTestProject(), func(ctx context.Context, service string) error {
		order = append(order, service)
		return nil
	})
	assert.NilError(t, err, "Error during iteration")
	assert.DeepEqual(t, []string{"test3", "test2", "test1"}, order)
}

func TestInDependencyReverseDownCommandOrder(t *testing.T) {
	var order []string
	err := InReverseDependencyOrder(t.Context(), createTestProject(), func(ctx context.Context, service string) error {
		order = append(order, service)
		return nil
	})
	assert.NilError(t, err, "Error during iteration")
	assert.DeepEqual(t, []string{"test1", "test2", "test3"}, order)
}

func TestWithDependents(t *testing.T) {
	project := createTestProject()
	project.Services["other"] = types.ServiceConfig{Name: "other"}
	graph, err := NewGraph(project, ServiceStarted)
	assert.NilError(t, err)

	assert.DeepEqual(t, graph.WithDependents([]string{"test3"}), []string{"test3", "test2", "test1"})
	assert.DeepEqual(t, graph.WithDependents([]string{"test2"}), []string{"test2", "test1"})
	assert.DeepEqual(t, graph.WithDependents([]string{"test1", "test2"}), []string{"test1", "test2"})
	assert.DeepEqual(t, graph.WithDependents([]string{"other", "test2"}), []string{"other", "test2", "test1"})
	assert.Equal(t, len(graph.WithDependents(nil)), 0)
}

func TestBuildGraph(t *testing.T) {
	testCases := []struct {
		desc             string
		services         types.Services
		expectedVertices map[string]*Vertex
	}{
		{
			desc: "builds graph with single service",
			services: types.Services{
				"test": {
					Name: "test", WorkloadSpec: types.WorkloadSpec{DependsOn: types.DependsOnConfig{}},
				},
			},
			expectedVertices: map[string]*Vertex{
				"test": {
					Key:      "test",
					Service:  "test",
					Status:   ServiceStopped,
					Children: map[string]*Vertex{},
					Parents:  map[string]*Vertex{},
				},
			},
		},
		{
			desc: "builds graph with two separate services",
			services: types.Services{
				"test": {
					Name: "test", WorkloadSpec: types.WorkloadSpec{DependsOn: types.DependsOnConfig{}},
				},
				"another": {
					Name: "another", WorkloadSpec: types.WorkloadSpec{DependsOn: types.DependsOnConfig{}},
				},
			},
			expectedVertices: map[string]*Vertex{
				"test": {
					Key:      "test",
					Service:  "test",
					Status:   ServiceStopped,
					Children: map[string]*Vertex{},
					Parents:  map[string]*Vertex{},
				},
				"another": {
					Key:      "another",
					Service:  "another",
					Status:   ServiceStopped,
					Children: map[string]*Vertex{},
					Parents:  map[string]*Vertex{},
				},
			},
		},
		{
			desc: "builds graph with a service and a dependency",
			services: types.Services{
				"test": {
					Name: "test", WorkloadSpec: types.WorkloadSpec{DependsOn: types.DependsOnConfig{
						"another": types.ServiceDependency{},
					}},
				},
				"another": {
					Name: "another", WorkloadSpec: types.WorkloadSpec{DependsOn: types.DependsOnConfig{}},
				},
			},
			expectedVertices: map[string]*Vertex{
				"test": {
					Key:     "test",
					Service: "test",
					Status:  ServiceStopped,
					Children: map[string]*Vertex{
						"another": {},
					},
					Parents: map[string]*Vertex{},
				},
				"another": {
					Key:      "another",
					Service:  "another",
					Status:   ServiceStopped,
					Children: map[string]*Vertex{},
					Parents: map[string]*Vertex{
						"test": {},
					},
				},
			},
		},
		{
			desc: "builds graph with multiple dependency levels",
			services: types.Services{
				"test": {
					Name: "test", WorkloadSpec: types.WorkloadSpec{DependsOn: types.DependsOnConfig{
						"another": types.ServiceDependency{},
					}},
				},
				"another": {
					Name: "another", WorkloadSpec: types.WorkloadSpec{DependsOn: types.DependsOnConfig{
						"another_dep": types.ServiceDependency{},
					}},
				},
				"another_dep": {
					Name: "another_dep", WorkloadSpec: types.WorkloadSpec{DependsOn: types.DependsOnConfig{}},
				},
			},
			expectedVertices: map[string]*Vertex{
				"test": {
					Key:     "test",
					Service: "test",
					Status:  ServiceStopped,
					Children: map[string]*Vertex{
						"another": {},
					},
					Parents: map[string]*Vertex{},
				},
				"another": {
					Key:     "another",
					Service: "another",
					Status:  ServiceStopped,
					Children: map[string]*Vertex{
						"another_dep": {},
					},
					Parents: map[string]*Vertex{
						"test": {},
					},
				},
				"another_dep": {
					Key:      "another_dep",
					Service:  "another_dep",
					Status:   ServiceStopped,
					Children: map[string]*Vertex{},
					Parents: map[string]*Vertex{
						"another": {},
					},
				},
			},
		},
	}
	for _, tC := range testCases {
		t.Run(tC.desc, func(t *testing.T) {
			project := types.Project{
				Services: tC.services,
			}

			graph, err := NewGraph(&project, ServiceStopped)
			assert.NilError(t, err, "failed to build graph for: "+tC.desc)

			for k, vertex := range graph.Vertices {
				expected, ok := tC.expectedVertices[k]
				assert.Equal(t, true, ok)
				assert.Equal(t, true, isVertexEqual(*expected, *vertex))
			}
		})
	}
}

func TestBuildGraphDependsOn(t *testing.T) {
	testCases := []struct {
		desc             string
		services         types.Services
		expectedVertices map[string]*Vertex
	}{
		{
			desc: "service depends on init container which is already removed",
			services: types.Services{
				"test": {
					Name: "test", WorkloadSpec: types.WorkloadSpec{DependsOn: types.DependsOnConfig{
						"test-removed-init-container": types.ServiceDependency{
							Condition:  "service_completed_successfully",
							Restart:    false,
							Extensions: types.Extensions(nil),
							Required:   false,
						},
					}},
				},
			},
			expectedVertices: map[string]*Vertex{
				"test": {
					Key:      "test",
					Service:  "test",
					Status:   ServiceStopped,
					Children: map[string]*Vertex{},
					Parents:  map[string]*Vertex{},
				},
			},
		},
	}
	for _, tC := range testCases {
		t.Run(tC.desc, func(t *testing.T) {
			project := types.Project{
				Services: tC.services,
			}

			graph, err := NewGraph(&project, ServiceStopped)
			assert.NilError(t, err, "failed to build graph for: "+tC.desc)

			for k, vertex := range graph.Vertices {
				expected, ok := tC.expectedVertices[k]
				assert.Equal(t, true, ok)
				assert.Equal(t, true, isVertexEqual(*expected, *vertex))
			}
		})
	}
}

// NewGraph must never rewrite the project it reads: pruning unresolved
// optional dependencies is an explicit, separate step. Building a graph any
// number of times leaves the model byte-identical, so what later readers
// (dependency waits, container labels) observe no longer depends on how many
// graphs were built before them.
func TestNewGraphDoesNotMutateProject(t *testing.T) {
	project := &types.Project{
		Services: types.Services{
			"app": {
				Name: "app",
				WorkloadSpec: types.WorkloadSpec{DependsOn: types.DependsOnConfig{
					"db":    {Condition: types.ServiceConditionStarted, Required: true},
					"debug": {Condition: types.ServiceConditionStarted, Required: false},
				}},
			},
			"db": {Name: "db"},
		},
		DisabledServices: types.Services{
			"debug": {Name: "debug", Profiles: []string{"debug"}},
		},
	}

	for range 2 {
		graph, err := NewGraph(project, ServiceStopped)
		assert.NilError(t, err)
		// the unresolved optional dependency contributes no edge...
		assert.Equal(t, len(graph.Vertices["app"].Children), 1)
		// ...but stays in the model
		assert.Equal(t, len(project.Services["app"].DependsOn), 2)
		_, ok := project.Services["app"].DependsOn["debug"]
		assert.Check(t, ok)
	}
}

func isVertexEqual(a, b Vertex) bool {
	childrenEquality := true
	for c := range a.Children {
		if _, ok := b.Children[c]; !ok {
			childrenEquality = false
		}
	}
	parentEquality := true
	for p := range a.Parents {
		if _, ok := b.Parents[p]; !ok {
			parentEquality = false
		}
	}
	return a.Key == b.Key &&
		a.Service == b.Service &&
		childrenEquality &&
		parentEquality
}

func TestWith_RootNodesAndUp(t *testing.T) {
	graph := &Graph{
		lock:     sync.RWMutex{},
		Vertices: map[string]*Vertex{},
	}

	/** graph topology:
	           A   B
		      / \ / \
		     G   C   E
		          \ /
		           D
		           |
		           F
	*/

	graph.AddVertex("A", "A", 0)
	graph.AddVertex("B", "B", 0)
	graph.AddVertex("C", "C", 0)
	graph.AddVertex("D", "D", 0)
	graph.AddVertex("E", "E", 0)
	graph.AddVertex("F", "F", 0)
	graph.AddVertex("G", "G", 0)

	_ = graph.AddEdge("C", "A")
	_ = graph.AddEdge("C", "B")
	_ = graph.AddEdge("E", "B")
	_ = graph.AddEdge("D", "C")
	_ = graph.AddEdge("D", "E")
	_ = graph.AddEdge("F", "D")
	_ = graph.AddEdge("G", "A")

	tests := []struct {
		name  string
		nodes []string
		want  []string
	}{
		{
			name:  "whole graph",
			nodes: []string{"A", "B"},
			want:  []string{"A", "B", "C", "D", "E", "F", "G"},
		},
		{
			name:  "only leaves",
			nodes: []string{"F", "G"},
			want:  []string{"F", "G"},
		},
		{
			name:  "simple dependent",
			nodes: []string{"D"},
			want:  []string{"D", "F"},
		},
		{
			name:  "diamond dependents",
			nodes: []string{"B"},
			want:  []string{"B", "C", "D", "E", "F"},
		},
		{
			name:  "partial graph",
			nodes: []string{"A"},
			want:  []string{"A", "C", "D", "F", "G"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			mx := sync.Mutex{}
			expected := utils.Set[string]{}
			expected.AddAll("C", "G", "D", "F")
			var visited []string

			gt := downDirectionTraversal(func(ctx context.Context, s string) error {
				mx.Lock()
				defer mx.Unlock()
				visited = append(visited, s)
				return nil
			})
			WithRootNodesAndDown(tt.nodes)(gt)
			err := gt.visit(t.Context(), graph)
			assert.NilError(t, err)
			sort.Strings(visited)
			assert.DeepEqual(t, tt.want, visited)
		})
	}
}

func serviceDependingOn(name string, dependencies ...string) types.ServiceConfig {
	deps := types.DependsOnConfig{}
	for _, dep := range dependencies {
		deps[dep] = types.ServiceDependency{Condition: types.ServiceConditionStarted, Required: true}
	}
	return types.ServiceConfig{Name: name, WorkloadSpec: types.WorkloadSpec{DependsOn: deps}}
}

func TestHasCyclesFindsCycles(t *testing.T) {
	tests := []struct {
		name     string
		services map[string][]string
		want     []string // the reported path depends on map iteration order, so any rotation is valid
	}{
		{
			name:     "self loop",
			services: map[string][]string{"a": {"a"}},
			want:     []string{"cycle found: a -> a"},
		},
		{
			name:     "direct",
			services: map[string][]string{"a": {"b"}, "b": {"a"}},
			want:     []string{"cycle found: a -> b -> a", "cycle found: b -> a -> b"},
		},
		{
			name:     "indirect",
			services: map[string][]string{"a": {"b"}, "b": {"c"}, "c": {"a"}},
			want:     []string{"cycle found: a -> b -> c -> a", "cycle found: b -> c -> a -> b", "cycle found: c -> a -> b -> c"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			// map iteration is random: repeat to exercise several start vertices
			for range 50 {
				project := &types.Project{Services: types.Services{}}
				for name, deps := range tt.services {
					project.Services[name] = serviceDependingOn(name, deps...)
				}
				_, err := NewGraph(project, ServiceStopped)
				assert.Assert(t, err != nil)
				assert.Assert(t, is.Contains(tt.want, err.Error()))
			}
		})
	}
}

func TestHasCyclesReportsPathFromRoot(t *testing.T) {
	// c -> a <-> b: the reported path is the whole DFS stack, not only the cycle
	g := &Graph{Vertices: map[string]*Vertex{}}
	for _, name := range []string{"a", "b", "c"} {
		g.Vertices[name] = &Vertex{Key: name, Children: map[string]*Vertex{}, Parents: map[string]*Vertex{}}
	}
	assert.NilError(t, g.AddEdge("c", "a"))
	assert.NilError(t, g.AddEdge("a", "b"))
	assert.NilError(t, g.AddEdge("b", "a"))

	hasCycle, err := g.HasCycles()
	assert.Assert(t, hasCycle)
	assert.Assert(t, is.Contains([]string{
		"cycle found: c -> a -> b -> a",
		"cycle found: a -> b -> a",
		"cycle found: b -> a -> b",
	}, err.Error()))
}

func TestHasCyclesAcyclic(t *testing.T) {
	g, err := NewGraph(createTestProject(), ServiceStopped)
	assert.NilError(t, err)
	hasCycle, err := g.HasCycles()
	assert.NilError(t, err)
	assert.Assert(t, !hasCycle)
}

// TestHasCyclesLayeredGraphIsFast builds layers of 4 services where each service
// depends on the 4 services of the next layer: 4^13 distinct dependency paths
// for 56 services. Walking every path (as HasCycles once did) takes several
// seconds; remembering finished vertices makes it linear.
func TestHasCyclesLayeredGraphIsFast(t *testing.T) {
	const layers, width = 14, 4
	name := func(layer, i int) string { return "l" + strconv.Itoa(layer) + "s" + strconv.Itoa(i) }

	project := &types.Project{Services: types.Services{}}
	for l := range layers {
		for i := range width {
			var deps []string
			if l < layers-1 {
				for j := range width {
					deps = append(deps, name(l+1, j))
				}
			}
			project.Services[name(l, i)] = serviceDependingOn(name(l, i), deps...)
		}
	}

	done := make(chan error, 1)
	go func() {
		_, err := NewGraph(project, ServiceStopped)
		done <- err
	}()
	select {
	case err := <-done:
		assert.NilError(t, err)
	case <-time.After(time.Second):
		t.Fatal("cycle detection did not complete in time on a layered graph")
	}
}
