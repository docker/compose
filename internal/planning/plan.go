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

package planning

import (
	"fmt"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/compose-spec/compose-go/v2/types"
	"github.com/moby/moby/api/types/container"
)

// OperationType identifies the kind of atomic operation in a reconciliation plan.
// Each operation maps to exactly one Docker API call.
type OperationType int

// OperationType values are explicit so that adding a new op in the middle of
// the list does not silently shift other values.
const (
	// Network operations
	OpCreateNetwork     OperationType = 1
	OpRemoveNetwork     OperationType = 2
	OpDisconnectNetwork OperationType = 3
	OpConnectNetwork    OperationType = 4

	// Volume operations
	OpCreateVolume OperationType = 10
	OpRemoveVolume OperationType = 11

	// Container operations
	OpCreateContainer OperationType = 20
	OpStartContainer  OperationType = 21
	OpStopContainer   OperationType = 22
	OpRemoveContainer OperationType = 23
	OpRenameContainer OperationType = 24
	// OpRestartContainer restarts a container in place, in one call to the
	// engine: it is stopped and started again without being recreated.
	OpRestartContainer OperationType = 25

	// Provider operations
	OpRunProvider OperationType = 30
	// OpStopProvider runs the stop action of the plugin of a provider service.
	OpStopProvider OperationType = 31
	// OpDownProvider runs the down action of the plugin of a provider service.
	OpDownProvider OperationType = 32

	// Start-phase operations
	OpWaitCondition OperationType = 40
	OpRunPreStart   OperationType = 41
	OpRunPostStart  OperationType = 42

	// Hook operations
	OpCreateHookContainer OperationType = 43
	// OpRunPreStop runs the pre_stop hooks of a container Compose is about to
	// stop. The stop depends on it.
	OpRunPreStop OperationType = 44

	// Job operations
	// OpRemoveJob removes a job from the engine's jobs registry.
	OpRemoveJob OperationType = 50

	// Image operations
	// OpRemoveImage removes an image of the project, by reference.
	OpRemoveImage OperationType = 60
	// OpRemoveDanglingImages removes a set of dangling images, by ID, and tells
	// about them as a whole on one row.
	OpRemoveDanglingImages OperationType = 61
)

// PlanPhase situates a node in the plan lifecycle. The Create phase converges
// resources and containers to their desired shape; the Start phase brings
// containers to running — dependency waits, pre_start hooks, starts,
// post_start hooks. The zero value is Create, so plans built before the start
// phase existed render unchanged.
type PlanPhase int

const (
	PhaseCreate PlanPhase = iota
	PhaseStart
)

// String returns the human-readable name of an OperationType.
func (o OperationType) String() string {
	switch o {
	case OpCreateNetwork:
		return "CreateNetwork"
	case OpRemoveNetwork:
		return "RemoveNetwork"
	case OpDisconnectNetwork:
		return "DisconnectNetwork"
	case OpConnectNetwork:
		return "ConnectNetwork"
	case OpCreateVolume:
		return "CreateVolume"
	case OpRemoveVolume:
		return "RemoveVolume"
	case OpCreateContainer:
		return "CreateContainer"
	case OpStartContainer:
		return "StartContainer"
	case OpStopContainer:
		return "StopContainer"
	case OpRemoveContainer:
		return "RemoveContainer"
	case OpRenameContainer:
		return "RenameContainer"
	case OpRestartContainer:
		return "RestartContainer"
	case OpRunPreStop:
		return "RunPreStop"
	case OpRunProvider:
		return "RunProvider"
	case OpStopProvider:
		return "StopProvider"
	case OpDownProvider:
		return "DownProvider"
	case OpWaitCondition:
		return "WaitCondition"
	case OpRunPreStart:
		return "RunPreStart"
	case OpRunPostStart:
		return "RunPostStart"
	case OpCreateHookContainer:
		return "CreateHookContainer"
	case OpRemoveJob:
		return "RemoveJob"
	case OpRemoveImage:
		return "RemoveImage"
	case OpRemoveDanglingImages:
		return "RemoveDanglingImages"
	default:
		return fmt.Sprintf("Unknown(%d)", int(o))
	}
}

// Operation describes a single atomic action to be performed by the executor.
type Operation struct {
	Type       OperationType
	ResourceID string // e.g. "service:web:1", "network:backend", "volume:data"
	Cause      string // why this operation is needed

	// Resource-specific data (only the relevant fields are set per operation type)
	Service      *types.ServiceConfig // for container operations and OpConnectNetwork
	Container    *container.Summary   // existing container (for stop/remove/rename)
	Inherited    *container.Summary   // container to inherit anonymous volumes from (for create-as-replacement)
	Number       int                  // container replica number (for create/connect)
	Name         string               // target container/resource name
	Network      *types.NetworkConfig // for network operations
	NetworkKey   string               // for OpConnectNetwork: compose key of the network, to build the endpoint settings
	Volume       *types.VolumeConfig  // for volume operations
	Timeout      *time.Duration       // for stop operations
	CreateNodeID int                  // for OpRenameContainer/start-phase ops: ID of the CreateContainer node whose result to target (0 with Container set: rename that existing container)
	Condition    string               // for OpWaitCondition: depends_on condition to wait for (service_healthy, ...)
	HookIndex    int                  // for OpCreateHookContainer: position of the hook in the service's hook list
	// ID identifies the resource to remove when the plan was built from what the
	// engine holds: the ID of the network (OpRemoveNetwork, Name otherwise), the
	// name a job is registered under (OpRemoveJob).
	ID string
	// Owner is the project a volume to remove belongs to, by its label, for a
	// teardown (OpRemoveVolume with KeepInUse): empty when it has none.
	Owner string
	// Images are the IDs of the images OpRemoveDanglingImages removes.
	Images []string
	// RemoveVolumes asks OpRemoveContainer to also remove the container's
	// anonymous volumes — what removing a hook-runner container has always done.
	RemoveVolumes bool
	// BestEffort marks an operation whose failure must not abort the plan.
	// Used for the optional removal of the old network on a rename (if the
	// network is still in use by non-Compose containers the removal is skipped
	// with a warning — the new network already carries a different name), and
	// for purging stale pre_start hook runners (a failed removal only warns:
	// it leaves the container visible, never blocks), and for renaming a
	// replacement left under its temporary name (a conflict only warns).
	BestEffort bool
	// IgnoreGone makes OpStopContainer, OpRestartContainer and OpRemoveContainer
	// accept a container that is gone by the time they run (not found), or already
	// being removed (conflict, for the removal): the state they were asked to reach
	// is reached either way (a restart finds nothing left to restart, and its
	// post_start hooks are skipped). It is what stopping, restarting and tearing
	// a project down tolerate, as the containers are listed some time before
	// they are acted on; creating or recreating containers does not.
	IgnoreGone bool
	// KeepInUse makes the removal of a resource that is still in use, or that
	// the engine no longer has, an outcome and not a failure: the resource is
	// left in place and the row says so (OpRemoveNetwork, OpRemoveVolume, OpRemoveJob, OpRemoveImage). It is
	// what a teardown has always done with a network that containers outside the
	// project still use.
	KeepInUse bool
	// Independent keeps the failure of this operation from cancelling the rest
	// of the plan: the operations that do not depend on it go on, and the plan
	// returns its error once they are done. The removals of the resources of a
	// project (networks, volumes, images...) are independent of one another.
	// Nothing may depend on an independent operation: its dependents would not be
	// told that it failed.
	Independent bool
}

// PlanNode is a single node in the reconciliation DAG. It represents one
// atomic operation and its dependencies on other nodes.
type PlanNode struct {
	ID        int // numeric identifier (#1, #2, ...)
	Operation Operation
	DependsOn []*PlanNode // prerequisite operations
	Group     string      // event grouping key (e.g. "recreate:web:1"); empty for ungrouped nodes
	Phase     PlanPhase   // lifecycle phase this node belongs to; zero is Create
}

// Plan is a directed acyclic graph of operations produced by the reconciler.
// Nodes are stored in topological order (dependencies before dependents).
type Plan struct {
	Nodes  []*PlanNode
	nextID int
}

// AddNode appends a new node to the plan and returns it.
func (p *Plan) AddNode(op Operation, group string, deps ...*PlanNode) *PlanNode {
	p.nextID++
	node := &PlanNode{
		ID:        p.nextID,
		Operation: op,
		DependsOn: deps,
		Group:     group,
	}
	p.Nodes = append(p.Nodes, node)
	return node
}

// String renders the plan as a human-readable graph for testing and debugging.
//
// Format per line: [dep1,dep2] -> #id resource, operation, cause [group]
//
// Examples:
//
//	[] -> #1 network:default, CreateNetwork, not found
//	[1] -> #2 service:web:1, CreateContainer, no existing container
//	[2] -> #3 service:web:1, StopContainer, replaced by #2 [recreate:web:1]
func (p *Plan) String() string {
	var sb strings.Builder
	for _, node := range p.Nodes {
		depIDs := make([]int, len(node.DependsOn))
		for i, d := range node.DependsOn {
			depIDs[i] = d.ID
		}
		sort.Ints(depIDs)
		deps := make([]string, len(depIDs))
		for i, id := range depIDs {
			deps[i] = strconv.Itoa(id)
		}
		fmt.Fprintf(&sb, "[%s] -> #%d %s, %s, %s",
			strings.Join(deps, ","),
			node.ID,
			node.Operation.ResourceID,
			node.Operation.Type,
			node.Operation.Cause,
		)
		if node.Group != "" {
			fmt.Fprintf(&sb, " [%s]", node.Group)
		}
		if node.Phase == PhaseStart {
			sb.WriteString(" {start}")
		}
		sb.WriteByte('\n')
	}
	return sb.String()
}

// IsEmpty returns true if the plan contains no operations.
func (p *Plan) IsEmpty() bool {
	return len(p.Nodes) == 0
}
