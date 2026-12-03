package developer

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/springai/VoNet-Core/core/vonet/exportproxy"
	"github.com/springai/VoNet-Core/core/vonet/httpsmode"
	"github.com/springai/VoNet-Core/core/vonet/store"
)

func Enabled(ctx context.Context, database *store.Store) bool {
	setting, err := database.AppSetting(ctx, EnabledSettingKey)
	if err != nil {
		return false
	}
	var document struct {
		Enabled bool `json:"enabled"`
	}
	return json.Unmarshal(setting.Value, &document) == nil && document.Enabled
}

const (
	EnabledSettingKey        = "developer.enabled"
	SMSHourlyLimitKey        = "developer.sms_hourly_limit"
	AutoClearModemStorageKey = "sms.auto_clear_modem_storage"
	DefaultSMSHourlyLimit    = 10
)

// SMSHourlyLimit is enforced regardless of developer mode. Developer mode
// only controls whether administrators can see and modify this value.
func SMSHourlyLimit(ctx context.Context, database *store.Store) int {
	setting, err := database.AppSetting(ctx, SMSHourlyLimitKey)
	if err != nil {
		return DefaultSMSHourlyLimit
	}
	var document struct {
		Limit int `json:"limit"`
	}
	if json.Unmarshal(setting.Value, &document) != nil || document.Limit < 1 {
		return DefaultSMSHourlyLimit
	}
	return document.Limit
}

func SetSMSHourlyLimit(ctx context.Context, database *store.Store, limit int) error {
	if limit < 1 {
		return errors.New("SMS hourly limit must be greater than or equal to 1")
	}
	value, err := json.Marshal(map[string]int{"limit": limit})
	if err != nil {
		return err
	}
	return database.UpsertAppSetting(ctx, store.AppSetting{Key: SMSHourlyLimitKey, Value: value})
}

// AutoClearModemStorage reports whether safely archived and decoded SMS may
// have their modem SM/ME copies deleted. A missing setting is enabled so existing
// deployments start reclaiming the small ME mailbox after upgrade.
func AutoClearModemStorage(ctx context.Context, database *store.Store) bool {
	if database == nil {
		return true
	}
	setting, err := database.AppSetting(ctx, AutoClearModemStorageKey)
	if err != nil {
		return true
	}
	var document struct {
		Enabled *bool `json:"enabled"`
	}
	if json.Unmarshal(setting.Value, &document) != nil || document.Enabled == nil {
		return true
	}
	return *document.Enabled
}

func SetAutoClearModemStorage(ctx context.Context, database *store.Store, enabled bool) error {
	value, err := json.Marshal(map[string]bool{"enabled": enabled})
	if err != nil {
		return err
	}
	return database.UpsertAppSetting(ctx, store.AppSetting{Key: AutoClearModemStorageKey, Value: value})
}

// ResetExperimental restores every mutable developer-only setting. It is
// called both by `vonet develop off` and at startup whenever developer mode is
// disabled, so stale database values cannot silently remain active.
func ResetExperimental(ctx context.Context, database *store.Store) error {
	httpsValue, err := json.Marshal(map[string]bool{"enabled": false})
	if err != nil {
		return err
	}
	var resetErrors []error
	if err := database.UpsertAppSetting(ctx, store.AppSetting{Key: httpsmode.SettingKey, Value: httpsValue}); err != nil {
		resetErrors = append(resetErrors, fmt.Errorf("reset self-signed HTTPS: %w", err))
	}
	if err := SetSMSHourlyLimit(ctx, database, DefaultSMSHourlyLimit); err != nil {
		resetErrors = append(resetErrors, fmt.Errorf("reset SMS hourly limit: %w", err))
	}
	if err := database.DeleteAppSetting(ctx, exportproxy.SettingKey); err != nil && !errors.Is(err, store.ErrNotFound) {
		resetErrors = append(resetErrors, fmt.Errorf("delete export proxy configurations: %w", err))
	}
	devices, err := database.ListDevices(ctx)
	if err != nil {
		resetErrors = append(resetErrors, fmt.Errorf("list devices while disabling roaming data: %w", err))
	} else {
		for _, device := range devices {
			if !device.NetworkEnabled {
				continue
			}
			device.NetworkEnabled = false
			if err := database.UpsertDevice(ctx, device); err != nil {
				resetErrors = append(resetErrors, fmt.Errorf("disable roaming data for device %s: %w", device.ID, err))
			}
		}
	}
	policies, err := database.ListCardPolicies(ctx)
	if err != nil {
		resetErrors = append(resetErrors, fmt.Errorf("list card policies while disabling roaming data: %w", err))
	} else {
		for _, policy := range policies {
			if !policy.NetworkEnabled {
				continue
			}
			policy.NetworkEnabled = false
			if err := database.UpsertCardPolicy(ctx, policy); err != nil {
				resetErrors = append(resetErrors, fmt.Errorf("disable roaming policy for card %s: %w", policy.ICCID, err))
			}
		}
	}
	return errors.Join(resetErrors...)
}
