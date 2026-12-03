package connectivity

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/springai/VoNet-Core/core/vonet/store"
)

const (
	SettingKey                     = "network.connectivity"
	DefaultTarget                  = "223.5.5.5:443"
	DefaultSuccessIntervalMinutes  = 5
	DefaultFailureIntervalSeconds  = 5
	DefaultRecoveryIntervalSeconds = 60
	DefaultFailureThreshold        = 20
	defaultDialTimeout             = 10 * time.Second
)

var ErrBlocked = errors.New("network connectivity has blocked VoWiFi")

type Config struct {
	Target                  string `json:"target"`
	SuccessIntervalMinutes  int    `json:"success_interval_minutes"`
	FailureIntervalSeconds  int    `json:"failure_interval_seconds"`
	RecoveryIntervalSeconds int    `json:"recovery_interval_seconds"`
	FailureThreshold        int    `json:"failure_threshold"`
	LegacyIntervalMinutes   int    `json:"interval_minutes,omitempty"`
}

type State struct {
	Enabled                 bool       `json:"enabled"`
	Target                  string     `json:"target"`
	SuccessIntervalMinutes  int        `json:"success_interval_minutes"`
	FailureIntervalSeconds  int        `json:"failure_interval_seconds"`
	RecoveryIntervalSeconds int        `json:"recovery_interval_seconds"`
	FailureThreshold        int        `json:"failure_threshold"`
	Ready                   bool       `json:"ready"`
	Online                  bool       `json:"online"`
	Blocked                 bool       `json:"blocked"`
	Checked                 bool       `json:"checked"`
	ConsecutiveFailures     int        `json:"consecutive_failures"`
	LastCheckedAt           *time.Time `json:"last_checked_at,omitempty"`
	LastSuccessAt           *time.Time `json:"last_success_at,omitempty"`
	LastFailureAt           *time.Time `json:"last_failure_at,omitempty"`
	NextCheckAt             *time.Time `json:"next_check_at,omitempty"`
	LastError               string     `json:"last_error,omitempty"`
}

type SettingStore interface {
	AppSetting(context.Context, string) (store.AppSetting, error)
	UpsertAppSetting(context.Context, store.AppSetting) error
}

type DialFunc func(context.Context, string, time.Duration) error
type BlockedHandler func(bool)

type Monitor struct {
	store  SettingStore
	logger *slog.Logger
	dial   DialFunc

	mu      sync.RWMutex
	config  Config
	state   State
	handler BlockedHandler
	trigger chan struct{}
	cancel  context.CancelFunc
	wg      sync.WaitGroup
}

func New(settingStore SettingStore, logger *slog.Logger) (*Monitor, error) {
	if settingStore == nil {
		return nil, errors.New("connectivity: setting store is required")
	}
	if logger == nil {
		logger = slog.Default()
	}
	var config Config
	setting, err := settingStore.AppSetting(context.Background(), SettingKey)
	switch {
	case err == nil:
		if decodeErr := json.Unmarshal(setting.Value, &config); decodeErr != nil {
			return nil, fmt.Errorf("connectivity: decode settings: %w", decodeErr)
		}
	case errors.Is(err, store.ErrNotFound):
		config = Config{
			Target:                  DefaultTarget,
			SuccessIntervalMinutes:  DefaultSuccessIntervalMinutes,
			FailureIntervalSeconds:  DefaultFailureIntervalSeconds,
			RecoveryIntervalSeconds: DefaultRecoveryIntervalSeconds,
			FailureThreshold:        DefaultFailureThreshold,
		}
	default:
		return nil, fmt.Errorf("connectivity: load settings: %w", err)
	}
	normalized, err := NormalizeConfig(config)
	if err != nil {
		return nil, err
	}
	now := time.Now().UTC()
	return &Monitor{
		store:  settingStore,
		logger: logger,
		dial:   DialTCP,
		config: normalized,
		state: State{
			Enabled:                 true,
			Target:                  normalized.Target,
			SuccessIntervalMinutes:  normalized.SuccessIntervalMinutes,
			FailureIntervalSeconds:  normalized.FailureIntervalSeconds,
			RecoveryIntervalSeconds: normalized.RecoveryIntervalSeconds,
			FailureThreshold:        normalized.FailureThreshold,
			Ready:                   true,
			Online:                  true,
			NextCheckAt:             timePointer(now),
		},
		trigger: make(chan struct{}, 1),
	}, nil
}

func NormalizeConfig(config Config) (Config, error) {
	target := strings.TrimSpace(config.Target)
	if target == "" {
		target = DefaultTarget
	}
	if _, _, err := net.SplitHostPort(target); err != nil {
		return Config{}, errors.New("TCP target must use host:port format")
	}
	successInterval := config.SuccessIntervalMinutes
	if successInterval == 0 {
		successInterval = config.LegacyIntervalMinutes
	}
	if successInterval == 0 {
		successInterval = DefaultSuccessIntervalMinutes
	}
	if successInterval < 1 || successInterval > 1440 {
		return Config{}, errors.New("TCP success interval must be between 1 and 1440 minutes")
	}
	failureInterval := config.FailureIntervalSeconds
	if failureInterval == 0 {
		failureInterval = DefaultFailureIntervalSeconds
	}
	if failureInterval < 1 || failureInterval > 3600 {
		return Config{}, errors.New("TCP failure interval must be between 1 and 3600 seconds")
	}
	recoveryInterval := config.RecoveryIntervalSeconds
	if recoveryInterval == 0 {
		recoveryInterval = DefaultRecoveryIntervalSeconds
	}
	if recoveryInterval < 1 || recoveryInterval > 3600 {
		return Config{}, errors.New("TCP recovery interval must be between 1 and 3600 seconds")
	}
	threshold := config.FailureThreshold
	if threshold == 0 {
		threshold = DefaultFailureThreshold
	}
	if threshold < 1 || threshold > 10000 {
		return Config{}, errors.New("TCP failure threshold must be between 1 and 10000")
	}
	return Config{
		Target:                  target,
		SuccessIntervalMinutes:  successInterval,
		FailureIntervalSeconds:  failureInterval,
		RecoveryIntervalSeconds: recoveryInterval,
		FailureThreshold:        threshold,
	}, nil
}

func DialTCP(ctx context.Context, target string, timeout time.Duration) error {
	dialer := net.Dialer{Timeout: timeout}
	connection, err := dialer.DialContext(ctx, "tcp", target)
	if err != nil {
		return err
	}
	return connection.Close()
}

func (monitor *Monitor) Start(ctx context.Context) {
	if monitor == nil {
		return
	}
	monitor.mu.Lock()
	if monitor.cancel != nil {
		monitor.mu.Unlock()
		return
	}
	runContext, cancel := context.WithCancel(context.WithoutCancel(ctx))
	monitor.cancel = cancel
	monitor.mu.Unlock()
	monitor.wg.Add(1)
	go monitor.run(runContext)
}

func (monitor *Monitor) Stop() {
	if monitor == nil {
		return
	}
	monitor.mu.Lock()
	cancel := monitor.cancel
	monitor.cancel = nil
	monitor.mu.Unlock()
	if cancel != nil {
		cancel()
	}
	monitor.wg.Wait()
}

func (monitor *Monitor) SetBlockedHandler(handler BlockedHandler) {
	monitor.mu.Lock()
	monitor.handler = handler
	monitor.mu.Unlock()
}

func (monitor *Monitor) State() State {
	monitor.mu.RLock()
	defer monitor.mu.RUnlock()
	state := monitor.state
	return state
}

func (monitor *Monitor) Blocked() bool {
	return monitor.State().Blocked
}

func (monitor *Monitor) AllowsVoWiFi() bool {
	return monitor.State().Ready
}

func (monitor *Monitor) Update(ctx context.Context, config Config) (State, error) {
	normalized, err := NormalizeConfig(config)
	if err != nil {
		return State{}, err
	}
	encoded, err := json.Marshal(normalized)
	if err != nil {
		return State{}, fmt.Errorf("encode connectivity settings: %w", err)
	}
	if err := monitor.store.UpsertAppSetting(ctx, store.AppSetting{
		Key:   SettingKey,
		Value: encoded,
	}); err != nil {
		return State{}, fmt.Errorf("persist connectivity settings: %w", err)
	}

	monitor.mu.Lock()
	previous := monitor.config
	previousBlocked := monitor.state.Blocked
	monitor.config = normalized
	monitor.state.Target = normalized.Target
	monitor.state.SuccessIntervalMinutes = normalized.SuccessIntervalMinutes
	monitor.state.FailureIntervalSeconds = normalized.FailureIntervalSeconds
	monitor.state.RecoveryIntervalSeconds = normalized.RecoveryIntervalSeconds
	monitor.state.FailureThreshold = normalized.FailureThreshold
	if previous.Target != normalized.Target {
		monitor.state.Online = true
		monitor.state.Blocked = false
		monitor.state.Ready = true
		monitor.state.Checked = false
		monitor.state.ConsecutiveFailures = 0
		monitor.state.LastError = ""
	}
	monitor.recalculateBlockedLocked()
	state := monitor.state
	handler := monitor.handler
	blocked := state.Blocked
	monitor.mu.Unlock()

	if handler != nil && previousBlocked != state.Blocked {
		handler(blocked)
	}
	monitor.requestCheck()
	return state, nil
}

func (monitor *Monitor) requestCheck() {
	select {
	case monitor.trigger <- struct{}{}:
	default:
	}
}

func (monitor *Monitor) run(ctx context.Context) {
	defer monitor.wg.Done()
	for {
		monitor.check(ctx)
		timer := time.NewTimer(monitor.nextCheckDelay())
		select {
		case <-ctx.Done():
			timer.Stop()
			return
		case <-timer.C:
		case <-monitor.trigger:
			timer.Stop()
		}
	}
}

func (monitor *Monitor) check(ctx context.Context) {
	monitor.mu.RLock()
	target := monitor.config.Target
	monitor.mu.RUnlock()
	checkContext, cancel := context.WithTimeout(ctx, defaultDialTimeout)
	err := monitor.dial(checkContext, target, defaultDialTimeout)
	cancel()
	if ctx.Err() != nil {
		return
	}
	now := time.Now().UTC()

	monitor.mu.Lock()
	previousBlocked := monitor.state.Blocked
	monitor.state.Checked = true
	monitor.state.LastCheckedAt = timePointer(now)
	if err == nil {
		monitor.state.Online = true
		monitor.state.ConsecutiveFailures = 0
		monitor.state.LastSuccessAt = timePointer(now)
		monitor.state.LastError = ""
	} else {
		monitor.state.Online = false
		monitor.state.ConsecutiveFailures++
		monitor.state.LastFailureAt = timePointer(now)
		monitor.state.LastError = err.Error()
	}
	monitor.recalculateBlockedLocked()
	monitor.state.NextCheckAt = timePointer(now.Add(monitor.nextCheckDelayLocked()))
	state := monitor.state
	handler := monitor.handler
	monitor.mu.Unlock()

	if err != nil {
		monitor.logger.Warn("TCP connectivity check failed", "target", target, "consecutive_failures", state.ConsecutiveFailures, "error", err)
	}
	if handler != nil && previousBlocked != state.Blocked {
		handler(state.Blocked)
	}
}

func (monitor *Monitor) nextCheckDelay() time.Duration {
	monitor.mu.RLock()
	defer monitor.mu.RUnlock()
	return monitor.nextCheckDelayLocked()
}

func (monitor *Monitor) nextCheckDelayLocked() time.Duration {
	switch {
	case monitor.state.Blocked:
		return time.Duration(monitor.config.RecoveryIntervalSeconds) * time.Second
	case monitor.state.ConsecutiveFailures > 0:
		return time.Duration(monitor.config.FailureIntervalSeconds) * time.Second
	default:
		return time.Duration(monitor.config.SuccessIntervalMinutes) * time.Minute
	}
}

func (monitor *Monitor) recalculateBlockedLocked() {
	monitor.state.Blocked = monitor.state.ConsecutiveFailures >= monitor.config.FailureThreshold
	monitor.state.Ready = !monitor.state.Blocked
	if monitor.state.Blocked {
		monitor.state.Online = false
	}
}

func timePointer(value time.Time) *time.Time {
	return &value
}

func ParseInt(value string) (int, error) {
	return strconv.Atoi(strings.TrimSpace(value))
}
