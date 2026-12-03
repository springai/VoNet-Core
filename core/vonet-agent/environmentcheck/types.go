package environmentcheck

import "time"

type Status string

const (
	StatusPass    Status = "pass"
	StatusWarning Status = "warning"
	StatusFailure Status = "failure"
	StatusSkipped Status = "skipped"
)

type Check struct {
	ID         string `json:"id"`
	Category   string `json:"category"`
	Name       string `json:"name"`
	Status     Status `json:"status"`
	Summary    string `json:"summary"`
	Details    string `json:"details,omitempty"`
	Fix        string `json:"fix,omitempty"`
	DurationMs int64  `json:"duration_ms"`
}

type HostInfo struct {
	Hostname     string `json:"hostname"`
	GOOS         string `json:"goos"`
	GOARCH       string `json:"goarch"`
	Kernel       string `json:"kernel,omitempty"`
	AgentVersion string `json:"agent_version"`
}

type GRPCLiveStatus struct {
	Phase               string     `json:"phase"`
	Target              string     `json:"target,omitempty"`
	AgentID             string     `json:"agent_id,omitempty"`
	Connected           bool       `json:"connected"`
	HelloSent           bool       `json:"hello_sent"`
	LastAttemptAt       *time.Time `json:"last_attempt_at,omitempty"`
	ConnectedAt         *time.Time `json:"connected_at,omitempty"`
	LastHeartbeatAt     *time.Time `json:"last_heartbeat_at,omitempty"`
	LastDisconnectedAt  *time.Time `json:"last_disconnected_at,omitempty"`
	LastError           string     `json:"last_error,omitempty"`
	ConsecutiveFailures int        `json:"consecutive_failures"`
}

type Report struct {
	GeneratedAt time.Time      `json:"generated_at"`
	DurationMs  int64          `json:"duration_ms"`
	Overall     Status         `json:"overall"`
	Summary     string         `json:"summary"`
	Host        HostInfo       `json:"host"`
	GRPCLive    GRPCLiveStatus `json:"grpc_live"`
	Checks      []Check        `json:"checks"`
}
