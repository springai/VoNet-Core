# DEVLOG

> **Wi-Fi Calling 回归基线：Commit `46a44bd`**
>
> 完整提交：`46a44bd3ea21d63ed17ade85ec3bdb70355173b1`
>
> 提交时间：`2026-11-16 14:52:13 +08:00`
>
> 提交标题：`feat: remove device count limits`
>
> 如果 Wi-Fi Calling、VoLTE/IMS 通话、短信或 IKE/IPSec 出现回归，请优先到 GitHub VoNet 项目的 `46a44bd` 提交中获取参考实现和对照差异。该版本的 Wi-Fi Calling 基础能力正常，包括拨打电话、接听/挂断和短信收发。

本文件同时维护在 `VoNet` 和 `VoNet-Agent` 仓库中。两个仓库中的内容应保持一致，用于记录本地新增架构、功能、Bug 修复和部署方式。同步上游时，不能用上游版本覆盖本文件，也不能未经核对删除本文列出的本地能力。

## 1. 架构拆分

### VoNet

VoNet 负责管理和业务控制面：

- Web 管理 UI。
- SQLite 数据库和迁移。
- 管理员认证、会话、CSRF、API Token、SSO。
- Agent 注册、通信密钥、证书签发、撤销和轮换。
- 设备、卡片、策略、代理、短信、通话和日志管理。
- Agent gRPC 服务端和远程命令调度。
- VoWiFi orchestrator、IKEv2/IPSec、IMS、SIP、RTP。
- 运营商兼容策略、代理节点、设备业务策略和持久化。

### VoNet-Agent

VoNet-Agent 负责本地硬件执行面：

- USB、QMI、MBIM、AT 和 PC/SC 硬件发现。
- AT/QMI/MBIM 命令执行。
- PC/SC reader 映射、SIM 身份读取、PIN、SIM session 和 EAP-AKA。
- 网络注册、蜂窝数据、短信、通话、USSD 等本地执行。
- 硬件快照、设备状态、命令结果和事件上报。
- Agent 本地 HTTPS 面板和入网配置。

VoNet 不再通过本地 QMI、AT、PC/SC 等接口自行发现设备。设备发现、状态和命令执行统一通过 VoNet-Agent gRPC 完成。

## 2. 通信与安全

- Agent 使用 `/agent/enroll` 自动入网。
- VoNet gRPC 使用独立端口 `17577` 和双向 mTLS。
- Agent Hello 中的 Agent ID 必须与客户端证书 SPIFFE Agent ID 一致。
- Agent 证书按 Agent ID 签发，旧证书在换发密钥或重新入网后失效。
- Agent 通信密钥是 URL-safe Base64 编码的 256 位随机密钥，UI 中生成后只显示一次。
- 换发通信密钥会撤销旧密钥和旧证书、断开 Agent，并要求使用新密钥重新入网。
- 换发密钥和删除 Agent 均有危险二次确认。
- VoNet 系统设置展示 HTTPS 证书 SHA-256 指纹，Agent 使用 `VONET_SERVER_CERT_SHA256` 固定校验。
- Agent 本地面板保留固定用户名 `admin`，强制 HTTPS、Argon2id、CSRF 和登录限速。
- 敏感卡片字段使用 AES-256-GCM；ICCID 保留明文用于查询，IMSI、MSISDN、GID、SMSC、EID/AID 和派生数据加密。

## 3. 设备管理

- 选中 Agent 后才显示刷新、重新扫描、添加设备和该 Agent 的设备列表。
- Agent 条目、设备工具栏、设备列表和设备详情组合在同一操作区域。
- 添加设备弹窗打开后立即扫描，并持续轮询 Agent 硬件快照。
- Agent 快照会重新执行硬件枚举，以发现刚插入但尚未缓存的设备。
- 已配置设备不会重复出现在待添加列表。
- 支持删除设备、添加设备、修改设备名称和配置。
- 删除设备只删除 VoNet 配置和运行时绑定，不删除已保存 SIM 卡。
- 设备操作通过 `AgentID + RemoteDeviceID` 路由到 Agent gRPC。
- 配置接口同时支持配置 ID 和远端硬件 ID，避免 `Reader-...-hash` 等配置页面为空。
- PC/SC 新设备建议 ID 在 USB 序列号为空时回退到 ReaderName。
- Agent 设备列表使用 VoNet 已保存的设备名称，而不是强制显示硬件名称。

## 4. Agent 管理

- 支持新建 Agent、编辑名称和备注、换发密钥、删除 Agent。
- 删除 Agent 会撤销其密钥和证书、断开连接，并清理该 Agent 的设备配置和 VoWiFi 运行时。
- 删除 Agent 不删除已保存 SIM 卡。
- Agent 列表显示在线状态、最后活动时间、版本和能力。
- Agent 离线时禁用远程写操作，危险命令断线后不自动重试。

## 5. VoWiFi、通话和短信

- VoNet 负责发起 VoWiFi、代理选择、IKE/IPSec、IMS、SIP 和 RTP。
- Agent 仅提供远程 SIM 身份、SIM session 和 AKA 数据。
- USB SIM reader 固定使用 PC/SC 和 VoWiFi-only 策略：
  - `airplane_enabled=true`
  - `network_enabled=false`
  - `vowifi_enabled=true`
  - `runtime_mode=pcsc`
- VoWiFi AKA 结果不重放；换卡、换 Reader 或切换 eSIM Profile 会立即失效相关缓存。
- 卡片保存时优先缓存稳定身份，VoWiFi 启动优先读取数据库，只在必要时执行 SIM session 和 AKA。
- 普通硬件快照不重复读取已知卡片身份。仅在首次发现、拔插/ATR 变化、启动校验或手动验证时读取身份。
- 拨号、通话、短信统一走 VoWiFi IMS；蜂窝设备仍可按策略使用 AT/QMI/MBIM。

### 已修复的关键通话问题

RemoteSIM 早期未完全复刻 PC/SCAdapter：

- 未按 `MNCLength` 和运营商 route 生成 Home PLMN。
- 未应用 `applyAssignedCarrierRoute`。
- IKE 身份缺少 PC/SC IMEI lease。
- `ReadIdentityWithoutRotation` 错误轮换 IMEI。

上述问题会导致运营商 TAS 在 `100 Trying` 后返回 `487 Request Terminated`，表现为“秒挂断”。修复后 RemoteSIM 必须：

- 使用 SIM `MNCLength` 计算 Home MCC/MNC。
- 应用运营商 route。
- 读取并按策略轮换 PC/SC IMEI lease。
- 在鉴权失败时按 PC/SCAdapter 的退避策略处理 IMEI。
- 保持 RemoteSIM 身份字段与本地 PCSCAdapter 一致。

## 6. 已修复的稳定性问题

- VoNet 启动不再调用本地设备发现或周期扫描。
- Agent 快照为空导致设备永久“恢复中”的问题已修复。
- Agent 10 秒心跳不再执行完整卡片读取。
- 添加设备不会因为只读取旧快照而找不到刚插入的硬件。
- 卡片候选状态在 Agent 模式下会正常加载，不再永久显示“待稳定确认”。
- 当前硬件快照正常响应时，历史操作错误不会把设备长期标为“不稳定”。
- RemoteSIM 卡片回写不再覆盖已保存的显示名、备注、运营商、MCC/MNC 和 PLMN。
- VoNet-Agent 正常扫描到未配置设备，实时刷新期间不会清空已选择的设备或表单。
- 从设备管理自动带入 ICCID 时，保存卡片的 ICCID 为只读。

## 7. 本地新增或重点修改的文件

以下路径在同步上游时必须重点保留。

### VoNet

- `internal/agentproto/`
- `internal/agentgrpc/`
- `internal/agentregistry/`
- `internal/server/agent_api.go`
- `internal/server/device_router.go`
- `internal/server/device_api.go`
- `internal/store/encryption.go`
- `internal/store/command_ledger.go`
- `internal/vowifi/remote_agent.go`
- `internal/pcsc/pin.go`
- `internal/device/pcsc_pin.go`
- `cmd/vonet/remote_card_profile.go`
- `web/src/components/agents/`
- `web/src/pages/DevicesPage.tsx`
- `deploy/vonet.service`
- `proto/agent/v1/agent.proto`
- `scripts/check-agent-contract.ps1`
- `scripts/generate-agent-proto.ps1`

### VoNet-Agent

- `cmd/vonet-agent/`
- `internal/agentproto/`
- `internal/connector/`
- `internal/agentconfig/`
- `internal/hardware/`
- `internal/enroll/`
- `internal/localauth/`
- `internal/localtls/`
- `internal/webui/`
- `deploy/vonet-agent.service`

## 8. 部署

### 构建

VoNet：

```powershell
$env:GOOS="linux"
$env:GOARCH="amd64"
$env:CGO_ENABLED="0"
go build -trimpath -ldflags "-s -w" -o vonet-linux-amd64 ./cmd/vonet
```

VoNet-Agent：

```powershell
$env:GOOS="linux"
$env:GOARCH="amd64"
$env:CGO_ENABLED="0"
go build -trimpath -ldflags "-s -w" -o vonet-agent-linux-amd64 ./cmd/vonet-agent
```

### 服务器

- VoNet 二进制：`/opt/vonet/bin/vonet`
- VoNet 数据：`/opt/vonet/data/vonet.db`
- VoNet-Agent 二进制：`/opt/vonet-agent/bin/vonet-agent`
- VoNet-Agent 数据：`/opt/vonet-agent/data`
- VoNet HTTP：`17575`
- VoNet-Agent gRPC：`17577`
- VoNet-Agent HTTPS：`17576`

服务：

- `vonet.service`
- `vonet-agent.service`

Agent 入网需要：

- VoNet 地址包含端口，例如 `https://192.168.1.3:17575`
- VoNet HTTPS 证书 SHA-256 指纹
- 一次性 Agent 通信密钥

## 9. 已验证的 Wi-Fi Calling 基础

2026-11-17 真实卡片和网络验证通过：

- 英国 O2：拨打、收短信正常。
- 英国 CTExcel/CTE：拨打、收短信正常。
- 英国 ASDA：拨打、收短信正常。
- 新西兰 2degrees：拨打、收短信正常。
- 美国 T-Mobile：拨打、收短信正常。

测试覆盖还包括：

- Agent mTLS 入网。
- Agent 离线重连。
- Agent 重启和 VoNet 重启恢复。
- 设备删除、添加和修改。
- PC/SC 多 reader 发现。
- VoWiFi IKE/IPSec、IMS、SIP、RTP。
- 通话接通、保持、DTMF 和挂断。
- 短信接收和发送。

## 10. 上游同步规则

同步 GitHub VoNet 或 VoNet-Agent 上游版本时：

1. 先读取并保留 `DEVLOG.md`。
2. 将 Commit `46a44bd` 作为 Wi-Fi Calling 的参考基线。
3. 不允许覆盖本文列出的新增文件。
4. 对共享文件使用三方合并，重点检查：
   - Agent proto 和生成代码。
   - mTLS、证书、通信密钥和撤销。
   - DeviceRouter 和远程设备操作。
   - RemoteSIMAdapter。
   - PC/SC IMEI lease、MNCLength 和 carrier route。
   - 设备发现、卡片候选和生命周期状态。
   - 通话、短信和 VoWiFi runtime。
5. 如果上游 Wi-Fi Calling 回归，对照 `46a44bd` 的呼叫、短信、IMS 和 PC/SC 实现。
6. 合并后必须运行：

```text
go test ./...
go vet ./...
npm test
npm run build
```

7. 必须至少验证：
   - Agent 入网和 mTLS。
   - 新硬件能够被发现并添加。
   - 设备配置页面不为空。
   - SIM 候选状态能够变为稳定。
   - 拨打电话能够接通并挂断。
   - 能够收发短信。

## 11. 后续维护

每次新增功能或修复 Bug 后，在本文件追加：

- 日期。
- 功能或 Bug 现象。
- 根因。
- 修复边界。
- 涉及文件。
- 验证方式和真实运营商结果。
- 对上游合并的风险提示。

## 12. 本地变更记录

### 2026-11-17 SIM 卡片概览运行状态重构

- 现象：VoWiFi 和蜂窝运行状态布局与新设计不一致，详情字段混在动画区域。
- 修复：VoWiFi 改为身份、安全隧道、鉴权、注册四阶段顺序动画；当前阶段显示旋转状态，只有阶段通过后才显示勾选。语音、短信和 USSD 分别显示可用、准备中或不可用。蜂窝状态改为 RSRP、RSRQ、SINR 仪表盘和信号质量视图，详情统一归入 `SIM / 设备`。
- 涉及文件：`web/src/components/devices/OverviewVowifiCard.tsx`、`web/src/components/devices/OverviewNetworkCard.tsx`、`web/src/components/devices/OverviewSimPanel.tsx`、`web/src/components/cards/CardOverviewTab.tsx`、`web/src/types.ts`、`internal/server/device_api.go`、`web/src/lib/i18n-en.ts`。
- 验证：`npm test`、`npm run build`、`go test ./internal/server` 通过，并已部署 VoNet。
- 合并风险：保留 `VoWiFiRuntime.attempt/sequence/startedAt` 字段，避免同步上游时丢失运行阶段和连续注册时长数据。

### 2026-11-17 SIM 卡片列表取消自动刷新

- 现象：SIM 管理的卡片列表约每 10 秒自动重新加载，列表视觉刷新频繁，影响浏览和操作。
- 根因：`CardsPage` 使用 `usePolling` 每 10 秒调用 `loadCards`，后台刷新会重新覆盖列表状态。
- 修复：移除卡片列表定时轮询，仅保留首次加载、手动刷新以及保存、删除、导入后的必要更新。
- 涉及文件：`web/src/pages/CardsPage.tsx`。
- 验证：`npm test` 84 项通过，`npm run build` 通过，并已部署 VoNet。
- 合并风险：同步上游时不要再加入 `CardsPage` 的固定 10 秒卡片列表轮询。

### 2026-11-17 全局 UI 按 VoHive 风格重构

- 现象：旧版标题、卡片、表格、表单和标签页风格偏硬，与参考站的柔和玻璃面板布局不一致。
- 修复：仅调整 UI 层，统一浅蓝灰画布、半透明圆角面板、蓝色主操作、状态胶囊、分段标签页、表格、表单、弹窗和底部 Dock。将 `IMEI 池`、`代理中心`、`导出代理` 移入设置菜单，设备菜单保留 `SIM 管理` 和 `设备管理`。
- 涉及文件：`web/src/reborn.css`、`web/src/components/shell/AuthenticatedShell.tsx`、`web/src/components/ui/`、`web/src/lib/i18n-en.ts`。
- 验证：13 个桌面页面和 6 个手机页面无水平溢出；`npm test`、`npm run build` 通过。
- 合并风险：不涉及 API、数据库、Agent proto 或业务逻辑；同步时保留 UI 设计变量和 Dock 分组。

### 2026-11-17 SIM 与设备工作区改为参考站双栏布局

- 现象：SIM 管理和设备管理的左列表信息过密，添加入口位于页面顶部，整体布局与参考站设备页不一致。
- 修复：仅调整 UI。左列改为约 238px 的卡片/设备列表，条目使用柔和圆角和紧凑状态布局；右侧承载详情。`添加卡片`、`添加设备` 移到左侧列表最后一项下方。设备 Agent 管理压缩为工作区顶部轻量栏，原有选择、编辑、换密钥、删除和设备操作逻辑不变。
- 涉及文件：`web/src/pages/CardsPage.tsx`、`web/src/pages/DevicesPage.tsx`、`web/src/components/devices/DeviceListPanel.tsx`、`web/src/components/devices/DeviceListItemCard.tsx`、`web/src/components/agents/AgentManager.tsx`、`web/src/reborn.css`。
- 验证：桌面左列 238px、右侧详情自适应，两个添加按钮均位于左列尾部；手机390px 视口无水平溢出；`npm test`、`npm run build` 通过。
- 合并风险：不修改卡片、设备、Agent 的状态机、API 或路由；同步时保留 `workspace-layout` 和 `workspace-list-*` 样式。

### 2026-11-17 SIM 概览运行状态拆分到顶部

- 分析结论：当前项目仅实现了 Quectel `+QCFG="ims"` 模组级开关和 `volteCapable` 能力标志，没有独立的蜂窝 VoLTE IMS 注册、SIP/RTP 会话或 VoLTE runtime。因此蜂窝模式不展示虚构的 VoLTE/IMS 注册动画。
- 修复：仅调整 UI。新增顶部独立运行区域：VoWiFi 类型显示 VoWiFi 进度、语音/短信/USSD 状态和蜂窝摘要；USB 读卡器蜂窝区域显示“不适用”；其他设备显示飞行模式、信号、蜂窝数据和 SIM PLMN。蜂窝类型标记为 VoLTE，只展示信号仪表和每秒采样的 60 秒实时流量动画，不展示未实现的 IMS 动画。短信、通话按钮位于运行区右上角；数据漫游、重启模组、重连 VoWiFi 汇总到概览底部的快捷操作区。顶部动画、标签栏、SIM / 设备、流量和快捷操作保持独立间距。
- 涉及文件：`web/src/components/cards/CardOverviewTab.tsx`、`web/src/components/devices/OverviewCellularStatusCard.tsx`、`web/src/components/devices/OverviewRealtimeTrafficCard.tsx`、`web/src/reborn.css`、`web/src/lib/i18n-en.ts`。
- 验证：VoWiFi 读卡器实际页面顶部显示 VoWiFi 进度和“蜂窝：不适用”；`npm test` 84 项、`npm run build` 通过。
- 合并风险：不修改 VoWiFi orchestrator、蜂窝通话通道、CellularIMS 配置或 Agent 逻辑；若未来实现独立 VoLTE IMS runtime，可在 `OverviewRealtimeTrafficCard` 同层增加 VoLTE 状态。

### 2026-11-17 Aurora Glass 外壳与底部单击导航

- 现象：页面背景、玻璃面板和导航交互不够统一，底部按钮存在二级弹出菜单，桌面侧栏与用户预期不符。
- 修复：仅调整 UI。加入宽幅柔和 Aurora 渐变背景和细网格，统一 Light/Dark 玻璃面板、标题、表格、表单、分段标签和过渡动画。桌面与移动端统一使用底部居中的 5 项 Dock，按钮单击直达分区首页，不再出现二级菜单；子页面通过内容区标签栏切换。
- 涉及文件：`web/src/components/shell/AuthenticatedShell.tsx`、`web/src/components/shell/WorkspaceSectionNav.tsx`、`web/src/components/ui/PageHeader.tsx`、`web/src/reborn.css`。
- 验证：桌面和手机均显示底部 Dock，侧栏隐藏，单击设备到 `/cards`、单击设置到 `/settings`，无二级菜单；`npm test`、`npm run build` 通过。
- 合并风险：不修改 API、数据库、Agent proto 或业务逻辑；同步时保留 `app-shell-frame`、`workspace-section-tabs` 和 `bottom-dock-*` 样式。

### 2026-11-17 SIM 配置与 AT/USSD 页面优化

- 现象：`卡片配置`、`设备配置` 缺少统一圆角内容容器；AT 和 USSD 被拆成两个标签，离线或不支持终端时仍以独立提示页代替输入区。
- 修复：仅调整 UI。两个配置页分别使用统一玻璃圆角容器；`AT 终端`、`USSD` 合并为 `AT/USSD` 标签，内部按参考布局拆成 AT 终端交互和 USSD 会话两块。AT 根据设备在线状态、AT 端口和读卡器类型判断可用性，USSD 根据卡片可操作状态判断可用性；不可用时输入框保留但禁用，悬停显示禁止光标。旧 `tab=at`、`tab=ussd` 路由兼容跳转到合并标签。
- 涉及文件：`web/src/pages/CardsPage.tsx`、`web/src/components/cards/CardAtUssdTab.tsx`、`web/src/components/devices/DeviceAtTab.tsx`、`web/src/components/devices/DeviceUssdTab.tsx`、`web/src/reborn.css`、`web/src/lib/i18n-en.ts`。
- 验证：`npm test` 84 项通过，`npm run build` 通过；Linux amd64 二进制已部署，`vonet.service` 为 `active`，Agent 已重新连接。
- 合并风险：不修改 AT/USSD API、会话状态机、设备能力判断来源或 Agent proto；同步时保留 `CardAtUssdTab`、`config-tab-surface`、`terminal-*` 和禁用输入状态。

### 2026-11-17 设备管理 Agent 工作区重构

- 现象：Agent 列表、选择操作和设备详情层级混杂，设备列表与 SIM 管理列表风格不一致，标签顺序与预期相反。
- 修复：仅调整 UI。顶部单行展示 VoNet-Agent 标题、Agent 下拉选择框和新建 Agent；下方使用完整 Agent 工作区面板，上部展示 Agent ID、状态、密钥版本、协议版本、证书指纹和时间信息，并保留编辑、换发密钥、删除操作，下部承载设备管理。设备列表改为 SIM 管理同款透明紧凑条目，并固定为每屏展示 10 条、超出后滚动；右侧设备详情保持原结构，标签顺序调整为“配置、eSIM”。
- 涉及文件：`web/src/components/agents/AgentManager.tsx`、`web/src/components/devices/DeviceListItemCard.tsx`、`web/src/pages/DevicesPage.tsx`、`web/src/reborn.css`、`web/src/lib/i18n-en.ts`。
- 验证：`npm test` 84 项通过，`npm run build` 通过；Linux amd64 已部署，`vonet.service` 为 `active`，Agent 已恢复事件上报。
- 合并风险：不修改 Agent API、设备发现、设备操作、数据库或业务状态机；同步时保留 Agent 下拉选择和 `agent-focus-panel` 结构。

### 2026-11-18 短信页面工作区重构

- 现象：短信页面仍使用旧的 PageHeader、设备栏和线程布局，卡片/设备列表存在独立背景，与 SIM 管理和参考站的短信工作区不一致。
- 修复：仅调整 UI。改为左侧透明“收件范围”卡片列表、中间短信会话列表、右侧会话详情三栏工作区；增加搜索、全部/未读筛选、未读徽标、新短信入口、刷新和导出操作。会话页按参考图重排消息气泡、日期、设备信息、验证码复制、会话信息/删除菜单和圆形发送按钮，并提高顶部刷新、导出和新短信按钮的对比度；导出按钮改为“导出”文字按钮。桌面端“新短信”改为右侧内嵌面板，移动端保留弹窗。
- 涉及文件：`web/src/pages/SmsPage.tsx`、`web/src/components/sms/ContactList.tsx`、`web/src/components/sms/ThreadPanel.tsx`、`web/src/components/sms/NewSmsModal.tsx`、`web/src/reborn.css`、`web/src/lib/i18n-en.ts`。
- 验证：`npm test` 84 项通过，`npm run build` 通过；Linux amd64 已部署，`vonet.service` 为 `active`。
- 合并风险：不修改短信 API、轮询、会话读取、发送、删除或导出逻辑；同步时保留 `sms-reference-layout`、`sms-contact-panel`、`sms-thread-panel` 和 `sms-new-panel`。

### 2026-11-18 真实通话工作区与全局通话状态

- 现象：通话页只有分散的拨号、移动弹窗和来电监控，切换页面会丢失本地呼叫状态，挂断阶段、对方响铃、通话结束和跨页面通话入口缺少统一真实状态。
- 修复：新增跨路由 `CallSessionProvider`，使用真实 `/calls` API 和 VoWiFi `calls/media` WebSocket 统一管理拨号、正在接通、对方响铃、来电、通话中、挂断中和通话结束状态。重构拨号盘、DTMF、取消呼叫确认、结束页、重新拨号、线路详情和媒体连接面板；拨号号码区提供独立 `+` 国际区号按钮，通话中的 DTMF 键盘仍只发送 `0-9 * #`。通话中固定提供静音、结束、免提，静音真实控制麦克风轨道，免提真实控制浏览器输出增益并在支持时切换输出设备。右下角新增全局通话条，在其他页面显示来电或通话状态，并提供接听、静音、返回通话和挂断；通话线路列表默认展示 10 条、最近通话默认展示 5 条，超出后分别垂直滚动，拨号键盘缩小，左侧线路栏和列表内容放大 50% 以提高可读性。
- 涉及文件：`web/src/components/call/CallSessionContext.tsx`、`web/src/components/call/CallPanel.tsx`、`web/src/components/call/GlobalCallWidget.tsx`、`web/src/pages/CallPage.tsx`、`web/src/App.tsx`、`web/src/components/shell/AuthenticatedShell.tsx`、`web/src/reborn.css`、`web/src/lib/i18n-en.ts`。
- 验证：`npm test` 84 项通过，`npm run build` 通过；静态检查无演示、mock 或 fake 数据；Linux amd64 已部署，`vonet.service` 为 `active`，Agent 已重新连接。
- 合并风险：保留 `CallSessionProvider` 和 `GlobalCallWidget`；不要恢复页面内独立移动通话状态机，也不要添加模拟通话或虚构媒体质量数据。

### 2026-11-18 SIM 套餐、保号与自动续期

- 现象：SIM 管理仅保存基础卡片身份，无法维护手机号、套餐、余额、周期扣费、自动延期、到期通知和扣费历史。
- 修复：添加卡片和卡片配置新增手机号、运营商、套餐信息与保号方式。保号关闭时不显示后续设置；开启后可配置当前余额、套餐开始时间、到期日期、自定义天数/月付/季付/半年付/年付、每次扣费和自动延期。金额输入使用受控十进制格式，支持 `1.26`、`1.` 等编辑状态，限制一个小数点和两位小数；数据库和 API 以整数分保存金额，`160` 表示 `1.60`、`15` 表示 `0.15`，避免浮点误差。CNY、USD、GBP、EUR、NZD 使用统一货币字段，余额和扣费单位保持联动。新增到期通知开关、到期前提醒天数和不可关闭的到期当天保底提醒，通知通过系统设置中已启用的渠道发送。概览新增保号信息卡，默认隐藏手机号，突出展示剩余到期天数；右侧新增手动续期按钮，确认后立即扣费并延期。保号记录按 `日期 已手动/自动续期 -金额货币，余额 金额货币` 展示，并支持逐条删除扣费流水。SIM 卡片列表在信号图标前显示剩余到期天数：永久绿色、超过 10 天绿色、3 至 10 天黄色、3 天以内及过期红色。后台每分钟检查到期周期；手动和自动续期均以实际续期时间作为当前续期日重新计算周期并更新到期日期，再事务扣减余额并记录成功、余额不足和失败流水。一键导出/导入只复制卡片配置字段：ICCID、名称、类型、备注、手机号、运营商和完整保号配置，并同时导出/导入扣费流水；不导出 IMSI、SPN、PLMN、EID/AID、设备类型等硬件读取身份字段；新服务器导入后由设备重新读取身份。旧导出文件仍兼容，导入空字段保留原值。数据库 schema 升级到 42，新增保号配置、扣费流水和通知去重表，并记录 manual/automatic 扣费来源。
- 涉及文件：`internal/store/card_keepalive.go`、`internal/store/migrations.go`、`internal/store/models.go`、`internal/server/card_keepalive_api.go`、`internal/server/card_api.go`、`cmd/vonet/main.go`、`web/src/components/cards/CardKeepAliveFields.tsx`、`web/src/components/cards/CardConfigTab.tsx`、`web/src/pages/CardsPage.tsx`、`web/src/types.ts`、`web/src/reborn.css`。
- 验证：全量 `go test ./...` 通过；`npm test` 86 项通过；`npm run build` 通过。数据库升级前已备份到 `/opt/vonet/data/vonet.db.pre-keepalive-20261118` 和 `/opt/vonet/data/vonet.db.pre-renewal-source-20261118`，启动后确认 `user_version=42`、三张保号表均存在且扣费表包含 `source`。
- 合并风险：保留 schema 42 的三张表、manual/automatic 扣费来源和事务扣费流程；自动续期必须继续写入扣费流水，手动续期必须允许在自动延期关闭时使用，到期当天提醒必须始终包含在启用后的通知中，货币仅允许 CNY、USD、GBP、EUR、NZD。

### 2026-11-19 到期日期与同日续期

- 变更：卡片配置中的周期基准字段改为“到期日期”，保存时直接编辑和显示 `expires_at`；没有显式到期日期的旧配置才按套餐开始时间或最近周期起点推算。
- 续期规则：手动续期、自动续期都以实际续期当天的本地自然日零点为周期起点，再按自定义天数、月付、季付、半年付或年付规则精准计算新的到期日期。
- 同一本地自然日多次手动续期不叠加周期天数，每次都从当前日期重新计算，因此重复续期会得到相同到期日期；每次续期仍按规则扣费并保留独立扣费流水。
- 验证：`go test ./internal/store ./internal/server ./cmd/vonet` 通过，`npm test` 86 项通过，`npm run build` 通过。

### 2026-11-19 未绑定卡片的配置修复入口

- 修复：卡片未绑定设备时，在 SIM 概览顶部状态区下方直接展示完整的卡片配置，让用户可以修正卡片名称、类型、备注和保号配置；该区域只显示卡片配置，不混入设备配置、卡策略、AT/USSD 或其他设备内容。
- 涉及文件：`web/src/components/cards/CardOverviewTab.tsx`、`web/src/pages/CardsPage.tsx`。
- 验证：`npm test` 86 项通过，`npm run build` 通过。

### 2026-11-20 离线卡片快捷操作

- 修复：离线且未绑定设备的卡片在卡片配置下方新增快捷操作区域，目前只提供“删除卡片”按钮，不显示重连 VoWiFi、重启模组或其他设备操作。删除按钮继续使用原二次确认和 SIM 卡删除流程。
- 涉及文件：`web/src/pages/CardsPage.tsx`、`web/src/reborn.css`。
- 验证：`npm test` 86 项通过，`npm run build` 通过。

### 2026-11-20 短信会话列表重叠修复

- 修复：短信会话列表改为稳定 72px 行轨道，标题、消息预览和卡片名称分别使用固定行高及独立文本容器，长文本继续单行省略，避免窄屏或动态内容将相邻会话文字挤压重叠。短信加载、筛选、刷新、长按和删除逻辑不变。
- 涉及文件：`web/src/components/sms/ContactList.tsx`、`web/src/reborn.css`。
- 验证：`npm test` 86 项通过，`npm run build` 通过。

### 2026-11-20 SIM 卡片列表自然排序

- 修复：SIM 管理卡片列表不再依赖数据库 ICCID 顺序，改为稳定自然排序。字母开头的卡片优先，字母和数字分段按升序比较，数字按数值自然排序，例如 `ASDA-2` 排在 `ASDA-10` 前；同名卡片依次按运营商和 ICCID 排序。搜索前后的列表顺序保持一致。
- 涉及文件：`web/src/lib/naturalSort.ts`、`web/src/pages/CardsPage.tsx`、`web/test/naturalSort.test.mjs`。
- 验证：`npm test` 88 项通过，`npm run build` 通过。

### 2026-11-20 全局设备与卡片列表自然排序

- 修复：将 SIM 卡片自然排序扩展到监控页设备列表和卡片列表、设备管理设备列表、短信左侧卡片范围、通话线路列表。设备按名称自然排序并在同名时按设备 ID 排序；卡片继续按名称、运营商、ICCID 排序。设备管理中的信号排序保留，并在信号相同时使用设备自然顺序。
- 涉及文件：`web/src/lib/naturalSort.ts`、`web/src/pages/DashboardPage.tsx`、`web/src/pages/DevicesPage.tsx`、`web/src/pages/SmsPage.tsx`、`web/src/pages/CallPage.tsx`、`web/test/naturalSort.test.mjs`。
- 验证：`npm test` 89 项通过，`npm run build` 通过。

### 2026-11-20 手机端设备与通话选择器

- 修复：仅在手机端为 SIM 管理增加卡片选择器，为 Agent 设备管理增加设备选择器，为通话页增加通话线路选择器。选择器点击后展开可滚动列表，显示当前项、状态和必要操作，并自动定位选中项、避开底部 Dock；设备选择器保留刷新、重新扫描和添加设备入口。设置分类菜单支持触控横向滚动并自动将当前菜单居中。桌面端原布局和交互保持不变。
- 涉及文件：`web/src/components/ui/MobileListSelector.tsx`、`web/src/components/ui/index.ts`、`web/src/components/shell/WorkspaceSectionNav.tsx`、`web/src/pages/CardsPage.tsx`、`web/src/pages/DevicesPage.tsx`、`web/src/pages/CallPage.tsx`、`web/src/lib/i18n-en.ts`、`web/src/reborn.css`。
- 验证：`npm test` 89 项通过，`npm run build` 通过。

### 2026-11-22 TCP 连通性与 VoWiFi 门禁

- 新增永久启用的 TCP 连通性检测。默认目标 `223.5.5.5:443`、成功间隔 5 分钟、失败间隔 5 秒、恢复间隔 60 秒、连续失败阈值 20 次；系统设置只允许修改上述参数，不提供关闭开关。正常状态按成功间隔检测；失败未达到阈值时按失败间隔连续检测；达到阈值后进入阻止状态并按恢复间隔检测；任一成功立即清零、恢复放行并回到成功间隔。计数仅统计连续失败。
- 达到连续失败阈值后，立即停止现有 VoWiFi 会话，并阻止 VoWiFi 依赖的 SIM 身份、SMSC、AKA、读卡和新会话启动；使用蜂窝网络的卡片不受影响。TCP 恢复成功后立即解除门禁，现有策略调度会自动恢复 VoWiFi 卡片读取和启动。
- 监控页新增网络连通性状态卡。SIM 管理 VoWiFi 流程新增最左侧“网络”节点，默认显示绿色成功，只有门禁触发时显示失败并阻断“身份、安全隧道、鉴权、注册”后续节点。
- 涉及文件：`internal/connectivity/`、`internal/server/network_connectivity_api.go`、`internal/server/device_router.go`、`internal/vowifi/orchestrator.go`、`internal/vowifi/runtime/manager.go`、`cmd/vonet/main.go`、`web/src/components/settings/NetworkConnectivityCard.tsx`、`web/src/components/dashboard/NetworkConnectivityCard.tsx`、`web/src/components/devices/OverviewVowifiCard.tsx`。
- 验证：全量 `go test ./...` 通过；`npm test` 89 项通过；`npm run build` 通过。

### 2026-11-22 VoNet-Agent 环境检测

- 在 VoNet-Agent 本地面板新增 `/diagnostics` 环境检测页面，检查主机时间、数据目录、USB、PC/SC、QMI、MBIM、AT/串口和网络工具。PC/SC 检查包括 pcscd/socket、reader 枚举、DiscoveryIssue 和插卡数量；QMI/MBIM/串口使用只读 sysfs/dev 枚举和缓存设备统计。
- gRPC 诊断分层检查入网配置、客户端证书、服务端证书/CA、DNS、TCP、TLS/mTLS、gRPC Ready，以及真实 Agent Hello、控制流和心跳。没有活跃控制流时使用独立 gRPC Readiness 探测，不打开第二条 Agent 控制流；支持识别 DNS、端口拒绝、超时、证书未知、主机名不匹配、过期和 mTLS 拒绝等问题。
- 连接器新增状态快照，保留最近连接时间、心跳、断线、错误和连续失败次数，供环境检测页面展示实时通信状态。诊断不发送 AT、QMI、APDU、SMS、USSD 或 eSIM 命令，也不展示通信密钥和私钥。
- 涉及文件：`internal/environmentcheck/`、`internal/connector/status.go`、`internal/webui/server.go`、`cmd/vonet-agent/main.go`、`README.md`。
- 验证：全量 `go test ./...` 通过。

### 2026-11-22 自定义证书 SAN 与 Agent 证书包

- VoNet 系统设置支持维护自定义证书地址，可加入 `100.66.1.3`、`100.66.1.2` 等 IPv4/IPv6 或域名，生成新 HTTPS/gRPC 自签证书后立即调度服务重启。证书继续保存在 `data/etc/certs`，新证书会覆盖旧上传证书，避免重启后回退旧 SAN。
- VoNet 将“生成新证书并重启”和“下载 Agent 证书包”拆成独立操作。生成按钮使用自定义 SAN 重建服务端证书并重启；下载按钮校验当前 `server.crt` 已覆盖 gRPC 目标后，签发新的 Agent 客户端证书并撤销旧证书，打包 `manifest.json`、`agent.crt`、`agent.key`、`ca.crt`、`server.crt`。
- VoNet-Agent 本地面板支持上传该 ZIP，校验版本、目标地址、证书链、SPIFFE Agent ID、服务端主机名和 SHA256 后写入 `data/agent-config.enc`，并自动重启 `vonet-agent.service`。ZIP 中的服务端 SHA256 同时保存为入网 HTTPS 指纹，后续填写通信密钥时优先使用它，旧 `VONET_SERVER_CERT_SHA256` 仅作为兼容回退。私钥不写入日志或明文文件，证书材料只进入加密配置。
- 涉及文件：`internal/httpsmode/manager.go`、`internal/agentregistry/registry.go`、`internal/server/https_settings.go`、`internal/server/agent_api.go`、`web/src/components/settings/HTTPSCard.tsx`、`internal/webui/server.go`、`cmd/vonet-agent/main.go`。
- 验证：VoNet 相关 Go 测试和前端构建通过；VoNet-Agent 全量 `go test ./...` 通过。

### 2026-11-26 VoWiFi 失败节点与重试提示

- VoWiFi 状态新增 `failure_stage` 和 `retry_at`，保存失败发生在身份、安全隧道、鉴权或注册阶段，并记录自动重试时间。自动重试调度会写入倒计时，成功启动或手动重连后清除。
- SIM 管理 VoWiFi 动画失败时在对应节点显示红色 ×，不再持续转圈；动画上方显示失败原因、失败阶段和 `N 秒后重试`、已重连次数。原因覆盖 SIM 身份、EAP-AKA、IKE、IPSec、IMS 注册、超时和网络连通性等分类，未分类错误保留原始错误文本。
- 涉及文件：`internal/vowifi/types.go`、`internal/vowifi/orchestrator.go`、`internal/vowifi/runtime/manager.go`、`internal/vowifi/integration/store.go`、`internal/server/device_api.go`、`web/src/components/devices/OverviewVowifiCard.tsx`、`web/src/types.ts`、`web/src/lib/i18n-en.ts`。
- 验证：VoNet 相关 Go 测试、89 项前端测试和 `npm run build` 通过。

### 2026-11-30 giffgaff VoWiFi 语音媒体协商修复

- 现象：`GG-1-0339` 通过 VoWiFi 呼叫 `+447888883770` 时，INVITE 先收到 `100 Trying`，随后收到 `400 Bad Request`，Warning 明确为 `Incompatible media format`。故障 SDP 只有 `PCMA/PCMU/telephone-event`，即 `RTP/AVP 8 0 100`；短信收发、ePDG/IKE、EAP-AKA、SIM 身份和 IMS 注册正常，问题限定在语音媒体协商。
- 修复：将 giffgaff 专用修复写入 `internal/vowifi/carrier_overrides.json`，为 `ipcc-giffgaff-23410` 配置 `AMR-WB、AMR、PCMA、PCMU`，同时保留其 ePDG、IKE、IMS Contact、PANI 和 User-Agent 配置。UK O2 的 `ipcc-o2-23410` 配置保持独立，不修改通用 SDP 生成逻辑。
- 回归保护：`internal/vowifi/carrier_compat_test.go` 增加 giffgaff voice codec 断言，并验证 O2 profile 的 codec 配置未被 giffgaff override 影响。
- 实呼验证：构建并部署 Linux amd64 到服务器后，`GG-1-0339` 呼叫目标号码的 SDP 改为 `RTP/AVP 97 98 99 100 8 0 101 102`，包含 AMR-WB/AMR，通话状态依次到达 `183 Session Progress` 和 `180 Ringing`，`media_ready=true`、`codec=AMR`，不再出现 `Incompatible media format`。
- 验证：`go test ./...` 通过；VoNet 服务部署重启后实呼验证通过。
- 合并风险：本次只修改 giffgaff 的 VoWiFi voice codec override 和回归测试；同步上游时必须保留 `carrier_overrides.json` 中的 giffgaff 条目，不能将 O2 UK 配置直接复制覆盖。

### 2026-12-02 IMEI 从设备绑定迁移到卡片绑定

- 将100个系统内置 IMEI 保存到 `internal/imei/imei.csv`，由 `internal/imei` 包统一解析、Luhn 校验、去重并使用 `go:embed` 编译进 VoNet。`pcscimei.DefaultPool` 改为读取该内置目录，不再维护第二份硬编码列表。
- 新增 SQLite schema migration 43：导入并替换为100个内置 IMEI，给现有14张 SIM 卡片分配唯一 IMEI，清空旧设备 lease 和旧池值。迁移后为 `sim_cards.imei` 建立唯一索引，保证一个 IMEI 只能绑定一个 ICCID。
- 设备添加和设备配置页面删除 IMEI 绑定与 `PCSCIMEISelect`。设备创建、更新和自动发现不再创建或轮换 `pcsc_imei_leases`，普通模组的硬件 IMEI 仅保留为诊断信息，不再作为 VoWiFi 身份来源。
- SIM 卡片配置在 ICCID 下方新增 `IMEI 绑定` 下拉框。添加卡片时系统从未使用池自动分配 IMEI；修改时只允许当前 IMEI 或未使用 IMEI，已绑定其他卡片的值由数据库唯一索引和 API 共同拒绝。修改成功后自动排队重连该卡片的 VoWiFi。
- IMEI 池页面改为只读展示系统内置池、空闲状态和绑定卡片，不再提供添加、编辑或删除按钮；后端 `/api/pcsc-imei-pool` 仅允许 GET。
- VoWiFi orchestrator 在读取 SIM 身份后按 ICCID 查询 `sim_cards.imei`，在 AKA/IKE/IMS 前覆盖硬件返回的 IMEI。PC/SC 和 RemoteSIM adapter 不再随机分配 IMEI；IKE device identity、IMS GSMA `+sip.instance` 和稳定 SIP UUID 均使用卡片绑定值。
- 一键卡片导出/导入加入 IMEI 字段，保留 `ICCID + IMEI` 配对；重复 IMEI 导入失败，不再静默重新分配。
- 涉及文件：`internal/imei/`、`internal/pcscimei/pool.go`、`internal/store/{models.go,cards.go,devices.go,pcsc_imei.go,migrations.go,store.go}`、`internal/server/{card_api.go,device_api.go,pcsc_imei_api.go}`、`internal/vowifi/{orchestrator.go,types.go,remote_agent.go,pcsc_adapter.go,integration/store.go}`、`web/src/components/cards/`、`web/src/components/devices/`、`web/src/pages/IMEIPoolPage.tsx`、`web/src/types.ts`。
- 验证：VoNet 全量 `go test ./...` 通过；VoNet-Agent 全量 `go test ./...` 通过；前端89项测试和 `npm run build` 通过。部署后数据库为 schema 43，14张卡片全部拥有有效唯一 IMEI，内置池100条，设备 lease 为0；实际 API 验证了自动分配、重复绑定409、只读池和设备配置不再暴露 IMEI 绑定。
- 部署备份：`/opt/vonet/data/vonet.db.pre-card-imei-20261202-233416`。本次未修改 VoNet-Agent 协议或硬件执行逻辑，但重新构建并部署了两端 Linux amd64 二进制。
- 合并风险：同步上游时必须保留 `internal/imei/imei.csv`、schema migration 43 和 `sim_cards.imei` 卡片级绑定逻辑，不能恢复设备级随机 IMEI lease。

### 2026-12-03 VoNet-Core 核心代码分离 v1.0.0

- 将 VoNet 与 VoNet-Agent 的 `internal` 实现合并到 `github.com/springai/VoNet-Core`。公共协议、设备、modem、PC/SC、QMI、IMEI、日志和短信解码位于 `core/public`；VoNet 管理服务、数据库、认证、代理和 VoWiFi 位于 `core/vonet`；Agent 本地配置、入网、硬件连接器和环境检测位于 `core/vonet-agent`。
- `proto/agent/v1/agent.proto` 成为唯一 gRPC 合同，生成包固定为 `core/public/agentproto`。Core 同时承接 Carrier Bundle 同步工具、嵌入式运营商配置、IMEI CSV、证书资源、测试 fixture、许可文件和独立 CI。
- VoNet 删除本地 `internal`、重复 proto 和重复生成脚本，改为 `require github.com/springai/VoNet-Core v1.0.0`。应用入口和 Web fixture 只保留装配、业务 API、前端及部署职责。
- VoNet-Agent 同样删除本地 `internal`、重复 proto 和重复生成脚本，改为 `require github.com/springai/VoNet-Core v1.0.0`。Agent 的 `web/` 前端继续由 VoNet-Agent 自己持有，不进入 Core。
- gRPC 合同统一由 `VoNet-Core/proto/agent/v1/agent.proto` 生成到 `core/public/agentproto`；公共 PC/SC 同时保留 MSISDN、GID1/GID2、PIN/PUK 和 SIM session 能力。
- Actions 和 Docker 已预留 `VONET_CORE_TOKEN` 私有模块认证；当前 Core 先保持公开，Secret 未配置时自动跳过认证，后续改 private 不需要再修改工作流。
- 验证：Core 全量 `go test ./...` 与 `go vet ./...` 通过；VoNet、VoNet-Agent 全量测试和 vet 通过；Linux amd64/arm64 构建通过；proto 重复生成结果一致。
- 服务器验收：`v1.0.0` 正式模块构建已部署到 `192.168.1.3` 的 `/opt/vonet/bin/vonet` 与 `/opt/vonet-agent/bin/vonet-agent`。两个 systemd 服务、HTTPS 面板和 gRPC 端口正常，Agent mTLS 重连成功并持续发送心跳、硬件快照与 AKA 结果，错误级日志为空。
- 合并风险：应用仓库不得再恢复本地 `internal` 或 `proto/agent`。共享实现修改必须进入 `VoNet-Core/core/public`，VoNet 专属逻辑进入 `core/vonet`，Agent 专属逻辑进入 `core/vonet-agent`。
