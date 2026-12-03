package environmentcheck

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"net"
	"net/url"
	"strings"
	"time"

	"github.com/springai/VoNet-Core/core/vonet-agent/agentconfig"
	"github.com/springai/VoNet-Core/core/vonet-agent/enroll"
	"google.golang.org/grpc"
	"google.golang.org/grpc/connectivity"
	"google.golang.org/grpc/credentials"
)

func (service *Service) checkEnrollment(config agentconfig.Config, configErr error) []Check {
	configCheck := Check{ID: "grpc.enrollment", Category: "gRPC", Name: "入网配置"}
	if configErr != nil {
		configCheck.Status = StatusFailure
		configCheck.Summary = "无法读取 Agent 配置"
		configCheck.Details = configErr.Error()
		configCheck.Fix = "确认 agent-config.enc 和 secrets/master.key 存在、可读且属于同一 Agent"
		return []Check{configCheck}
	}
	if strings.TrimSpace(config.VoNetURL) == "" || strings.TrimSpace(config.GRPCTarget) == "" ||
		strings.TrimSpace(config.AgentID) == "" || strings.TrimSpace(config.ClientCertificatePEM) == "" {
		configCheck.Status = StatusFailure
		configCheck.Summary = "Agent 尚未完成 VoNet 入网"
		configCheck.Fix = "在本地面板填写 VoNet HTTPS 地址和一次性通信密钥，完成入网"
		return []Check{configCheck}
	}
	if err := validHTTPS(config.VoNetURL); err != nil {
		configCheck.Status = StatusFailure
		configCheck.Summary = "VoNet URL 格式无效"
		configCheck.Details = err.Error()
		configCheck.Fix = "填写完整 HTTPS 地址，例如 https://vonet.example.com:17575"
		return []Check{configCheck}
	}
	configCheck.Status = StatusPass
	configCheck.Summary = "Agent ID、VoNet 地址和 gRPC 目标已配置"
	configCheck.Details = fmt.Sprintf("agent_id=%s target=%s vonet_url=%s", config.AgentID, config.GRPCTarget, config.VoNetURL)

	certificateCheck := Check{ID: "grpc.certificate", Category: "gRPC", Name: "客户端证书"}
	pair, err := tls.X509KeyPair([]byte(config.ClientCertificatePEM), []byte(config.ClientPrivateKeyPEM))
	if err != nil {
		certificateCheck.Status = StatusFailure
		certificateCheck.Summary = "客户端证书或私钥无效"
		certificateCheck.Details = err.Error()
		certificateCheck.Fix = "使用新通信密钥重新入网，不要手工修改证书或私钥"
		return []Check{configCheck, certificateCheck}
	}
	if len(pair.Certificate) == 0 {
		certificateCheck.Status = StatusFailure
		certificateCheck.Summary = "客户端证书为空"
		certificateCheck.Fix = "使用新通信密钥重新入网"
		return []Check{configCheck, certificateCheck}
	}
	certificate, err := x509.ParseCertificate(pair.Certificate[0])
	if err != nil {
		certificateCheck.Status = StatusFailure
		certificateCheck.Summary = "客户端证书解析失败"
		certificateCheck.Details = err.Error()
		certificateCheck.Fix = "使用新通信密钥重新入网"
		return []Check{configCheck, certificateCheck}
	}
	now := time.Now()
	if now.Before(certificate.NotBefore) || now.After(certificate.NotAfter) {
		certificateCheck.Status = StatusFailure
		certificateCheck.Summary = "客户端证书已过期或尚未生效"
		certificateCheck.Details = certificateValidity(certificate)
		certificateCheck.Fix = "触发证书续期或使用新通信密钥重新入网"
		return []Check{configCheck, certificateCheck}
	}
	clientAuth := len(certificate.ExtKeyUsage) == 0
	for _, usage := range certificate.ExtKeyUsage {
		if usage == x509.ExtKeyUsageClientAuth || usage == x509.ExtKeyUsageAny {
			clientAuth = true
			break
		}
	}
	if !clientAuth {
		certificateCheck.Status = StatusFailure
		certificateCheck.Summary = "证书不支持 TLS 客户端认证"
		certificateCheck.Details = certificateValidity(certificate)
		certificateCheck.Fix = "重新入网以获取绑定 Agent ID 的客户端证书"
		return []Check{configCheck, certificateCheck}
	}
	certificateCheck.Status = StatusPass
	certificateCheck.Summary = "证书密钥匹配且在有效期内"
	certificateCheck.Details = fmt.Sprintf("subject=%q serial=%s %s", certificate.Subject.String(), certificate.SerialNumber.String(), certificateValidity(certificate))

	tlsCheck := Check{ID: "grpc.tls_material", Category: "gRPC", Name: "服务端证书信任"}
	if _, err := enroll.TLSConfig(config); err != nil {
		tlsCheck.Status = StatusFailure
		tlsCheck.Summary = "VoNet 服务端证书或 CA 配置无效"
		tlsCheck.Details = err.Error()
		tlsCheck.Fix = "重新入网获取服务端证书；检查 VoNet 证书是否被替换"
	} else {
		tlsCheck.Status = StatusPass
		tlsCheck.Summary = "服务端证书/CA 可用于 TLS 校验"
		if fingerprint := normalizeFingerprint(service.serverFingerprint); fingerprint != "" {
			tlsCheck.Details = "enrollment fingerprint configured; active gRPC uses the enrolled server certificate pin"
		}
	}
	return []Check{configCheck, certificateCheck, tlsCheck}
}

func (service *Service) checkGRPC(ctx context.Context, config agentconfig.Config, configErr error) []Check {
	if configErr != nil || strings.TrimSpace(config.GRPCTarget) == "" || strings.TrimSpace(config.ClientCertificatePEM) == "" {
		return []Check{{
			ID: "grpc.active_probe", Category: "gRPC", Name: "gRPC 主动探测",
			Status: StatusSkipped, Summary: "缺少有效入网配置，无法执行",
		}}
	}
	authority := grpcAuthority(config.GRPCTarget)
	host, _, err := net.SplitHostPort(authority)
	if err != nil {
		return []Check{{
			ID: "grpc.target", Category: "gRPC", Name: "gRPC 地址",
			Status: StatusFailure, Summary: "gRPC 目标不是 host:port",
			Details: config.GRPCTarget + ": " + err.Error(),
			Fix:     "检查入网响应的 gRPC target，或重新入网",
		}}
	}
	targetCheck := Check{ID: "grpc.target", Category: "gRPC", Name: "gRPC 地址", Status: StatusPass,
		Summary: "gRPC 目标格式有效", Details: authority}
	checks := []Check{targetCheck}

	dnsCheck := Check{ID: "grpc.dns", Category: "gRPC", Name: "DNS 解析"}
	resolver := &net.Resolver{}
	addresses, err := resolver.LookupIPAddr(ctx, host)
	if err != nil {
		problem, fix := classifyNetworkError(err)
		dnsCheck.Status = StatusFailure
		dnsCheck.Summary = problem
		dnsCheck.Details = err.Error()
		dnsCheck.Fix = fix
		checks = append(checks, dnsCheck)
		return checks
	}
	dnsCheck.Status = StatusPass
	dnsCheck.Summary = fmt.Sprintf("解析到 %d 个地址", len(addresses))
	dnsCheck.Details = formatIPAddresses(addresses)
	checks = append(checks, dnsCheck)

	tcpCheck := Check{ID: "grpc.tcp", Category: "gRPC", Name: "TCP 连通性"}
	dialer := &net.Dialer{Timeout: 5 * time.Second}
	connection, err := dialer.DialContext(ctx, "tcp", authority)
	if err != nil {
		problem, fix := classifyNetworkError(err)
		tcpCheck.Status = StatusFailure
		tcpCheck.Summary = problem
		tcpCheck.Details = err.Error()
		tcpCheck.Fix = fix
		checks = append(checks, tcpCheck)
		return checks
	}
	_ = connection.Close()
	tcpCheck.Status = StatusPass
	tcpCheck.Summary = "TCP 端口可连接"
	tcpCheck.Details = authority
	checks = append(checks, tcpCheck)

	tlsConfig, err := enroll.TLSConfig(config)
	if err != nil {
		problem, fix := classifyNetworkError(err)
		checks = append(checks, Check{ID: "grpc.tls", Category: "gRPC", Name: "TLS/mTLS 握手",
			Status: StatusFailure, Summary: problem, Details: err.Error(), Fix: fix})
		return checks
	}
	tlsConfig = tlsConfig.Clone()
	tlsConfig.ServerName = host
	tlsCheck := Check{ID: "grpc.tls", Category: "gRPC", Name: "TLS/mTLS 握手"}
	tlsDialer := &tls.Dialer{NetDialer: dialer, Config: tlsConfig}
	tlsConnection, err := tlsDialer.DialContext(ctx, "tcp", authority)
	if err != nil {
		problem, fix := classifyNetworkError(err)
		tlsCheck.Status = StatusFailure
		tlsCheck.Summary = problem
		tlsCheck.Details = err.Error()
		tlsCheck.Fix = fix
		checks = append(checks, tlsCheck)
		return checks
	}
	if tlsConn, ok := tlsConnection.(*tls.Conn); ok {
		state := tlsConn.ConnectionState()
		if len(state.PeerCertificates) > 0 {
			serverCertificate := state.PeerCertificates[0]
			tlsCheck.Details = fmt.Sprintf("tls=%s server=%q %s", tlsVersionName(state.Version), serverCertificate.Subject.String(), certificateValidity(serverCertificate))
		}
	}
	_ = tlsConnection.Close()
	tlsCheck.Status = StatusPass
	tlsCheck.Summary = "TLS/mTLS 握手成功"
	checks = append(checks, tlsCheck)

	channelCheck := Check{ID: "grpc.channel", Category: "gRPC", Name: "gRPC 通道"}
	grpcConnection, err := grpc.NewClient(
		authority,
		grpc.WithTransportCredentials(credentials.NewTLS(tlsConfig)),
		grpc.WithDefaultCallOptions(grpc.MaxCallRecvMsgSize(8<<20), grpc.MaxCallSendMsgSize(8<<20)),
	)
	if err != nil {
		channelCheck.Status = StatusFailure
		channelCheck.Summary = "创建 gRPC 客户端失败"
		channelCheck.Details = err.Error()
		channelCheck.Fix = "检查 Agent 二进制、DNS 目标格式和 TLS 配置"
		checks = append(checks, channelCheck)
		return checks
	}
	defer grpcConnection.Close()
	grpcConnection.Connect()
	probeContext, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	state := grpcConnection.GetState()
	for state != connectivity.Ready {
		if state == connectivity.Shutdown {
			break
		}
		if !grpcConnection.WaitForStateChange(probeContext, state) {
			break
		}
		state = grpcConnection.GetState()
	}
	if state != connectivity.Ready {
		channelCheck.Status = StatusFailure
		channelCheck.Summary = "gRPC 通道未能进入 Ready"
		channelCheck.Details = "last_state=" + state.String()
		channelCheck.Fix = "参考 TLS/mTLS 结果；检查 VoNet gRPC 端口 17577、防火墙和客户端证书是否被撤销"
	} else {
		channelCheck.Status = StatusPass
		channelCheck.Summary = "gRPC 通道 Ready"
		channelCheck.Details = "transport and HTTP/2 handshake completed"
	}
	checks = append(checks, channelCheck)
	return checks
}

func classifyNetworkError(err error) (string, string) {
	if err == nil {
		return "网络连接成功", ""
	}
	message := strings.ToLower(err.Error())
	var certificateInvalid x509.CertificateInvalidError
	var hostnameError x509.HostnameError
	var unknownAuthority x509.UnknownAuthorityError
	switch {
	case errors.As(err, &certificateInvalid):
		return "服务端或客户端证书无效", "校准系统时间，检查证书有效期和证书链"
	case errors.As(err, &hostnameError):
		return "证书主机名不匹配", "让 VoNet 证书包含 gRPC 目标主机名/IP，或修正 GRPCTarget"
	case errors.As(err, &unknownAuthority):
		return "证书颁发机构不受信任", "重新入网获取 VoNet 服务端证书/CA，确认服务端证书未被替换"
	case strings.Contains(message, "no such host") || strings.Contains(message, "lookup"):
		return "DNS 解析失败", "检查 DNS 服务器、主机名拼写和本地解析文件"
	case strings.Contains(message, "connection refused"):
		return "目标端口拒绝连接", "确认 VoNet gRPC 端口 17577 已监听，检查防火墙和端口映射"
	case strings.Contains(message, "i/o timeout") || strings.Contains(message, "deadline exceeded") || strings.Contains(message, "timed out"):
		return "连接超时", "检查路由、防火墙、NAT 和 VoNet 主机是否在线"
	case strings.Contains(message, "network is unreachable") || strings.Contains(message, "no route to host"):
		return "网络不可达", "检查默认路由、VPN/代理和目标地址"
	case strings.Contains(message, "certificate has expired") || strings.Contains(message, "not yet valid"):
		return "证书已过期或尚未生效", "校准系统时间并续期 VoNet 或 Agent 证书"
	case strings.Contains(message, "bad certificate") || strings.Contains(message, "certificate required") ||
		strings.Contains(message, "unknown certificate") || strings.Contains(message, "certificate signed by unknown"):
		return "mTLS 证书被拒绝", "确认 Agent 证书未过期、未被撤销且 Agent ID 未换发密钥；必要时重新入网"
	case strings.Contains(message, "tls"):
		return "TLS 握手失败", "检查服务端证书、Agent 客户端证书、CA 和 TLS 版本"
	default:
		return "网络连接失败", "检查 VoNet 主机、端口 17577、防火墙和 Agent 日志"
	}
}

func grpcAuthority(target string) string {
	target = strings.TrimSpace(target)
	for _, prefix := range []string{"passthrough:///", "dns:///"} {
		target = strings.TrimPrefix(target, prefix)
	}
	return target
}

func certificateValidity(certificate *x509.Certificate) string {
	return fmt.Sprintf("not_before=%s not_after=%s", certificate.NotBefore.UTC().Format(time.RFC3339), certificate.NotAfter.UTC().Format(time.RFC3339))
}

func tlsVersionName(version uint16) string {
	switch version {
	case tls.VersionTLS13:
		return "TLS1.3"
	case tls.VersionTLS12:
		return "TLS1.2"
	default:
		return fmt.Sprintf("0x%04x", version)
	}
}

func formatIPAddresses(values []net.IPAddr) string {
	result := make([]string, 0, len(values))
	for _, value := range values {
		result = append(result, value.IP.String())
	}
	return displayList(result)
}

func validHTTPS(value string) error {
	parsed, err := url.ParseRequestURI(strings.TrimSpace(value))
	if err != nil || parsed.Scheme != "https" || parsed.Host == "" {
		return errors.New("VoNet URL must be an HTTPS URL")
	}
	return nil
}
