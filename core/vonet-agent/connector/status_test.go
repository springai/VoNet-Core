package connector

import (
	"errors"
	"testing"
)

func TestStatusStoreTracksStreamingAndFailure(t *testing.T) {
	store := NewStatusStore()
	store.begin("vonet.example:17577", "agent-1", "0.1.0", 42)
	status := store.Snapshot()
	if status.Phase != StatusConnecting || status.Target != "vonet.example:17577" || status.AgentID != "agent-1" {
		t.Fatalf("begin status = %+v", status)
	}
	store.connected()
	status = store.Snapshot()
	if status.Phase != StatusStreaming || !status.Connected || !status.HelloSent || status.ConsecutiveFailures != 0 {
		t.Fatalf("connected status = %+v", status)
	}
	store.heartbeat()
	if store.Snapshot().LastHeartbeatAt == nil {
		t.Fatal("heartbeat timestamp was not recorded")
	}
	store.finished(errors.New("stream closed"))
	status = store.Snapshot()
	if status.Phase != StatusFailed || status.Connected || status.HelloSent ||
		status.ConsecutiveFailures != 1 || status.LastError != "stream closed" {
		t.Fatalf("failed status = %+v", status)
	}
}
