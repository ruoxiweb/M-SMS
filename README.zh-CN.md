<p align="center">
  <img src="desktop/macos/Assets/m-sms.png" width="96" height="96" alt="M-SMS App Icon" />
</p>

<h1 align="center">M-SMS</h1>

<p align="center">
  跨平台多卡 4G 短信与软件 Wi-Fi Calling（VoWiFi）网关，提供纯原生 macOS SwiftUI 菜单栏应用与内嵌 Web 管理台。
</p>

<p align="center">
  <a href="README.md">English</a> | <strong>简体中文</strong>
</p>

---

## 核心功能

- **1～N 卡即插即用**：通过有源 USB Hub 混插多个 4G 模组和 USB 智能卡读卡器，自动识别并按 SIM 卡 **ICCID** 持久绑定配置（换 USB 口或重启不丢配置）。
- **4G VoLTE 短信引擎**：基于标准 3GPP AT 协议，支持中英文 PDU 编解码（UCS2 / GSM-7）、多段长短信 UDH 自动拼接、验证码自动提取与主动发短信。
- **纯用户态软件 Wi-Fi Calling（VoWiFi）**：已通过 **美国 T-Mobile（`310-240`）/ BeeSIM** 纯 VoWiFi 实网验证（全程 `AT+CFUN=4` 关闭蜂窝射频，**无需 root、无需 TUN/VPN、无需 Linux 虚拟机**）——EAP-AKA / EAP-AKA'（经 `AT+CSIM` / `AT+CCHO` 或 macOS 原生 `PCSC.framework`）→ 单卡独立 SOCKS5 UDP 代理 → IPv4/IPv6 双栈 IKEv2/IPsec ePDG 隧道 → 外层 ESP → **内层 3GPP TS 33.203 `sec-agree`（`ipsec-3gpp` AES-CBC + HMAC-SHA-1-96）+ 纯用户态 SIP/TCP** → IMS `REGISTER`、自动清理残留旧绑定、自动回填本机号码（`P-Associated-URI`）与 `SIP MESSAGE`（`3GPP RP-DATA` + 6 字节 `RP-ACK`）。
- **国外卡智能蜂窝 / VoWiFi 切换**：支持蜂窝漫游与 Wi-Fi Calling 的海外卡在 VoWiFi 注册成功后自动下发 `AT+CFUN=4` 关闭蜂窝射频；检测到 VoWiFi 异常时自动重连最多 3 次，若依然失败则自动**关闭移动数据连接并恢复纯短信蜂窝漫游兜底**。
- **多渠道转发与状态报告**：支持 Telegram、飞书、企业微信、钉钉、Bark 与自定义 Webhook，可按卡槽与关键词分流，并内置**每日定时在网状态报告**、**设备已连接 / 已离线即时报告**与 VoWiFi 异常兜底告警。
- **原生 macOS 应用 + 无头服务端**：纯 SwiftUI 编写的 macOS `.app`（约 12 MB，零 WebView 开销），带菜单栏弹窗、一键复制验证码、系统通知与开机自启；同时提供内嵌 React Web UI 的单文件无头服务端，可直接运行在 Linux / 树莓派 / NAS。
- **开源 ESP32-C3 透传固件**：仓库自带 [`firmware/esp32c3-ml307-bridge`](firmware/esp32c3-ml307-bridge)，可将市售 ESP32-C3 + ML307 板子改造成零噪音、macOS 原生免驱的纯净 4G AT 模组。

---

## 硬件选型指南

### 为什么采用这套架构？

1. **普通 4G 物联网模组原生不支持 Wi-Fi Calling**：常见的移远 EC20/EC25/EG25-G、中移 ML307 等数传模组固件只有蜂窝 VoLTE/IMS，没有 ePDG/IWLAN 协议栈。只有昂贵的 Android 智能模组（如 SC20/SC600T）才支持原生 VoWiFi，但成本、功耗、体积大，不适合多卡并插。
   - **M-SMS 解法**：在宿主机用纯用户态跑完整个 VoWiFi 协议栈，硬件只需通过 `AT+CSIM` 或 USB PC/SC 读卡器透传 SIM 卡 APDU 鉴权即可。
2. **移远模组没有官方 macOS USB 串口驱动**：普通移远 USB 模组直插 Mac 不会生成 `/dev/cu.*` AT 串口（切 ECM 模式也只能上网，无法发 AT 指令），在 Mac 上使用必须额外配 USB-UART 转接板或开 Linux 虚拟机。

### 推荐方案与优势

#### 1. 国内三网 / 通用卡槽：`ESP32-C3 + 中移 OneMO ML307A-DSLN`（刷入本仓库透传固件）

选择这块板子的核心优势：
- **macOS 原生免驱**：ESP32-C3 自带原生 USB-Serial/JTAG，插 Mac 直接出 `/dev/cu.usbmodem*`，免驱动、免虚拟机。
- **国内三网 VoLTE / IMS 短信全支持**：实测 `ML307A-DSLN`（ASR1606，Cat.1 语音版）开启 VoLTE（`AT+CAVIMS: 1`）并成功注册 IMS（`+CIREG: 1,1,15`），移动、联通、电信（包括强依赖 VoLTE 的电信卡和部分联通卡）均可稳定收发短信。
- **完整支持海外卡 VoWiFi 鉴权**：开放 `AT+CSIM` / `AT+CCHO` / `AT+CGLA` / `AT+CRSM`，既能给软件 VoWiFi 做 EAP-AKA 鉴权，也能配合 `lpac` 读写实体 eSIM 卡。
- **低成本、低功耗、低发热**：Cat.1 模组功耗与发热远低于 Cat.4（EC25/EG25-G），价格便宜，多卡并插对 Hub 供电压力小得多。
- **支持远程硬件硬重启**：刷入本仓库开源透传固件后支持 `AT#MSMS_HARD_RESET`，通过拉低 `GPIO 5` 1.2 秒再拉高，模组假死时可一键远程断电重启。

#### 2. 纯海外卡 VoWiFi 卡槽：USB 智能卡读卡器（`ACR38U` / `ACR39U` / `OmniKey 3121`）

如果海外卡（或写入实体卡的 eSIM，如 BeeSIM / 9eSIM / 5ber）只需要走软件 VoWiFi、无需连本地蜂窝基站，强烈推荐直接用 40～60 元的 **PC/SC CCID 读卡器**（配大卡 SIM 卡托），**体验完胜 4G 模组**：
- 零射频发热、零天线互扰。
- 功耗 `< 50mA`，几乎不占用 USB Hub 供电预算。
- macOS（原生 `PCSC.framework`）与 Linux（`pcscd`）均原生免驱。
- APDU 鉴权速度与稳定性优于串口 `AT+CSIM`。

### 常见硬件型号对比

| 型号 | 平台 / 制式 | 国内三网 VoLTE 短信 | VoWiFi APDU 鉴权 | macOS 原生免驱 | 选型结论 |
| :--- | :--- | :---: | :---: | :---: | :--- |
| **中移 `ML307A-DSLN`** + ESP32-C3 桥接 | ASR1606 (Cat.1 语音版) | **支持** (`+CAVIMS: 1`) | **支持** (`AT+CSIM/CCHO/CGLA`) | **支持** (USB-CDC) | **性价比全能首选**：国内三网 VoLTE 短信 + VoWiFi 鉴权通吃 |
| **USB PC/SC 读卡器** (`ACR39U` / `ACR38U` / `OmniKey 3121`) | CCID 智能卡 | 无（无蜂窝射频） | **支持** (原生 PC/SC) | **支持** (`PCSC.framework`) | **纯海外卡 VoWiFi 最优解**：便宜、`<50mA`、零发热 |
| **中移 `ML307Y-DL`** + ESP32-C3 桥接 | Cat.1 bis (数据精简版) | **不支持** (`-DL` 裁掉 IMS) | **支持** (`AT+CSIM/CCHO/CGLA`) | **支持** (USB-CDC) | **仅适合海外卡 VoWiFi 鉴权**（建议 `AT+CFUN=4` 关射频）或无需 VoLTE 的卡 |
| **移远 `EG25-G`**（全功能语音版） | 高通 MDM9607 (Cat.4 全球版) | **支持** | **支持** | 不支持（需 USB-UART 底板或 Linux） | 全球蜂窝漫游 + VoWiFi 全能顶配；价格较高、功耗和发热较大 |
| **移远 `EC25-CN`**（全功能语音版） | 高通 MDM9x07 (Cat.4 国内版) | **支持** | **支持** | 不支持（需 USB-UART 底板或 Linux） | Linux / 软路由部署的高通系稳妥选择 |
| **移远 `EC20` / `EC200A` / `EC200M` / `EG25GLGD`**（纯数据上网棒） | 混合（ASR / 老高通 / Cat.1） | **不支持 / 风险极高** | 视固件 | 不支持 | **不推荐**，详见下方避坑 |

---

## 注意点与实测踩坑

1. **千万避开「纯数据版 / `-DL` / Data-only」模组**
   - **实测踩坑**：`ML307Y-DL`（固件 `ML307Y-DL-MBRH0S01`）插国内联通卡能秒连 4G（`+CEREG: 0,1`）、信号满格，但因为 `-DL` 固件把 VoLTE/IMS 协议栈完全裁掉了（`AT+CAVIMS?` 报错），对需要 VoLTE 的联通卡以及**所有中国电信卡均完全收不到短信**。同一张卡换到 `ML307A-DSLN` 后立即注册 IMS（`+CIREG: 1,1,15`），之前发出的测试短信瞬间全部收到。
   - 电商平台很多低价 USB 上网棒存在坑点：`EC20 纯数据版`、`EC200MCNLF`、`EG25GLGD` 精简版常裁剪语音/IMS 栈；`EC200A` 虽常被标为高通，实际是 ASR 平台；部分 **4G DTU** 固件屏蔽了原生 AT 串口；且多为内置 PCB 天线、不支持七天无理由退货。下单前务必向客服确认：**① 移动/联通/电信普通手机卡均可收短信（带 VoLTE/IMS）；② 原生暴露 AT 串口（支持 `AT+CMGL`、`AT+CSIM`）；③ 优先选带外置天线座的版本。**

2. **多卡必须配 12V 独立供电的有源 USB Hub（高频硬件坑）**
   - 4G 模组上电搜网和发射瞬间峰值电流可达 **1.5A–2.0A**。
   - **实测现象**：两块 4G 板子（或 4G 板子 + 移动硬盘）同挂在无独立供电的二级 Hub 下时，会触发 5V 欠压（Brownout）：**低功耗的 ESP32-C3 依然亮红灯并正常响应 `AT#MSMS_INFO`，但后级 ML307 模组直接欠压死机、蓝灯（`NET`）不亮、`AT` 完全无响应。**
   - **解决**：接 2 块及以上 4G 模组时，必须使用 **12V 3A–5A 独立电源的有源 USB Hub**；纯海外 VoWiFi 卡优先用 PC/SC 读卡器（`<50mA`），或用 `AT+CFUN=4` 关闭 4G 模组射频。

3. **ESP32-C3 + ML307 成品板必须刷纯净透传固件，且不能直接擦空 ESP32**
   - 卖家预装的原厂固件会不断往串口打印 Wi-Fi/Web 配置日志并加 `Debug> ` 前缀，直接干扰 AT 解析。
   - **切勿直接清空 ESP32**：Mac USB 接在 ESP32-C3 上，ML307 挂在 ESP32 UART1（`GPIO 4` RX、`GPIO 3` TX，`115200 8N1`）后方，且必须拉高 **`GPIO 5`** 才会给 ML307 上电。请先用 `esptool` 备份原厂 4MB 固件，再刷入本仓库的纯净透传固件 [`esp32c3-ml307-bridge.ino.merged.bin`](firmware/esp32c3-ml307-bridge/prebuilt/esp32c3-ml307-bridge.ino.merged.bin)（实测空闲噪音 `0 bytes`）。
   - **关于不带 ESP32 的纯 ML307A USB 板**：如果板子直接引出模组原生 USB（无 USB-UART 芯片），在 Linux/Windows 下更简洁，但在 **macOS 上可能无法免驱出串口**；Mac 用户优先选带 ESP32-C3 或 CH340/CP2102 串口芯片的版本。

4. **严禁带电热插拔 SIM 卡**
   - 4G 模组卡槽大多不支持热插拔。插拔 SIM 卡（尤其是厚度略厚的可写 eSIM 实体卡如 BeeSIM）务必**先拔掉 USB 断电，卡槽对正插紧后再上电**，防止识别失败或触点偏移触发 `SIM_VCC` 短路保护导致模组无法启动。

5. **海外卡软件 VoWiFi 两个前置条件**
   - **运营商侧已开通**：美卡（T-Mobile / Ultra Mobile / Mint 等）需先在官网或 App 填写 E911 紧急地址并打开 Wi-Fi Calling，ePDG 才会放行。
   - **代理必须支持 UDP**：ePDG 隧道使用 **IKEv2/IPsec（UDP 500 / 4500）**，纯 HTTP 代理不通；M-SMS 支持为每张卡单独配置支持 **UDP ASSOCIATE** 的 `socks5://host:port` 代理。

6. **天线间距与串口号漂移**
   - 多个 4G 模组紧挨插在 Hub 上会产生射频互扰，建议使用带延长线的外置天线拉开距离。
   - 设备重插或重启后 `/dev/cu.usbmodem*` / `/dev/ttyUSB*` 序号会变化，M-SMS 自动按 **ICCID** 绑定卡槽，无需手动维护端口号。

---

## 安装与使用

### macOS 桌面应用（推荐）

1. 前往 [Releases](https://github.com/ruoxiweb/M-SMS/releases) 下载 `M-SMS-v0.3.0-darwin-arm64.dmg`（Apple Silicon）或 `M-SMS-v0.3.0-darwin-x86_64.dmg`（Intel）。
2. 将 **M-SMS.app** 拖入 **应用程序（Applications）**。
3. 开源版本采用本地 Ad-hoc 签名，首次打开若提示无法验证开发者，执行一次以下命令即可：
   ```bash
   xattr -cr /Applications/M-SMS.app
   ```
4. 启动 **M-SMS**；关闭主窗口后程序会继续在顶部菜单栏静默运行，保证 24 小时短信转发。

### Windows 单文件版（免安装、零依赖）

前往 [Releases](https://github.com/ruoxiweb/M-SMS/releases) 下载 `msms-windows-amd64.exe`（或 `msms-windows-arm64.exe`）：

- 直接双击运行 `msms-windows-amd64.exe`：自动识别所有 `COM*` 串口 4G 模组与 Windows 原生 PC/SC 智能卡读卡器（`winscard.dll`），并自动在浏览器打开 `http://127.0.0.1:8787` 管理台。
- 若作为后台服务运行（不自动弹浏览器、允许局域网访问）：
  ```powershell
  .\msms-windows-amd64.exe --addr 0.0.0.0:8787 --db .\msms.db --open=false
  ```

### Linux / 树莓派 / NAS 无头模式

在 [Releases](https://github.com/ruoxiweb/M-SMS/releases) 下载 `msms-linux-amd64` 或 `msms-linux-arm64`：

```bash
chmod +x msms-linux-arm64
./msms-linux-arm64 --addr 0.0.0.0:8787 --db ./msms.db
# 浏览器打开 http://<主机IP>:8787
```

### 刷写 ESP32-C3 + ML307 透传固件

先备份原厂 4MB 固件，再刷入预编译的纯净透传固件：

```bash
# 1. 备份原厂固件（便于随时还原）
esptool --chip esp32c3 --port /dev/cu.usbmodem14101 read-flash 0x0 0x400000 factory_backup.bin

# 2. 刷入 M-SMS 纯净透传固件
esptool --chip esp32c3 --port /dev/cu.usbmodem14101 --baud 921600 \
  write-flash -z 0x0 firmware/esp32c3-ml307-bridge/prebuilt/esp32c3-ml307-bridge.ino.merged.bin
```

引脚定义与自行编译说明见 [`firmware/esp32c3-ml307-bridge/README.md`](firmware/esp32c3-ml307-bridge/README.md)。

### 从源码构建（macOS）

```bash
chmod +x scripts/build-macos-dmg.sh
./scripts/build-macos-dmg.sh
# 生成 dist/M-SMS.app 和 dist/M-SMS-v0.3.0-darwin-arm64.dmg
```

---

## 路线图

### 已实现（`v0.3`）

- [x] 1～N 个 USB 4G 模组与 macOS PC/SC 读卡器热插拔自动识别，按 ICCID 持久绑定
- [x] 4G VoLTE 短信引擎（UCS2 / GSM-7 PDU 编解码、长短信拼接、验证码提取、主动发短信）
- [x] 纯用户态软件 VoWiFi 实网验证通过（IPv6 双栈 IKEv2/ESP + 内层 3GPP `sec-agree` IPsec + 用户态 SIP/TCP + 残留绑定自动清理 + 号码自动回填）
- [x] 海外卡智能蜂窝切换（VoWiFi 正常自动 `AT+CFUN=4` 关蜂窝；异常重试 3 次失败后恢复无数据蜂窝漫游兜底）
- [x] 多渠道转发（Telegram、飞书、企业微信、钉钉、Bark、Webhook）+ 定时每日在网状态报告 & 设备上线/离线推送
- [x] 原生 SwiftUI macOS 应用（菜单栏弹窗 + 系统通知）、Windows 单文件版（原生 `winscard.dll` PC/SC + 自动打开 Web UI）与 Linux 无头服务端
- [x] 开源 ESP32-C3 + ML307 纯净透传固件

### 未来计划

- [ ] **更多转发渠道**：邮件（SMTP）、Slack、Pushover、Gotify 与自定义转发模板
- [ ] **eSIM 与 SIM 工具**：集成 `lpac` 管理实体 eSIM 卡（BeeSIM / 9eSIM / 5ber），支持 USSD 查余额/流量
- [ ] **VoWiFi 增强**：扩充更多海外运营商预设、支持 VoWiFi 主动发短信与来电提醒转发
- [ ] **跨平台与分发**：官方 Homebrew Cask 源、Docker 镜像（NAS / 树莓派）、Windows 系统托盘模式与 Linux `pcscd` 支持
- [ ] **交互与安全**：联系人对话视图、短信导出/备份、远程 Web UI 访问鉴权

---

## 参考与致谢开源项目

M-SMS 的纯用户态 VoWiFi / IMS 协议栈实现参考并受益于以下优秀开源项目，特此致谢：

- **[GoodBoyboy666/OpenVoWiFi](https://github.com/GoodBoyboy666/OpenVoWiFi)**（MIT）— 纯用户态 ESP 隧道、RFC 3329 `ipsec-3gpp`（`sec-agree`）内层传输模式 IPsec 以及轻量用户态 SIP/TCP 架构思路。
- **[damonto/ims-go](https://github.com/damonto/ims-go)** — 完整的 Go 语言 3GPP IMS / VoWiFi 协议与运营商注册行为参考。
- **[pagecat/vowifi_gateway](https://github.com/pagecat/vowifi_gateway)** — 美国 T-Mobile VoWiFi 短信收发及 6 字节 `RP-ACK`（`SMS-DELIVER-REPORT`）回包路由参考。
- **[selvakn/gsm-sip-bridge](https://github.com/selvakn/gsm-sip-bridge)** — 3GPP TS 33.203 `sec-agree` 与 IMS SIP 协议参考。

---

## 开源协议

[MIT](LICENSE)
