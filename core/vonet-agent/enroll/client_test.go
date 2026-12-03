package enroll

import (
	"context"
	"crypto/sha256"
	"crypto/x509"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/springai/VoNet-Core/core/vonet-agent/agentconfig"
)

func TestEnrollUsesImplicitAgentEndpointAndPersistsCredentials(t *testing.T) {
	var gotPath string
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.Path
		var request Request
		if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
			t.Error(err)
		}
		if request.CommunicationKey != "test-key" || request.CSRPEM == "" {
			t.Errorf("enrollment request = %#v", request)
		}
		_ = json.NewEncoder(w).Encode(Response{
			AgentID:        "agent-1",
			CertificatePEM: "certificate-pem",
			CAPEM:          "ca-pem",
			GRPCTarget:     "grpc.example.test:443",
		})
	}))
	defer server.Close()
	store, err := agentconfig.Open(filepath.Join(t.TempDir(), "config.enc"), filepath.Join(t.TempDir(), "master.key"))
	if err != nil {
		t.Fatal(err)
	}
	if err := store.Save(agentconfig.Config{}); err != nil {
		t.Fatal(err)
	}
	client := Client{HTTPClient: server.Client(), Hostname: "agent-host"}
	result, err := client.Enroll(context.Background(), store, server.URL, "test-key")
	if err != nil {
		t.Fatal(err)
	}
	if gotPath != "/agent/enroll" {
		t.Fatalf("enroll path = %q, want /agent/enroll", gotPath)
	}
	if result.AgentID != "agent-1" {
		t.Fatalf("enrollment result = %#v", result)
	}
	config, err := store.Load()
	if err != nil {
		t.Fatal(err)
	}
	if config.AgentID != "agent-1" || config.ClientCertificatePEM != "certificate-pem" ||
		config.ClientPrivateKeyPEM == "" || config.VoNetCAPEM != "ca-pem" ||
		config.GRPCTarget != "grpc.example.test:443" || config.CommunicationKey != "" {
		t.Fatalf("persisted enrollment config = %#v", config)
	}
}

func TestEnrollmentHTTPClientPinsServerCertificate(t *testing.T) {
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	}))
	defer server.Close()
	digest := sha256.Sum256(server.Certificate().Raw)
	fingerprint := hex.EncodeToString(digest[:])
	client, err := enrollmentHTTPClient(fingerprint)
	if err != nil {
		t.Fatal(err)
	}
	response, err := client.Get(server.URL)
	if err != nil {
		t.Fatal(err)
	}
	response.Body.Close()
	client, err = enrollmentHTTPClient(strings.Repeat("0", 64))
	if err != nil {
		t.Fatal(err)
	}
	if response, err := client.Get(server.URL); err == nil {
		response.Body.Close()
		t.Fatal("wrong server certificate fingerprint was accepted")
	}
}

func TestGenerateCSRReturnsPrivateKeyThenCSR(t *testing.T) {
	keyPEM, csrPEM, err := generateCSR("agent-host")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(keyPEM, "PRIVATE KEY") || !strings.Contains(csrPEM, "CERTIFICATE REQUEST") {
		t.Fatalf("unexpected PEM order: key=%q csr=%q", keyPEM, csrPEM)
	}
	block, _ := pem.Decode([]byte(csrPEM))
	if block == nil || block.Type != "CERTIFICATE REQUEST" {
		t.Fatalf("CSR PEM block = %#v", block)
	}
	if _, err := x509.ParseCertificateRequest(block.Bytes); err != nil {
		t.Fatal(err)
	}
}
