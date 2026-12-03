package store

import (
	"context"
	"database/sql"
	"errors"
	"path/filepath"
	"testing"

	"github.com/springai/VoNet-Core/core/public/pcscimei"
)

func pcscTestDevice(id, serial string) Device {
	return Device{
		ID:             id,
		Name:           id,
		DeviceType:     DeviceTypeUSBSIMReader,
		ControlDevice:  serial,
		USBPath:        "usb-" + serial,
		DeviceBackend:  "pcsc",
		ESIMTransport:  "pcsc",
		SMSEnabled:     true,
		VoWiFiEnabled:  true,
		NetworkEnabled: false,
	}
}

func TestMigration43ReplacesPoolAndClearsDeviceIMEILeases(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "card-imei-migration.db")
	raw, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	for version := 1; version <= 27; version++ {
		for _, statement := range migrationStatements(version) {
			if _, err := raw.ExecContext(ctx, statement); err != nil {
				t.Fatalf("create v%d schema: %v", version, err)
			}
		}
	}
	if _, err := raw.ExecContext(ctx, `
		INSERT INTO devices (
			id, name, device_type, control_device, usb_path, modem_imei, extra_json, created_at, updated_at
		) VALUES
			('Reader-A', 'Reader A', 'usb_sim_reader', 'SER-A', '1-1', '111111111111111', '{"legacy":true}', 100, 100),
			('Reader-fixed', 'Reader fixed', 'usb_sim_reader', 'SER-fixed', '1-3', '', '{}', 100, 100);
		INSERT INTO pcsc_imei_leases (device_id, imei, mode, updated_at)
		VALUES ('Reader-fixed', '860000000000012', 'fixed', 100);
		PRAGMA user_version = 27;
	`); err != nil {
		t.Fatal(err)
	}
	if err := raw.Close(); err != nil {
		t.Fatal(err)
	}

	database := openTestStore(t, path)
	pool, err := database.ListPCSCIMEIPool(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(pool) != len(pcscimei.DefaultPool) {
		t.Fatalf("migrated pool has %d values, want %d", len(pool), len(pcscimei.DefaultPool))
	}
	byIMEI := make(map[string]struct{}, len(pool))
	for _, entry := range pool {
		byIMEI[entry.IMEI] = struct{}{}
	}
	for _, value := range pcscimei.DefaultPool {
		if _, ok := byIMEI[value]; !ok {
			t.Fatalf("migrated pool is missing %s", value)
		}
	}
	var remainingLeases int
	if err := database.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM pcsc_imei_leases`).Scan(&remainingLeases); err != nil {
		t.Fatal(err)
	}
	if remainingLeases != 0 {
		t.Fatalf("migration retained %d device IMEI leases", remainingLeases)
	}
}

func TestCardIMEIAllocationIsStableAndUnique(t *testing.T) {
	ctx := context.Background()
	database := openTestStore(t, ":memory:")
	const firstICCID = "8944100000000000001"
	const secondICCID = "8944100000000000002"

	if err := database.UpsertSimCard(ctx, SimCard{ICCID: firstICCID}); err != nil {
		t.Fatal(err)
	}
	first, err := database.SimCard(ctx, firstICCID)
	if err != nil {
		t.Fatal(err)
	}
	if first.IMEI == "" {
		t.Fatal("card creation did not allocate an IMEI")
	}
	if err := database.UpsertSimCard(ctx, SimCard{ICCID: firstICCID}); err != nil {
		t.Fatal(err)
	}
	stable, err := database.SimCard(ctx, firstICCID)
	if err != nil {
		t.Fatal(err)
	}
	if stable.IMEI != first.IMEI {
		t.Fatalf("card IMEI changed from %s to %s", first.IMEI, stable.IMEI)
	}

	err = database.UpsertSimCard(ctx, SimCard{ICCID: secondICCID, IMEI: first.IMEI})
	if !errors.Is(err, ErrPCSCIMEIUnavailable) {
		t.Fatalf("duplicate card IMEI error = %v, want %v", err, ErrPCSCIMEIUnavailable)
	}
}

func TestCardIMEIUpdateCanReleaseAndRebindValue(t *testing.T) {
	ctx := context.Background()
	database := openTestStore(t, ":memory:")
	const firstICCID = "8944100000000000003"
	const secondICCID = "8944100000000000004"
	if err := database.UpsertSimCard(ctx, SimCard{ICCID: firstICCID}); err != nil {
		t.Fatal(err)
	}
	first, err := database.SimCard(ctx, firstICCID)
	if err != nil {
		t.Fatal(err)
	}
	pool, err := database.ListPCSCIMEIPool(ctx)
	if err != nil {
		t.Fatal(err)
	}
	replacement := ""
	for _, entry := range pool {
		if entry.CardICCID == "" && entry.IMEI != first.IMEI {
			replacement = entry.IMEI
			break
		}
	}
	if replacement == "" {
		t.Fatal("no unused replacement IMEI")
	}
	updated := first
	updated.IMEI = replacement
	if err := database.UpdateSimCard(ctx, updated); err != nil {
		t.Fatal(err)
	}
	if err := database.UpsertSimCard(ctx, SimCard{ICCID: secondICCID, IMEI: first.IMEI}); err != nil {
		t.Fatal(err)
	}
	second, err := database.SimCard(ctx, secondICCID)
	if err != nil {
		t.Fatal(err)
	}
	if second.IMEI != first.IMEI {
		t.Fatalf("released IMEI = %s, want %s", second.IMEI, first.IMEI)
	}
}

func TestDeviceUpsertDoesNotCreatePCSCIMEILease(t *testing.T) {
	ctx := context.Background()
	database := openTestStore(t, ":memory:")
	reader := pcscTestDevice("Reader-no-lease", "SER-no-lease")
	if err := database.UpsertDevice(ctx, reader); err != nil {
		t.Fatal(err)
	}
	if _, err := database.PCSCIMEILease(ctx, reader.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("device IMEI lease = %v, want %v", err, ErrNotFound)
	}
}

func TestPCSCIMEIValidationRequiresFifteenDigits(t *testing.T) {
	database := openTestStore(t, ":memory:")
	_, err := database.AddPCSCIMEIPool(context.Background(), "123")
	if !errors.Is(err, pcscimei.ErrInvalidIMEI) {
		t.Fatalf("invalid IMEI error = %v, want %v", err, pcscimei.ErrInvalidIMEI)
	}
}
