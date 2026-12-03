package enroll

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"

	"github.com/springai/VoNet-Core/core/vonet-agent/agentconfig"
)

type Request struct {
	CommunicationKey string   `json:"communication_key"`
	CSRPEM           string   `json:"csr_pem"`
	Hostname         string   `json:"hostname"`
	Capabilities     []string `json:"capabilities"`
	ProtocolVersion  string   `json:"protocol_version"`
	AgentVersion     string   `json:"agent_version"`
}

type Response struct {
	AgentID              string `json:"agent_id"`
	CertificatePEM       string `json:"certificate_pem"`
	CAPEM                string `json:"ca_pem"`
	ServerCertificatePEM string `json:"server_certificate_pem"`
	GRPCTarget           string `json:"grpc_target"`
	ProtocolVersion      string `json:"protocol_version"`
}

type Client struct {
	HTTPClient        *http.Client
	Hostname          string
	Capabilities      []string
	AgentVersion      string
	ServerFingerprint string
}

func (client Client) Enroll(ctx context.Context, store *agentconfig.Store, vonetURL, communicationKey string) (Response, error) {
	if strings.TrimSpace(vonetURL) == "" || strings.TrimSpace(communicationKey) == "" {
		return Response{}, errors.New("VoNet address and communication key are required")
	}
	keyPEM, csrPEM, err := generateCSR(client.Hostname)
	if err != nil {
		return Response{}, err
	}
	payload := Request{
		CommunicationKey: communicationKey,
		CSRPEM:           csrPEM,
		Hostname:         client.Hostname,
		Capabilities:     append([]string(nil), client.Capabilities...),
		ProtocolVersion:  "agent.v1",
		AgentVersion:     client.AgentVersion,
	}
	body, err := json.Marshal(payload)
	if err != nil {
		return Response{}, fmt.Errorf("encode enrollment request: %w", err)
	}
	endpoint, err := enrollEndpoint(vonetURL)
	if err != nil {
		return Response{}, err
	}
	httpClient := client.HTTPClient
	if httpClient == nil {
		httpClient, err = enrollmentHTTPClient(client.ServerFingerprint)
		if err != nil {
			return Response{}, err
		}
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(body))
	if err != nil {
		return Response{}, fmt.Errorf("create enrollment request: %w", err)
	}
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("Accept", "application/json")
	response, err := httpClient.Do(request)
	if err != nil {
		return Response{}, fmt.Errorf("request VoNet enrollment: %w", err)
	}
	defer response.Body.Close()
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		message, _ := io.ReadAll(io.LimitReader(response.Body, 4096))
		return Response{}, fmt.Errorf("VoNet enrollment failed with HTTP %d: %s", response.StatusCode, strings.TrimSpace(string(message)))
	}
	result, err := decodeResponse(io.LimitReader(response.Body, 1<<20))
	if err != nil {
		return Response{}, fmt.Errorf("decode enrollment response: %w", err)
	}
	if strings.TrimSpace(result.AgentID) == "" || strings.TrimSpace(result.CertificatePEM) == "" {
		return Response{}, errors.New("enrollment response is missing agent ID or certificate")
	}
	if err := saveEnrollment(store, result, keyPEM, vonetURL, true); err != nil {
		return Response{}, err
	}
	return result, nil
}

func enrollmentHTTPClient(fingerprint string) (*http.Client, error) {
	client := &http.Client{Timeout: 20 * time.Second}
	fingerprint = normalizeFingerprint(fingerprint)
	if fingerprint == "" {
		return client, nil
	}
	expected, err := hex.DecodeString(fingerprint)
	if err != nil {
		return nil, errors.New("VoNet server certificate fingerprint must be hexadecimal SHA-256")
	}
	client.Transport = &http.Transport{TLSClientConfig: &tls.Config{
		MinVersion:         tls.VersionTLS12,
		InsecureSkipVerify: fingerprint != "", // Replaced by exact SHA-256 pin below.
		VerifyConnection: func(state tls.ConnectionState) error {
			if len(state.PeerCertificates) == 0 {
				return errors.New("VoNet server certificate is missing")
			}
			certificate := state.PeerCertificates[0]
			now := time.Now()
			if now.Before(certificate.NotBefore) || now.After(certificate.NotAfter) {
				return errors.New("VoNet server certificate is expired or not yet valid")
			}
			if len(certificate.ExtKeyUsage) > 0 {
				serverAuth := false
				for _, usage := range certificate.ExtKeyUsage {
					if usage == x509.ExtKeyUsageServerAuth || usage == x509.ExtKeyUsageAny {
						serverAuth = true
						break
					}
				}
				if !serverAuth {
					return errors.New("VoNet server certificate is not valid for TLS server authentication")
				}
			}
			if state.ServerName != "" {
				if err := certificate.VerifyHostname(state.ServerName); err != nil {
					return fmt.Errorf("VoNet server certificate hostname mismatch: %w", err)
				}
			}
			digest := sha256.Sum256(certificate.Raw)
			if subtle.ConstantTimeCompare(digest[:], expected) != 1 {
				return errors.New("VoNet server certificate fingerprint mismatch")
			}
			return nil
		},
	}}
	return client, nil
}

func normalizeFingerprint(value string) string {
	value = strings.ToLower(strings.TrimSpace(value))
	value = strings.ReplaceAll(value, ":", "")
	value = strings.ReplaceAll(value, " ", "")
	return value
}

func (client Client) Renew(ctx context.Context, store *agentconfig.Store) (Response, error) {
	config, err := store.Load()
	if err != nil {
		return Response{}, err
	}
	keyPEM, csrPEM, err := generateCSR(client.Hostname)
	if err != nil {
		return Response{}, err
	}
	tlsConfig, err := agentconfigTLS(config)
	if err != nil {
		return Response{}, err
	}
	body, err := json.Marshal(map[string]string{"csr_pem": csrPEM})
	if err != nil {
		return Response{}, err
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, strings.TrimRight(config.VoNetURL, "/")+"/agent/renew", bytes.NewReader(body))
	if err != nil {
		return Response{}, err
	}
	request.Header.Set("Content-Type", "application/json")
	httpClient := client.HTTPClient
	if httpClient == nil {
		httpClient = &http.Client{
			Timeout:   20 * time.Second,
			Transport: &http.Transport{TLSClientConfig: tlsConfig},
		}
	}
	response, err := httpClient.Do(request)
	if err != nil {
		return Response{}, err
	}
	defer response.Body.Close()
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		message, _ := io.ReadAll(io.LimitReader(response.Body, 4096))
		return Response{}, fmt.Errorf("VoNet certificate renewal failed with HTTP %d: %s", response.StatusCode, strings.TrimSpace(string(message)))
	}
	result, err := decodeResponse(io.LimitReader(response.Body, 1<<20))
	if err != nil {
		return Response{}, err
	}
	if err := saveEnrollment(store, result, keyPEM, config.VoNetURL, false); err != nil {
		return Response{}, err
	}
	return result, nil
}

func decodeResponse(reader io.Reader) (Response, error) {
	raw, err := io.ReadAll(reader)
	if err != nil {
		return Response{}, err
	}
	var envelope struct {
		Data json.RawMessage `json:"data"`
	}
	if err := json.Unmarshal(raw, &envelope); err == nil && len(envelope.Data) > 0 {
		var result Response
		if err := json.Unmarshal(envelope.Data, &result); err != nil {
			return Response{}, err
		}
		return result, nil
	}
	var result Response
	if err := json.Unmarshal(raw, &result); err != nil {
		return Response{}, err
	}
	return result, nil
}

func saveEnrollment(store *agentconfig.Store, result Response, keyPEM, vonetURL string, consumeKey bool) error {
	config, err := store.Load()
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	config.AgentID = result.AgentID
	config.VoNetURL = strings.TrimRight(vonetURL, "/")
	if consumeKey {
		config.CommunicationKey = ""
	}
	config.ClientCertificatePEM = result.CertificatePEM
	config.ClientPrivateKeyPEM = keyPEM
	config.VoNetCAPEM = result.CAPEM
	config.VoNetServerPEM = result.ServerCertificatePEM
	config.GRPCTarget = result.GRPCTarget
	if err := store.Save(config); err != nil {
		return fmt.Errorf("save enrolled agent credentials: %w", err)
	}
	return nil
}

func agentconfigTLS(config agentconfig.Config) (*tls.Config, error) {
	certificate, err := tls.X509KeyPair([]byte(config.ClientCertificatePEM), []byte(config.ClientPrivateKeyPEM))
	if err != nil {
		return nil, err
	}
	pool := x509.NewCertPool()
	if strings.TrimSpace(config.VoNetServerPEM) != "" {
		if !pool.AppendCertsFromPEM([]byte(config.VoNetServerPEM)) {
			return nil, errors.New("VoNet server certificate is invalid")
		}
	} else if strings.TrimSpace(config.VoNetCAPEM) != "" {
		if !pool.AppendCertsFromPEM([]byte(config.VoNetCAPEM)) {
			return nil, errors.New("VoNet CA certificate is invalid")
		}
	} else {
		return nil, errors.New("VoNet server certificate is required for pinning")
	}
	return &tls.Config{MinVersion: tls.VersionTLS12, Certificates: []tls.Certificate{certificate}, RootCAs: pool}, nil
}

func enrollEndpoint(vonetURL string) (string, error) {
	parsed, err := url.ParseRequestURI(strings.TrimSpace(vonetURL))
	if err != nil || parsed.Scheme != "https" || parsed.Host == "" {
		return "", errors.New("VoNet address must be an HTTPS URL")
	}
	return strings.TrimRight(parsed.String(), "/") + "/agent/enroll", nil
}

func generateCSR(hostname string) (keyPEM, csrPEM string, err error) {
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return "", "", fmt.Errorf("generate enrollment key: %w", err)
	}
	csrDER, err := x509.CreateCertificateRequest(rand.Reader, &x509.CertificateRequest{
		Subject:  pkix.Name{CommonName: strings.TrimSpace(hostname)},
		DNSNames: dnsNames(hostname),
	}, key)
	if err != nil {
		return "", "", fmt.Errorf("create enrollment CSR: %w", err)
	}
	keyDER, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		return "", "", fmt.Errorf("marshal enrollment key: %w", err)
	}
	return string(pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: keyDER})),
		string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE REQUEST", Bytes: csrDER})), nil
}

func dnsNames(hostname string) []string {
	hostname = strings.TrimSpace(hostname)
	if hostname == "" {
		return nil
	}
	return []string{hostname}
}

func TLSConfig(config agentconfig.Config) (*tls.Config, error) {
	return agentconfigTLS(config)
}
