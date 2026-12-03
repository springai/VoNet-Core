package connectivity

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/springai/VoNet-Core/core/vonet/store"
)

type memorySettings struct {
	value store.AppSetting
	found bool
}

func (settings *memorySettings) AppSetting(context.Context, string) (store.AppSetting, error) {
	if !settings.found {
		return store.AppSetting{}, store.ErrNotFound
	}
	return settings.value, nil
}

func (settings *memorySettings) UpsertAppSetting(_ context.Context, value store.AppSetting) error {
	settings.value = value
	settings.found = true
	return nil
}

func newTestMonitor(t *testing.T, threshold int, dial DialFunc) *Monitor {
	t.Helper()
	monitor, err := New(&memorySettings{}, nil)
	if err != nil {
		t.Fatal(err)
	}
	monitor.config.FailureThreshold = threshold
	monitor.state.FailureThreshold = threshold
	monitor.dial = dial
	return monitor
}

func TestMonitorOnlyBlocksAfterConsecutiveFailures(t *testing.T) {
	failing := errors.New("tcp failed")
	monitor := newTestMonitor(t, 3, func(context.Context, string, time.Duration) error {
		return failing
	})
	blocks := 0
	monitor.SetBlockedHandler(func(blocked bool) {
		if blocked {
			blocks++
		}
	})

	if state := monitor.State(); !state.Ready || state.Blocked {
		t.Fatalf("default state = %+v, want ready and not blocked", state)
	}
	monitor.check(context.Background())
	monitor.check(context.Background())
	if state := monitor.State(); !state.Ready || state.Blocked || state.ConsecutiveFailures != 2 {
		t.Fatalf("state below threshold = %+v", state)
	}
	monitor.check(context.Background())
	state := monitor.State()
	if state.Ready || !state.Blocked || state.ConsecutiveFailures != 3 || blocks != 1 {
		t.Fatalf("blocked state = %+v, block callbacks = %d", state, blocks)
	}
}

func TestMonitorSuccessResetsFailuresAndRecoversImmediately(t *testing.T) {
	failing := errors.New("tcp failed")
	result := failing
	monitor := newTestMonitor(t, 2, func(context.Context, string, time.Duration) error {
		return result
	})
	transitions := make([]bool, 0, 2)
	monitor.SetBlockedHandler(func(blocked bool) {
		transitions = append(transitions, blocked)
	})
	monitor.check(context.Background())
	monitor.check(context.Background())
	if !monitor.Blocked() {
		t.Fatal("monitor did not block at the configured threshold")
	}

	result = nil
	monitor.check(context.Background())
	state := monitor.State()
	if !state.Ready || state.Blocked || state.ConsecutiveFailures != 0 || len(transitions) != 2 || transitions[1] {
		t.Fatalf("recovered state = %+v, transitions = %v", state, transitions)
	}

	result = failing
	monitor.check(context.Background())
	if monitor.Blocked() {
		t.Fatal("one failure after recovery must not accumulate onto the previous streak")
	}
}

func TestNormalizeConfigUsesDefaults(t *testing.T) {
	config, err := NormalizeConfig(Config{})
	if err != nil {
		t.Fatal(err)
	}
	if config.Target != DefaultTarget ||
		config.SuccessIntervalMinutes != DefaultSuccessIntervalMinutes ||
		config.FailureIntervalSeconds != DefaultFailureIntervalSeconds ||
		config.RecoveryIntervalSeconds != DefaultRecoveryIntervalSeconds ||
		config.FailureThreshold != DefaultFailureThreshold {
		t.Fatalf("defaults = %+v", config)
	}
}

func TestNormalizeConfigMigratesLegacySuccessInterval(t *testing.T) {
	config, err := NormalizeConfig(Config{
		Target:                DefaultTarget,
		LegacyIntervalMinutes: 7,
		FailureThreshold:      20,
	})
	if err != nil {
		t.Fatal(err)
	}
	if config.SuccessIntervalMinutes != 7 {
		t.Fatalf("legacy success interval = %d, want 7", config.SuccessIntervalMinutes)
	}
}

func TestNewMigratesLegacyStoredSettings(t *testing.T) {
	settings := &memorySettings{
		found: true,
		value: store.AppSetting{
			Key:   SettingKey,
			Value: []byte(`{"target":"223.5.5.5:443","interval_minutes":7,"failure_threshold":20}`),
		},
	}
	monitor, err := New(settings, nil)
	if err != nil {
		t.Fatal(err)
	}
	state := monitor.State()
	if state.SuccessIntervalMinutes != 7 ||
		state.FailureIntervalSeconds != DefaultFailureIntervalSeconds ||
		state.RecoveryIntervalSeconds != DefaultRecoveryIntervalSeconds ||
		state.FailureThreshold != 20 {
		t.Fatalf("migrated state = %+v", state)
	}
}

func TestNextCheckDelayFollowsFailureAndRecoveryModes(t *testing.T) {
	monitor := newTestMonitor(t, 20, func(context.Context, string, time.Duration) error {
		return nil
	})
	monitor.config.SuccessIntervalMinutes = 5
	monitor.config.FailureIntervalSeconds = 5
	monitor.config.RecoveryIntervalSeconds = 60

	monitor.mu.Lock()
	monitor.state.ConsecutiveFailures = 1
	monitor.state.Blocked = false
	failureDelay := monitor.nextCheckDelayLocked()
	monitor.state.Blocked = true
	recoveryDelay := monitor.nextCheckDelayLocked()
	monitor.state.Blocked = false
	monitor.state.ConsecutiveFailures = 0
	successDelay := monitor.nextCheckDelayLocked()
	monitor.mu.Unlock()

	if failureDelay != 5*time.Second || recoveryDelay != 60*time.Second || successDelay != 5*time.Minute {
		t.Fatalf("delays = failure %s recovery %s success %s", failureDelay, recoveryDelay, successDelay)
	}
}
