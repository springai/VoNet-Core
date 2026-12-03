package developer

import (
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"testing"

	"github.com/springai/VoNet-Core/core/vonet/exportproxy"
	"github.com/springai/VoNet-Core/core/vonet/httpsmode"
	"github.com/springai/VoNet-Core/core/vonet/store"
)

func TestResetExperimentalRestoresDefaults(t *testing.T) {
	ctx := context.Background()
	database, err := store.Open(ctx, filepath.Join(t.TempDir(), "vonet.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()
	if err := SetSMSHourlyLimit(ctx, database, 18); err != nil {
		t.Fatal(err)
	}
	enabled, _ := json.Marshal(map[string]bool{"enabled": true})
	if err := database.UpsertAppSetting(ctx, store.AppSetting{Key: httpsmode.SettingKey, Value: enabled}); err != nil {
		t.Fatal(err)
	}
	if err := database.UpsertDevice(ctx, store.Device{ID: "modem-1", Name: "modem-1", NetworkEnabled: true}); err != nil {
		t.Fatal(err)
	}
	if err := database.UpsertSimCard(ctx, store.SimCard{ICCID: "8901000000000000001"}); err != nil {
		t.Fatal(err)
	}
	if err := database.UpsertCardPolicy(ctx, store.CardPolicy{ICCID: "8901000000000000001", NetworkEnabled: true, IPVersion: "IPV4V6"}); err != nil {
		t.Fatal(err)
	}
	if err := database.UpsertAppSetting(ctx, store.AppSetting{Key: exportproxy.SettingKey, Value: json.RawMessage(`[]`)}); err != nil {
		t.Fatal(err)
	}
	if err := ResetExperimental(ctx, database); err != nil {
		t.Fatal(err)
	}
	if limit := SMSHourlyLimit(ctx, database); limit != DefaultSMSHourlyLimit {
		t.Fatalf("SMS hourly limit = %d, want %d", limit, DefaultSMSHourlyLimit)
	}
	setting, err := database.AppSetting(ctx, httpsmode.SettingKey)
	if err != nil {
		t.Fatal(err)
	}
	var document struct {
		Enabled bool `json:"enabled"`
	}
	if err := json.Unmarshal(setting.Value, &document); err != nil || document.Enabled {
		t.Fatalf("HTTPS setting = %s, error = %v", setting.Value, err)
	}
	device, err := database.Device(ctx, "modem-1")
	if err != nil || device.NetworkEnabled {
		t.Fatalf("device roaming data was not disabled: %+v, %v", device, err)
	}
	policy, err := database.CardPolicy(ctx, "8901000000000000001")
	if err != nil || policy.NetworkEnabled {
		t.Fatalf("card roaming policy was not disabled: %+v, %v", policy, err)
	}
	if _, err := database.AppSetting(ctx, exportproxy.SettingKey); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("export proxy configurations were not deleted: %v", err)
	}
}

func TestAutoClearModemStorageDefaultsEnabled(t *testing.T) {
	ctx := context.Background()
	database, err := store.Open(ctx, filepath.Join(t.TempDir(), "vonet.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()
	if !AutoClearModemStorage(ctx, database) {
		t.Fatal("missing setting should default to enabled")
	}
	if err := SetAutoClearModemStorage(ctx, database, false); err != nil {
		t.Fatal(err)
	}
	if AutoClearModemStorage(ctx, database) {
		t.Fatal("explicit false should disable auto-clear")
	}
	if err := SetAutoClearModemStorage(ctx, database, true); err != nil {
		t.Fatal(err)
	}
	if !AutoClearModemStorage(ctx, database) {
		t.Fatal("explicit true should enable auto-clear")
	}
}

func TestSetSMSHourlyLimitRequiresPositiveInteger(t *testing.T) {
	ctx := context.Background()
	database, err := store.Open(ctx, filepath.Join(t.TempDir(), "vonet.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()
	if SetSMSHourlyLimit(ctx, database, 0) == nil || SetSMSHourlyLimit(ctx, database, -1) == nil {
		t.Fatal("non-positive SMS hourly limit was accepted")
	}
	if err := SetSMSHourlyLimit(ctx, database, 21); err != nil {
		t.Fatal(err)
	}
	if got := SMSHourlyLimit(ctx, database); got != 21 {
		t.Fatalf("SMS hourly limit = %d, want 21", got)
	}
}

func TestStoredSMSHourlyLimitIsNotClamped(t *testing.T) {
	ctx := context.Background()
	database, err := store.Open(ctx, filepath.Join(t.TempDir(), "vonet.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()
	value, _ := json.Marshal(map[string]int{"limit": 1000})
	if err := database.UpsertAppSetting(ctx, store.AppSetting{Key: SMSHourlyLimitKey, Value: value}); err != nil {
		t.Fatal(err)
	}
	if got := SMSHourlyLimit(ctx, database); got != 1000 {
		t.Fatalf("SMS hourly limit = %d, want 1000", got)
	}
}
