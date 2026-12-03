package agentconfig

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"time"
)

const (
	configVersion = 1
	aadText       = "vonet-agent-config-v1"
)

type Config struct {
	Version              int    `json:"version"`
	AgentID              string `json:"agent_id"`
	VoNetURL             string `json:"vonet_url"`
	CommunicationKey     string `json:"communication_key"`
	ClientCertificatePEM string `json:"client_certificate_pem,omitempty"`
	ClientPrivateKeyPEM  string `json:"client_private_key_pem,omitempty"`
	VoNetCAPEM           string `json:"vonet_ca_pem,omitempty"`
	VoNetServerPEM       string `json:"vonet_server_pem,omitempty"`
	ServerFingerprint    string `json:"server_fingerprint,omitempty"`
	GRPCTarget           string `json:"grpc_target,omitempty"`
	PasswordHash         string `json:"password_hash"`
	MustChangePassword   bool   `json:"must_change_password,omitempty"`
	SessionSecret        []byte `json:"session_secret"`
	UpdatedAt            int64  `json:"updated_at"`
}

type Store struct {
	mu        sync.RWMutex
	path      string
	masterKey []byte
}

func Open(path, masterKeyPath string) (*Store, error) {
	key, err := loadOrCreateMasterKey(masterKeyPath)
	if err != nil {
		return nil, err
	}
	return &Store{path: path, masterKey: key}, nil
}

func (store *Store) Load() (Config, error) {
	store.mu.RLock()
	defer store.mu.RUnlock()
	encrypted, err := os.ReadFile(store.path)
	if errors.Is(err, os.ErrNotExist) {
		return Config{}, os.ErrNotExist
	}
	if err != nil {
		return Config{}, fmt.Errorf("read agent config: %w", err)
	}
	plaintext, err := open(store.masterKey, encrypted)
	if err != nil {
		return Config{}, fmt.Errorf("decrypt agent config: %w", err)
	}
	var config Config
	if err := json.Unmarshal(plaintext, &config); err != nil {
		return Config{}, fmt.Errorf("decode agent config: %w", err)
	}
	if config.Version != configVersion {
		return Config{}, fmt.Errorf("unsupported agent config version %d", config.Version)
	}
	return config, nil
}

func (store *Store) Save(config Config) error {
	store.mu.Lock()
	defer store.mu.Unlock()
	config.Version = configVersion
	config.UpdatedAt = time.Now().Unix()
	plaintext, err := json.Marshal(config)
	if err != nil {
		return fmt.Errorf("encode agent config: %w", err)
	}
	encrypted, err := seal(store.masterKey, plaintext)
	if err != nil {
		return fmt.Errorf("encrypt agent config: %w", err)
	}
	if err := os.MkdirAll(filepath.Dir(store.path), 0o700); err != nil {
		return fmt.Errorf("create agent config directory: %w", err)
	}
	temp, err := os.CreateTemp(filepath.Dir(store.path), ".config-*")
	if err != nil {
		return fmt.Errorf("create temporary agent config: %w", err)
	}
	tempName := temp.Name()
	defer os.Remove(tempName)
	if err := temp.Chmod(0o600); err != nil {
		_ = temp.Close()
		return fmt.Errorf("protect temporary agent config: %w", err)
	}
	if _, err := temp.Write(encrypted); err != nil {
		_ = temp.Close()
		return fmt.Errorf("write temporary agent config: %w", err)
	}
	if err := temp.Sync(); err != nil {
		_ = temp.Close()
		return fmt.Errorf("sync temporary agent config: %w", err)
	}
	if err := temp.Close(); err != nil {
		return fmt.Errorf("close temporary agent config: %w", err)
	}
	if err := os.Rename(tempName, store.path); err != nil {
		return fmt.Errorf("replace agent config: %w", err)
	}
	return nil
}

func loadOrCreateMasterKey(path string) ([]byte, error) {
	key, err := os.ReadFile(path)
	if err == nil {
		if len(key) != 32 {
			return nil, errors.New("agent master key must contain exactly 32 bytes")
		}
		return key, nil
	}
	if !errors.Is(err, os.ErrNotExist) {
		return nil, fmt.Errorf("read agent master key: %w", err)
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return nil, fmt.Errorf("create agent key directory: %w", err)
	}
	key = make([]byte, 32)
	if _, err := rand.Read(key); err != nil {
		return nil, fmt.Errorf("generate agent master key: %w", err)
	}
	temp, err := os.CreateTemp(filepath.Dir(path), ".master-*")
	if err != nil {
		return nil, fmt.Errorf("create temporary agent master key: %w", err)
	}
	tempName := temp.Name()
	defer os.Remove(tempName)
	if err := temp.Chmod(0o600); err != nil {
		_ = temp.Close()
		return nil, fmt.Errorf("protect temporary agent master key: %w", err)
	}
	if _, err := temp.Write(key); err != nil {
		_ = temp.Close()
		return nil, fmt.Errorf("write temporary agent master key: %w", err)
	}
	if err := temp.Sync(); err != nil {
		_ = temp.Close()
		return nil, fmt.Errorf("sync temporary agent master key: %w", err)
	}
	if err := temp.Close(); err != nil {
		return nil, fmt.Errorf("close temporary agent master key: %w", err)
	}
	if err := os.Rename(tempName, path); err != nil {
		return nil, fmt.Errorf("install agent master key: %w", err)
	}
	return key, nil
}

func seal(key, plaintext []byte) ([]byte, error) {
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	nonce := make([]byte, gcm.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		return nil, err
	}
	return gcm.Seal(nonce, nonce, plaintext, []byte(aadText)), nil
}

func open(key, encrypted []byte) ([]byte, error) {
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	if len(encrypted) < gcm.NonceSize() {
		return nil, errors.New("encrypted agent config is truncated")
	}
	nonce, ciphertext := encrypted[:gcm.NonceSize()], encrypted[gcm.NonceSize():]
	return gcm.Open(nil, nonce, ciphertext, []byte(aadText))
}
