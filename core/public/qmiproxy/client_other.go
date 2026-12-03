//go:build !linux

package qmiproxy

import (
	"context"

	"github.com/iniwex5/quectel-qmi-go/pkg/qmi"

	"github.com/springai/VoNet-Core/core/public/remoteproc"
)

// OpenClient preserves the library's platform-specific transport support.
func OpenClient(ctx context.Context, path string, opts qmi.ClientOptions) (*qmi.Client, error) {
	if _, err := remoteproc.CheckPort(path); err != nil {
		return nil, err
	}
	return qmi.NewClientWithOptions(ctx, path, opts)
}
