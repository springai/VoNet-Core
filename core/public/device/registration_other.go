//go:build !linux

package device

import (
	"context"

	"github.com/springai/VoNet-Core/core/public/modem"
)

func readPlatformRegistration(context.Context, modem.Candidate) (platformRegistration, bool) {
	return platformRegistration{}, false
}
