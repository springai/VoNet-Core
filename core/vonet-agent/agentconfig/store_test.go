package agentconfig

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"
)

func TestStoreEncryptsAndRoundTripsConfiguration(t *testing.T) {
	root := t.TempDir()
	store, err := Open(filepath.Join(root, "config.enc"), filepath.Join(root, "secrets", "master.key"))
	if err != nil {
		t.Fatal(err)
	}
	want := Config{
		AgentID:          "agent-1",
		VoNetURL:         "https://vonet.example.test",
		CommunicationKey: "secret-key",
		PasswordHash:     "argon2id-hash",
		SessionSecret:    bytes.Repeat([]byte{0x42}, 32),
	}
	if err := store.Save(want); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(filepath.Join(root, "config.enc"))
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(raw, []byte(want.CommunicationKey)) || bytes.Contains(raw, []byte(want.VoNetURL)) {
		t.Fatal("sensitive configuration was stored in plaintext")
	}
	got, err := store.Load()
	if err != nil {
		t.Fatal(err)
	}
	if got.AgentID != want.AgentID || got.VoNetURL != want.VoNetURL ||
		got.CommunicationKey != want.CommunicationKey || got.PasswordHash != want.PasswordHash ||
		!bytes.Equal(got.SessionSecret, want.SessionSecret) {
		t.Fatalf("round-trip config = %#v", got)
	}
}
