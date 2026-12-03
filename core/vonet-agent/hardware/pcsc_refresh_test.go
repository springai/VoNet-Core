package hardware

import (
	"testing"
	"time"

	"github.com/springai/VoNet-Core/core/public/modem"
	"github.com/springai/VoNet-Core/core/public/pcsc"
)

func TestPCSCRefreshTrackerAvoidsRepeatedIdentityReads(t *testing.T) {
	tracker := newPCSCRefreshTracker()
	now := time.Unix(1_700_000_000, 0)
	reader := pcscReaderState{Present: true, ATR: "3B00"}

	refresh, reason := tracker.shouldRefresh("reader-1", reader, true, false, now)
	if !refresh || reason != "initial" {
		t.Fatalf("initial refresh=%v reason=%q", refresh, reason)
	}
	tracker.markAttempt("reader-1", now, true)

	if refresh, _ := tracker.shouldRefresh("reader-1", reader, true, false, now.Add(10*time.Second)); refresh {
		t.Fatal("unchanged PCSC reader triggered another identity read")
	}

	refresh, reason = tracker.shouldRefresh("reader-1", reader, true, false, now.Add(31*time.Minute))
	if !refresh || reason != "periodic_verification" {
		t.Fatalf("periodic refresh=%v reason=%q", refresh, reason)
	}
}

func TestPCSCRefreshTrackerReadsImmediatelyAfterReaderStateChanges(t *testing.T) {
	tracker := newPCSCRefreshTracker()
	now := time.Unix(1_700_000_000, 0)
	reader := pcscReaderState{Present: true, ATR: "3B00"}
	tracker.shouldRefresh("reader-1", reader, true, false, now)
	tracker.markAttempt("reader-1", now, true)

	changed := reader
	changed.ATR = "3B01"
	refresh, reason := tracker.shouldRefresh("reader-1", changed, true, false, now.Add(time.Second))
	if !refresh || reason != "reader_state_changed" {
		t.Fatalf("changed refresh=%v reason=%q", refresh, reason)
	}
}

func TestPCSCRefreshTrackerRetriesFailuresWithBackoff(t *testing.T) {
	tracker := newPCSCRefreshTracker()
	now := time.Unix(1_700_000_000, 0)
	reader := pcscReaderState{Present: true, ATR: "3B00"}
	tracker.shouldRefresh("reader-1", reader, true, false, now)
	tracker.markAttempt("reader-1", now, false)

	if refresh, _ := tracker.shouldRefresh("reader-1", reader, true, false, now.Add(10*time.Second)); refresh {
		t.Fatal("failed identity read was retried too quickly")
	}
	refresh, reason := tracker.shouldRefresh("reader-1", reader, true, false, now.Add(31*time.Second))
	if !refresh || reason != "retry" {
		t.Fatalf("retry refresh=%v reason=%q", refresh, reason)
	}
}

func TestPCSCReaderStateMatching(t *testing.T) {
	readers := []pcsc.Reader{{ReaderName: "48EF0000", USBPath: "3-2", CardPresent: true, ATR: "3b00"}}
	state, found := pcscReaderStateFor(readers, modem.Candidate{ReaderName: "48EF0000", USBPath: "3-2"})
	if !found || !state.Present || state.ATR != "3B00" {
		t.Fatalf("reader state=%#v", state)
	}
	if _, found := pcscReaderStateFor(readers, modem.Candidate{ReaderName: "other", USBPath: "9-9"}); found {
		t.Fatal("unknown reader unexpectedly matched")
	}
}

func TestOnlyInitialSnapshotForcesPCSCIdentityRead(t *testing.T) {
	if !forcePCSCIdentityRead("initial-snapshot") {
		t.Fatal("initial snapshot should verify PCSC identity")
	}
	for _, commandID := range []string{"status-1", "rescan-abc", ""} {
		if forcePCSCIdentityRead(commandID) {
			t.Fatalf("%q unexpectedly forced PCSC identity read", commandID)
		}
	}
}
