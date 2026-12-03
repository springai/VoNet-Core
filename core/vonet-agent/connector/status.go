package connector

import (
	"sync"
	"time"
)

type StatusPhase string

const (
	StatusStarting     StatusPhase = "starting"
	StatusConnecting   StatusPhase = "connecting"
	StatusStreaming    StatusPhase = "streaming"
	StatusDisconnected StatusPhase = "disconnected"
	StatusFailed       StatusPhase = "failed"
)

type StatusSnapshot struct {
	Phase               StatusPhase `json:"phase"`
	Target              string      `json:"target,omitempty"`
	AgentID             string      `json:"agent_id,omitempty"`
	Version             string      `json:"version,omitempty"`
	InstanceID          uint64      `json:"instance_id,omitempty"`
	HelloSent           bool        `json:"hello_sent"`
	Connected           bool        `json:"connected"`
	LastAttemptAt       *time.Time  `json:"last_attempt_at,omitempty"`
	ConnectedAt         *time.Time  `json:"connected_at,omitempty"`
	LastHeartbeatAt     *time.Time  `json:"last_heartbeat_at,omitempty"`
	LastDisconnectedAt  *time.Time  `json:"last_disconnected_at,omitempty"`
	LastError           string      `json:"last_error,omitempty"`
	ConsecutiveFailures int         `json:"consecutive_failures"`
}

type StatusStore struct {
	mu     sync.RWMutex
	status StatusSnapshot
}

func NewStatusStore() *StatusStore {
	return &StatusStore{status: StatusSnapshot{Phase: StatusDisconnected}}
}

func (store *StatusStore) Snapshot() StatusSnapshot {
	if store == nil {
		return StatusSnapshot{Phase: StatusDisconnected}
	}
	store.mu.RLock()
	defer store.mu.RUnlock()
	value := store.status
	return value
}

func (store *StatusStore) begin(target, agentID, version string, instanceID uint64) {
	if store == nil {
		return
	}
	now := time.Now().UTC()
	store.mu.Lock()
	store.status.Phase = StatusConnecting
	store.status.Target = target
	store.status.AgentID = agentID
	store.status.Version = version
	store.status.InstanceID = instanceID
	store.status.HelloSent = false
	store.status.Connected = false
	store.status.LastAttemptAt = timePointer(now)
	store.mu.Unlock()
}

func (store *StatusStore) connected() {
	if store == nil {
		return
	}
	now := time.Now().UTC()
	store.mu.Lock()
	store.status.Phase = StatusStreaming
	store.status.HelloSent = true
	store.status.Connected = true
	store.status.ConnectedAt = timePointer(now)
	store.status.LastHeartbeatAt = timePointer(now)
	store.status.LastError = ""
	store.status.ConsecutiveFailures = 0
	store.mu.Unlock()
}

func (store *StatusStore) heartbeat() {
	if store == nil {
		return
	}
	now := time.Now().UTC()
	store.mu.Lock()
	store.status.LastHeartbeatAt = timePointer(now)
	store.mu.Unlock()
}

func (store *StatusStore) finished(err error) {
	if store == nil {
		return
	}
	now := time.Now().UTC()
	store.mu.Lock()
	store.status.Connected = false
	store.status.HelloSent = false
	store.status.LastDisconnectedAt = timePointer(now)
	if err != nil {
		store.status.Phase = StatusFailed
		store.status.LastError = err.Error()
		store.status.ConsecutiveFailures++
	} else {
		store.status.Phase = StatusDisconnected
		store.status.LastError = ""
	}
	store.mu.Unlock()
}

func timePointer(value time.Time) *time.Time {
	return &value
}
