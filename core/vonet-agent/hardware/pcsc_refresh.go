package hardware

import (
	"strings"
	"time"

	"github.com/springai/VoNet-Core/core/public/modem"
	"github.com/springai/VoNet-Core/core/public/pcsc"
)

const (
	pcscIdentityRefreshInterval = 30 * time.Minute
	pcscIdentityRetryInterval   = 30 * time.Second
)

type pcscReaderState struct {
	Present        bool
	ATR            string
	DiscoveryIssue string
}

type pcscRefreshState struct {
	reader      pcscReaderState
	lastTry     time.Time
	lastSuccess time.Time
}

type pcscRefreshTracker struct {
	states map[string]pcscRefreshState
}

func forcePCSCIdentityRead(commandID string) bool {
	return strings.TrimSpace(commandID) == "initial-snapshot"
}

func newPCSCRefreshTracker() *pcscRefreshTracker {
	return &pcscRefreshTracker{states: make(map[string]pcscRefreshState)}
}

func pcscReaderStateFor(readers []pcsc.Reader, candidate modem.Candidate) (pcscReaderState, bool) {
	for _, reader := range readers {
		if strings.TrimSpace(candidate.ReaderName) != "" &&
			reader.ReaderName == candidate.ReaderName {
			return pcscReaderState{
				Present: reader.CardPresent, ATR: strings.ToUpper(reader.ATR),
				DiscoveryIssue: strings.TrimSpace(reader.DiscoveryIssue),
			}, true
		}
	}
	for _, reader := range readers {
		if strings.TrimSpace(candidate.USBPath) != "" && reader.USBPath == candidate.USBPath {
			return pcscReaderState{
				Present: reader.CardPresent, ATR: strings.ToUpper(reader.ATR),
				DiscoveryIssue: strings.TrimSpace(reader.DiscoveryIssue),
			}, true
		}
	}
	return pcscReaderState{}, false
}

func (tracker *pcscRefreshTracker) shouldRefresh(
	id string,
	reader pcscReaderState,
	snapshotPresent bool,
	force bool,
	now time.Time,
) (bool, string) {
	previous, seen := tracker.states[id]
	tracker.states[id] = pcscRefreshState{
		reader: reader, lastTry: previous.lastTry, lastSuccess: previous.lastSuccess,
	}
	switch {
	case force:
		return true, "requested"
	case !snapshotPresent:
		return true, "snapshot_missing"
	case !seen:
		return true, "initial"
	case previous.reader != reader:
		return true, "reader_state_changed"
	case previous.lastSuccess.IsZero():
		if previous.lastTry.IsZero() || now.Sub(previous.lastTry) >= pcscIdentityRetryInterval {
			return true, "retry"
		}
		return false, ""
	case now.Sub(previous.lastSuccess) >= pcscIdentityRefreshInterval:
		return true, "periodic_verification"
	default:
		return false, ""
	}
}

func (tracker *pcscRefreshTracker) markAttempt(id string, at time.Time, success bool) {
	state := tracker.states[id]
	state.lastTry = at
	if success {
		state.lastSuccess = at
	}
	tracker.states[id] = state
}
