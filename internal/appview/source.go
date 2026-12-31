// Package appview discovers the application running in a fleet instance.
// Discovery runs beside the applications. The daemon receives map updates,
// application history, requested logs and scoped exports over the exec stream.
package appview

import (
	"context"
	"sync/atomic"
	"time"

	"github.com/BenjaminBenetti/fleet-man/fleetgrpc"
)

// Config identifies the instance to the engine. Host restricts discovery
// to the instance's Compose siblings on the daemon host.
type Config struct {
	guard       *withdrawalGuard
	podman      *podmanService
	ContainerID string
	Workspace   string
	Checkout    *Checkout `json:",omitempty"`
	Host        bool
	Private     bool   // a Kubernetes instance has an engine of its own
	Collect     bool   // copy telemetry and follow console output
	Socket      string // original socket when retrying with elevated privileges
	// Only the host knows the address of a Compose sibling. The listener
	// still belongs to the instance and must be closed with its helper.
	ForwardSibling func(context.Context, string, func(uint32)) error `json:"-"`
}

// A source publishes a fresh, immutable part whenever its view changes.
// Targets are local handles. Commands from the viewer must resolve to one
// of these, never directly to a container id, command line or file path.
type part struct {
	Groups  []*fleetgrpc.AppGroup
	Nodes   []*fleetgrpc.AppNode
	Edges   []*fleetgrpc.AppEdge
	Sources *fleetgrpc.AppSources
	Targets map[string]target
	Memory  []ClusterMemory
}

type target struct {
	Key      string // log source generation, changes after each restart
	workload *kubeTarget
	Action   func(ctx context.Context, action string) error
	Forward  func(ctx context.Context, port uint32, ready func(uint32)) error
	Logs     func(ctx context.Context, tail uint32, follow bool, emit func(*fleetgrpc.AppLogLine)) error
}

type engineUpdate struct {
	ambiguous                        bool
	noStats                          bool
	sidecar                          bool
	events                           bool
	receivers                        map[string]bool
	reserved                         map[networkName]bool
	api                              *dockerAPI
	sharedScope                      *dockerScope
	userns                           bool
	ID, Engine, User, Socket, Detail string
	Other, Finished                  uint32
	SelfProject, SelfService         string
	Containers                       []container
	Clusters                         []clusterNode
}

// One visible container before Compose services and their replicas are folded.
type container struct {
	stopRequested *atomic.Bool

	ID         string
	PID        int // engine PID, verified locally before checking listeners
	Networks   map[string]dockerNetwork
	Mode       string
	Exporter   exporterConfig
	Node       *fleetgrpc.AppNode
	Target     target
	Project    string
	Service    string
	Number     string
	Dir        string
	Files      []string // absolute, in Compose override order
	Depends    string   // com.docker.compose.depends_on
	OneOff     bool
	AutoRemove bool
	Started    time.Time
}

type clusterNode struct {
	Name, ID, Driver string
	IPs              []string
	Running, Stopped bool
}

type kubeInput struct {
	EngineID, SelfID, Workspace string
	Checkout                    *Checkout
	Nodes                       []clusterNode
	UnknownNodes                bool     // no successful Docker listing
	Contexts                    []string // explicit user selection only
}

// ClusterMemory is the last view of a local cluster whose node still exists.
type ClusterMemory struct {
	Name, UID  string
	Groups     []*fleetgrpc.AppGroup
	Nodes      []*fleetgrpc.AppNode
	Replicas   map[string]uint32 `json:",omitempty"` // last nonzero desired count by controller UID
	ScaledDown map[string]int64  `json:",omitempty"` // first observation at zero by controller revision
}
