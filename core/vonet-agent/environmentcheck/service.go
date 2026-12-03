package environmentcheck

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"time"

	"github.com/springai/VoNet-Core/core/public/device"
	"github.com/springai/VoNet-Core/core/public/pcsc"
	"github.com/springai/VoNet-Core/core/vonet-agent/agentconfig"
	"github.com/springai/VoNet-Core/core/vonet-agent/connector"
)

type ConfigStore interface {
	Load() (agentconfig.Config, error)
}

type CardReaderSource interface {
	Readers(context.Context) ([]pcsc.Reader, error)
}

type DeviceSource interface {
	List() []device.Device
}

type ConnectorStatusSource interface {
	Snapshot() connector.StatusSnapshot
}

type Options struct {
	Store             ConfigStore
	Readers           CardReaderSource
	Devices           DeviceSource
	Connector         ConnectorStatusSource
	DataDir           string
	AgentVersion      string
	ServerFingerprint string
}

type Service struct {
	store             ConfigStore
	readers           CardReaderSource
	devices           DeviceSource
	connector         ConnectorStatusSource
	dataDir           string
	agentVersion      string
	serverFingerprint string
}

func New(options Options) *Service {
	return &Service{
		store:             options.Store,
		readers:           options.Readers,
		devices:           options.Devices,
		connector:         options.Connector,
		dataDir:           strings.TrimSpace(options.DataDir),
		agentVersion:      strings.TrimSpace(options.AgentVersion),
		serverFingerprint: normalizeFingerprint(options.ServerFingerprint),
	}
}

func (service *Service) Run(ctx context.Context) Report {
	started := time.Now()
	checks := make([]Check, 0, 18)
	config, configErr := service.loadConfig()

	checks = append(checks, service.checkHost())
	checks = append(checks, service.checkDataDirectory())
	checks = append(checks, service.checkPCSC(ctx))
	checks = append(checks, service.checkQMI())
	checks = append(checks, service.checkMBIM())
	checks = append(checks, service.checkSerialInterfaces())
	checks = append(checks, service.checkUSB())
	checks = append(checks, service.checkNetworkTools())
	checks = append(checks, service.checkClock())
	checks = append(checks, service.checkEnrollment(config, configErr)...)
	checks = append(checks, service.checkGRPC(ctx, config, configErr)...)
	checks = append(checks, service.checkLiveGRPC())

	report := Report{
		GeneratedAt: started.UTC(),
		DurationMs:  time.Since(started).Milliseconds(),
		Host:        service.hostInfo(),
		GRPCLive:    service.liveStatus(),
		Checks:      checks,
	}
	report.Overall, report.Summary = summarize(checks)
	return report
}

func (service *Service) loadConfig() (agentconfig.Config, error) {
	if service.store == nil {
		return agentconfig.Config{}, errors.New("agent configuration store is unavailable")
	}
	return service.store.Load()
}

func (service *Service) hostInfo() HostInfo {
	hostname, _ := os.Hostname()
	return HostInfo{
		Hostname:     hostname,
		GOOS:         runtime.GOOS,
		GOARCH:       runtime.GOARCH,
		Kernel:       kernelVersion(),
		AgentVersion: service.agentVersion,
	}
}

func (service *Service) checkHost() Check {
	info := service.hostInfo()
	return Check{
		ID:       "host.platform",
		Category: "主机",
		Name:     "操作系统与架构",
		Status:   StatusPass,
		Summary:  fmt.Sprintf("%s/%s，主机 %s", info.GOOS, info.GOARCH, displayValue(info.Hostname)),
		Details:  fmt.Sprintf("Kernel: %s", displayValue(info.Kernel)),
	}
}

func (service *Service) checkDataDirectory() Check {
	check := Check{ID: "host.data_dir", Category: "主机", Name: "数据目录", Summary: "未执行写入测试"}
	dir := service.dataDir
	if dir == "" {
		dir = "data"
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		check.Status = StatusFailure
		check.Summary = "无法创建数据目录"
		check.Details = err.Error()
		check.Fix = "确认服务账号对 " + dir + " 有读写权限"
		return check
	}
	file, err := os.CreateTemp(dir, ".envcheck-*")
	if err != nil {
		check.Status = StatusFailure
		check.Summary = "数据目录不可写"
		check.Details = err.Error()
		check.Fix = "修正目录权限，建议 0700，并确保磁盘未只读或已满"
		return check
	}
	name := file.Name()
	_ = file.Close()
	_ = os.Remove(name)
	check.Status = StatusPass
	check.Summary = "可读写"
	check.Details = filepath.Clean(dir)
	return check
}

func (service *Service) checkPCSC(ctx context.Context) Check {
	check := Check{ID: "hardware.pcsc", Category: "硬件", Name: "PC/SC", Summary: "未执行"}
	socketPath := firstExistingPath(pcscSocketPaths())
	daemonPath, lookErr := exec.LookPath("pcscd")
	if socketPath == "" && lookErr != nil {
		check.Status = StatusFailure
		check.Summary = "未找到 pcscd 或 PC/SC socket"
		check.Details = lookErr.Error()
		check.Fix = "安装 pcscd/libpcsclite，并启动 pcscd.service 或 pcscd.socket"
		return check
	}
	if service.readers == nil {
		check.Status = StatusFailure
		check.Summary = "PC/SC 检测器不可用"
		check.Fix = "重启 vonet-agent；若持续出现请检查二进制和硬件初始化"
		return check
	}
	checkContext, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	readers, err := service.readers.Readers(checkContext)
	if err != nil {
		check.Status = StatusFailure
		check.Summary = "pcscd 不可用或 reader 枚举失败"
		check.Details = err.Error()
		check.Fix = "启动 pcscd，确认 socket 可访问，并安装 CCID 驱动后重试"
		return check
	}
	issues := make([]string, 0)
	cards := 0
	for _, reader := range readers {
		if reader.CardPresent {
			cards++
		}
		if issue := strings.TrimSpace(reader.DiscoveryIssue); issue != "" {
			issues = append(issues, reader.Name+": "+issue)
		}
	}
	check.Details = fmt.Sprintf("pcscd=%s socket=%s readers=%d cards=%d", displayValue(daemonPath), displayValue(socketPath), len(readers), cards)
	if len(issues) > 0 {
		check.Status = StatusFailure
		check.Summary = "发现 reader，但 pcscd 尚未正常暴露"
		check.Details += "; " + strings.Join(issues, "; ")
		check.Fix = "重新插拔 reader，确认 CCID 驱动和 USB 权限，并重启 pcscd"
		return check
	}
	if len(readers) == 0 {
		check.Status = StatusWarning
		check.Summary = "pcscd 正常，但当前没有 reader"
		check.Fix = "连接 USB smart-card reader 后重新执行环境检测"
		return check
	}
	check.Status = StatusPass
	check.Summary = fmt.Sprintf("发现 %d 个 reader，%d 张卡", len(readers), cards)
	return check
}

func (service *Service) checkQMI() Check {
	check := Check{ID: "hardware.qmi", Category: "硬件", Name: "QMI", Summary: "未检测到 QMI 设备"}
	paths := globAny("/dev/wwan*qmi*", "/dev/cdc-wdm*", "/sys/class/usbmisc/*qmi*")
	proxyPaths := make([]string, 0)
	if path, err := exec.LookPath("qmi-proxy"); err == nil {
		proxyPaths = append(proxyPaths, path)
	}
	for _, path := range []string{"/usr/libexec/qmi-proxy", "/usr/bin/qmi-proxy", "/sbin/qmi-proxy"} {
		if _, err := os.Stat(path); err == nil {
			proxyPaths = append(proxyPaths, path)
		}
	}
	modulePaths := existingPaths("/sys/module/qmi_wwan", "/sys/module/cdc_wdm", "/sys/module/wwan")
	cached := countDevices(service.devices, func(candidate device.Device) bool {
		return strings.TrimSpace(candidate.Candidate.QMIControl) != ""
	})
	if len(paths) == 0 && cached == 0 {
		check.Status = StatusWarning
		check.Details = "QMI modules: " + displayList(modulePaths)
		check.Fix = "连接 Qualcomm/QMI modem，确认 qmi_wwan、cdc_wdm 驱动和 /dev 权限"
		return check
	}
	check.Status = StatusPass
	check.Summary = fmt.Sprintf("发现 %d 个 QMI 路径，缓存设备 %d 个", len(paths), cached)
	check.Details = "devices=" + displayList(paths) + "; proxy=" + displayList(unique(proxyPaths)) + "; modules=" + displayList(modulePaths)
	return check
}

func (service *Service) checkMBIM() Check {
	check := Check{ID: "hardware.mbim", Category: "硬件", Name: "MBIM", Summary: "未检测到 MBIM 设备"}
	paths := globAny("/dev/wwan*mbim*", "/dev/wwan*MBIM*")
	modules := existingPaths("/sys/module/cdc_mbim", "/sys/module/wwan")
	if len(paths) == 0 && !containsPath(modules, "/sys/module/cdc_mbim") {
		check.Status = StatusWarning
		check.Details = "modules=" + displayList(modules)
		check.Fix = "仅使用 PC/SC 或 QMI 时可忽略；需要 MBIM 时安装 cdc_mbim/wwan 驱动"
		return check
	}
	check.Status = StatusPass
	check.Summary = fmt.Sprintf("发现 %d 个 MBIM 路径", len(paths))
	check.Details = "devices=" + displayList(paths) + "; modules=" + displayList(modules)
	return check
}

func (service *Service) checkSerialInterfaces() Check {
	check := Check{ID: "hardware.serial", Category: "硬件", Name: "AT/串口", Summary: "未检测到 AT 或串口设备"}
	paths := globAny("/dev/ttyUSB*", "/dev/ttyACM*", "/dev/wwan*at*", "/dev/serial/by-id/*")
	cached := countDevices(service.devices, func(value device.Device) bool {
		return value.Candidate.HasATPort()
	})
	if len(paths) == 0 && cached == 0 {
		check.Status = StatusWarning
		check.Fix = "连接 modem 并确认 dialout/tty、USB serial 权限"
		return check
	}
	check.Status = StatusPass
	check.Summary = fmt.Sprintf("发现 %d 个串口路径，缓存 AT 设备 %d 个", len(paths), cached)
	check.Details = displayList(paths)
	return check
}

func (service *Service) checkUSB() Check {
	check := Check{ID: "hardware.usb", Category: "硬件", Name: "USB 总线", Summary: "未执行"}
	if runtime.GOOS != "linux" {
		check.Status = StatusSkipped
		check.Summary = "当前平台不执行 Linux USB sysfs 检测"
		return check
	}
	if _, err := os.Stat("/sys/bus/usb/devices"); err != nil {
		check.Status = StatusFailure
		check.Summary = "USB sysfs 不可用"
		check.Details = err.Error()
		check.Fix = "确认服务运行在带 USB sysfs 的 Linux 主机或容器中"
		return check
	}
	check.Status = StatusPass
	check.Summary = "USB sysfs 可用"
	check.Details = "/sys/bus/usb/devices"
	return check
}

func (service *Service) checkNetworkTools() Check {
	check := Check{ID: "host.network_tools", Category: "主机", Name: "网络工具", Summary: "未执行"}
	missing := make([]string, 0)
	found := make([]string, 0)
	for _, name := range []string{"ip", "udhcpc", "iptables", "nft"} {
		if path, err := exec.LookPath(name); err == nil {
			found = append(found, name+"="+path)
		} else {
			missing = append(missing, name)
		}
	}
	check.Details = "found=" + strings.Join(found, ", ")
	if len(missing) > 0 {
		check.Status = StatusWarning
		check.Summary = "缺少可选网络工具：" + strings.Join(missing, ", ")
		check.Fix = "安装 iproute2、busybox 或 iptables/nftables；仅用 PC/SC VoWiFi 时可忽略"
		return check
	}
	check.Status = StatusPass
	check.Summary = "网络工具完整"
	return check
}

func (service *Service) checkClock() Check {
	check := Check{ID: "host.clock", Category: "主机", Name: "系统时间", Summary: "未执行"}
	now := time.Now()
	if now.Year() < 2020 || now.Year() > 2100 {
		check.Status = StatusFailure
		check.Summary = "系统时间明显异常"
		check.Details = now.Format(time.RFC3339)
		check.Fix = "启用 NTP 或手动校准时间；证书验证和日志审计依赖准确时间"
		return check
	}
	check.Status = StatusPass
	check.Summary = "系统时间正常"
	check.Details = now.Format(time.RFC3339)
	return check
}

func (service *Service) liveStatus() GRPCLiveStatus {
	if service.connector == nil {
		return GRPCLiveStatus{Phase: string(connector.StatusDisconnected)}
	}
	value := service.connector.Snapshot()
	return GRPCLiveStatus{
		Phase:               string(value.Phase),
		Target:              value.Target,
		AgentID:             value.AgentID,
		Connected:           value.Connected,
		HelloSent:           value.HelloSent,
		LastAttemptAt:       value.LastAttemptAt,
		ConnectedAt:         value.ConnectedAt,
		LastHeartbeatAt:     value.LastHeartbeatAt,
		LastDisconnectedAt:  value.LastDisconnectedAt,
		LastError:           value.LastError,
		ConsecutiveFailures: value.ConsecutiveFailures,
	}
}

func (service *Service) checkLiveGRPC() Check {
	status := service.liveStatus()
	check := Check{ID: "grpc.live_stream", Category: "gRPC", Name: "Agent 控制流与心跳"}
	if status.Connected && status.HelloSent {
		check.Status = StatusPass
		check.Summary = "Agent Hello、控制流和 gRPC 通信正常"
		if status.LastHeartbeatAt == nil {
			check.Status = StatusWarning
			check.Summary = "控制流已建立，但尚未观察到心跳"
		} else if age := time.Since(*status.LastHeartbeatAt); age > 30*time.Second {
			check.Status = StatusWarning
			check.Summary = fmt.Sprintf("控制流在线，但心跳已延迟 %.0f 秒", age.Seconds())
			check.Fix = "检查 VoNet 服务负载、网络稳定性及 Agent 日志"
		} else {
			check.Details = fmt.Sprintf("connected_at=%s heartbeat=%s", formatTime(status.ConnectedAt), formatTime(status.LastHeartbeatAt))
		}
		return check
	}
	check.Status = StatusWarning
	check.Summary = "当前没有活动的 Agent 控制流"
	if status.LastError != "" {
		check.Details = status.LastError
	}
	check.Fix = "以下主动 gRPC 探测用于定位问题；控制流仍失败时查看 Agent 日志中的重连原因"
	return check
}

func summarize(checks []Check) (Status, string) {
	counts := map[Status]int{}
	for _, check := range checks {
		counts[check.Status]++
	}
	overall := StatusPass
	if counts[StatusFailure] > 0 {
		overall = StatusFailure
	} else if counts[StatusWarning] > 0 {
		overall = StatusWarning
	}
	return overall, fmt.Sprintf("通过 %d，警告 %d，失败 %d，跳过 %d",
		counts[StatusPass], counts[StatusWarning], counts[StatusFailure], counts[StatusSkipped])
}

func kernelVersion() string {
	if runtime.GOOS != "linux" {
		return runtime.GOOS
	}
	raw, err := os.ReadFile("/proc/sys/kernel/osrelease")
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(raw))
}

func pcscSocketPaths() []string {
	return []string{strings.TrimSpace(os.Getenv("PCSCLITE_CSOCK_NAME")), "/run/pcscd/pcscd.comm", "/var/run/pcscd/pcscd.comm"}
}

func firstExistingPath(paths []string) string {
	values := existingPaths(paths...)
	if len(values) == 0 {
		return ""
	}
	return values[0]
}

func existingPaths(paths ...string) []string {
	values := make([]string, 0, len(paths))
	for _, path := range paths {
		path = strings.TrimSpace(path)
		if path == "" {
			continue
		}
		if _, err := os.Stat(path); err == nil {
			values = append(values, path)
		}
	}
	return unique(values)
}

func globAny(patterns ...string) []string {
	values := make([]string, 0)
	for _, pattern := range patterns {
		matches, _ := filepath.Glob(pattern)
		values = append(values, matches...)
	}
	sort.Strings(values)
	return unique(values)
}

func countDevices(source DeviceSource, matches func(device.Device) bool) int {
	if source == nil {
		return 0
	}
	count := 0
	for _, value := range source.List() {
		if matches(value) {
			count++
		}
	}
	return count
}

func containsPath(values []string, target string) bool {
	for _, value := range values {
		if value == target {
			return true
		}
	}
	return false
}

func unique(values []string) []string {
	seen := make(map[string]struct{}, len(values))
	result := make([]string, 0, len(values))
	for _, value := range values {
		if value == "" {
			continue
		}
		if _, ok := seen[value]; ok {
			continue
		}
		seen[value] = struct{}{}
		result = append(result, value)
	}
	return result
}

func displayList(values []string) string {
	if len(values) == 0 {
		return "-"
	}
	return strings.Join(values, ", ")
}

func displayValue(value string) string {
	if strings.TrimSpace(value) == "" {
		return "-"
	}
	return strings.TrimSpace(value)
}

func formatTime(value *time.Time) string {
	if value == nil || value.IsZero() {
		return "-"
	}
	return value.Format(time.RFC3339)
}

func normalizeFingerprint(value string) string {
	return strings.ToLower(strings.ReplaceAll(strings.TrimSpace(value), ":", ""))
}
