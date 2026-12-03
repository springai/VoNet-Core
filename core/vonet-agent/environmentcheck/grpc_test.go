package environmentcheck

import (
	"crypto/x509"
	"errors"
	"strings"
	"testing"
)

func TestClassifyNetworkError(t *testing.T) {
	tests := []struct {
		err     error
		problem string
	}{
		{errors.New("lookup vonet.example: no such host"), "DNS 解析失败"},
		{errors.New("dial tcp 192.0.2.1:17577: connection refused"), "目标端口拒绝连接"},
		{errors.New("dial tcp: i/o timeout"), "连接超时"},
		{x509.UnknownAuthorityError{}, "证书颁发机构不受信任"},
	}
	for _, test := range tests {
		problem, fix := classifyNetworkError(test.err)
		if problem != test.problem || strings.TrimSpace(fix) == "" {
			t.Fatalf("classify(%v) = %q, %q", test.err, problem, fix)
		}
	}
}

func TestGRPCAuthorityNormalizesResolverPrefix(t *testing.T) {
	if got := grpcAuthority("passthrough:///vonet.example:17577"); got != "vonet.example:17577" {
		t.Fatalf("authority = %q", got)
	}
	if got := grpcAuthority("dns:///192.0.2.1:17577"); got != "192.0.2.1:17577" {
		t.Fatalf("authority = %q", got)
	}
}

func TestSummarizeReportsFailuresAndWarnings(t *testing.T) {
	overall, summary := summarize([]Check{
		{Status: StatusPass},
		{Status: StatusWarning},
		{Status: StatusFailure},
		{Status: StatusSkipped},
	})
	if overall != StatusFailure || !strings.Contains(summary, "通过 1") || !strings.Contains(summary, "失败 1") {
		t.Fatalf("summarize = %q, %q", overall, summary)
	}
}
