package connector

import "testing"

func TestHardwareSnapshotCadence(t *testing.T) {
	for sequence, expected := range map[uint64]bool{
		1: false, 2: false, 3: true,
		4: false, 5: false, 6: true,
	} {
		if got := hardwareSnapshotDue(sequence); got != expected {
			t.Fatalf("hardwareSnapshotDue(%d)=%v, want %v", sequence, got, expected)
		}
	}
}
