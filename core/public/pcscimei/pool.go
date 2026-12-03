package pcscimei

import (
	"errors"
	"strings"

	"github.com/springai/VoNet-Core/core/public/imei"
)

// DefaultPool contains the synthetic IMEIs available to USB SIM readers.
var DefaultPool = imei.MustValues()

var ErrInvalidIMEI = errors.New("pcscimei: IMEI must contain exactly 15 digits")

func Normalize(value string) string {
	return strings.TrimSpace(value)
}

func Validate(value string) error {
	value = Normalize(value)
	if len(value) != 15 {
		return ErrInvalidIMEI
	}
	for _, digit := range value {
		if digit < '0' || digit > '9' {
			return ErrInvalidIMEI
		}
	}
	return nil
}
