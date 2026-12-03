package localauth

import (
	"crypto/rand"
	"crypto/subtle"
	"encoding/base64"
	"fmt"
	"strings"

	"golang.org/x/crypto/argon2"
)

const (
	AdminUsername = "admin"
	argonTime     = 3
	argonMemory   = 64 * 1024
	argonThreads  = 4
	argonKeySize  = 32
	saltSize      = 16
)

func HashPassword(password string) (string, error) {
	return hashPassword(password, 8)
}

// HashInitialPassword supports only the documented first-run admin/admin
// bootstrap. The panel forces this password to change before configuration.
func HashInitialPassword(password string) (string, error) {
	return hashPassword(password, 4)
}

func hashPassword(password string, minimum int) (string, error) {
	if len(password) < minimum {
		return "", fmt.Errorf("password must contain at least %d characters", minimum)
	}
	salt := make([]byte, saltSize)
	if _, err := rand.Read(salt); err != nil {
		return "", fmt.Errorf("generate password salt: %w", err)
	}
	hash := argon2.IDKey([]byte(password), salt, argonTime, argonMemory, argonThreads, argonKeySize)
	return fmt.Sprintf(
		"argon2id$v=19$m=%d,t=%d,p=%d$%s$%s",
		argonMemory,
		argonTime,
		argonThreads,
		base64.RawStdEncoding.EncodeToString(salt),
		base64.RawStdEncoding.EncodeToString(hash),
	), nil
}

func VerifyPassword(encoded, password string) bool {
	parts := strings.Split(encoded, "$")
	if len(parts) != 5 || parts[0] != "argon2id" || parts[1] != "v=19" {
		return false
	}
	params := strings.Split(parts[2], ",")
	if len(params) != 3 {
		return false
	}
	expectedParams := fmt.Sprintf("m=%d,t=%d,p=%d", argonMemory, argonTime, argonThreads)
	if strings.Join(params, ",") != expectedParams {
		return false
	}
	salt, err := base64.RawStdEncoding.DecodeString(parts[3])
	if err != nil {
		return false
	}
	expected, err := base64.RawStdEncoding.DecodeString(parts[4])
	if err != nil {
		return false
	}
	actual := argon2.IDKey([]byte(password), salt, argonTime, argonMemory, argonThreads, argonKeySize)
	return subtle.ConstantTimeCompare(expected, actual) == 1
}
