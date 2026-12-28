<p align="center">
  <img src="desktop/macos/Assets/m-sms.png" width="96" height="96" alt="M-SMS App Icon" />
</p>

<h1 align="center">M-SMS</h1>

<p align="center">
  Multi-SIM 4G SMS &amp; Software Wi-Fi Calling (VoWiFi) gateway with a native macOS SwiftUI Menu Bar app and embedded Web UI.
</p>

<p align="center">
  <strong>English</strong> | <a href="README.zh-CN.md">简体中文</a>
</p>

---

## Features

- **1 to N SIM Slots, Plug-and-Play**: Auto-discovers USB 4G modems and USB PC/SC smart card readers over a powered USB Hub, persistently bound by SIM ICCID (port numbers can change without losing config).
- **4G VoLTE SMS Engine**: Standard 3GPP AT protocol with full PDU decoding (UCS2 Chinese, GSM-7, multipart UDH reassembly), automatic OTP extraction, and outgoing SMS.
- **Userspace Software Wi-Fi Calling (VoWiFi)**: Verified live on **T-Mobile US (`310-240`) / BeeSIM** with cellular RF completely off (`AT+CFUN=4`), running **without root, TUN/VPN, or a Linux VM** — EAP-AKA / EAP-AKA' (via `AT+CSIM` / `AT+CCHO` or native macOS `PCSC.framework`) → per-SIM SOCKS5 UDP proxy → dual-stack IPv4/IPv6 IKEv2/IPsec ePDG → outer ESP → **inner 3GPP TS 33.203 `sec-agree` (`ipsec-3gpp` AES-CBC + HMAC-SHA-1-96) + userspace SIP/TCP** → IMS `REGISTER`, stale-binding auto-cleanup, MSISDN auto-fill (`P-Associated-URI`), and `SIP MESSAGE` (`3GPP RP-DATA` + 6-byte `RP-ACK`).
- **Smart VoWiFi ↔ Cellular Radio Failover**: For overseas SIMs supporting both roaming and VoWiFi, automatically disables cellular RF (`AT+CFUN=4`) once VoWiFi registers, retries up to 3 times on tunnel drops, and falls back to **SMS-only cellular roaming (mobile data disabled)** if all 3 retries fail.
- **Multi-Channel Forwarding & Status Reports**: Telegram, Feishu, WeCom, DingTalk, Bark, and custom Webhooks with per-SIM/keyword routing, **scheduled daily online status reports**, **device connected/disconnected alerts**, and VoWiFi failover alerts.
- **Native macOS App + Headless Server**: Pure SwiftUI macOS `.app` (~12 MB, zero WebView overhead) with Menu Bar popover, 1-click Copy OTP, native notifications, and Launch at Login. Also ships a single-binary headless server with embedded React Web UI for Linux / Raspberry Pi / NAS.
- **Open-Source ESP32-C3 Bridge Firmware**: Included in [`firmware/esp32c3-ml307-bridge`](firmware/esp32c3-ml307-bridge) to turn ESP32-C3 + ML307 boards into silent, driverless macOS USB AT modems.

---

## Hardware Selection Guide

### Why This Architecture?

1. **Standard 4G modules do not natively support Wi-Fi Calling**: Common IoT modems (Quectel EC20/EC25/EG25-G, ML307, etc.) only implement cellular VoLTE/IMS and lack an ePDG/IWLAN stack. Android smart modules (e.g., SC20/SC600T) support native VoWiFi but are expensive, hot, and impractical for multi-SIM hubs.
   - **M-SMS solution**: Run the VoWiFi stack in userspace on the host; hardware only relays SIM APDU authentication (`AT+CSIM` or USB PC/SC).
2. **Quectel has no official macOS USB serial driver**: Plugging standard Quectel USB modules directly into macOS will not create `/dev/cu.*` AT ports (ECM mode only provides data, not AT commands). Running them on macOS requires a USB-UART carrier board or a Linux VM.

### Recommended Hardware & Why

#### 1. Domestic / All-Carrier 4G + VoWiFi: `ESP32-C3 + OneMO ML307A-DSLN` (with M-SMS Bridge Firmware)

Why we chose this board:
- **Driverless on macOS**: ESP32-C3 exposes native USB-Serial/JTAG (`/dev/cu.usbmodem*`) — zero drivers, no Linux VM required.
- **Full VoLTE / IMS SMS support**: Verified `ML307A-DSLN` (ASR1606, Cat.1 Voice) has `AT+CAVIMS: 1` and registers IMS (`+CIREG: 1,1,15`), reliably receiving SMS on China Mobile, China Unicom, and China Telecom (including SIMs that strictly require VoLTE/IMS).
- **Full SIM APDU passthrough**: Supports `AT+CSIM`, `AT+CCHO`, `AT+CGLA`, and `AT+CRSM` — works for overseas Software VoWiFi EAP-AKA authentication and eSIM tools (`lpac`).
- **Low cost, low power, low heat**: Cat.1 draws far less power and heat than Cat.4 modules (EC25/EG25-G), easing USB Hub power load.
- **Remote hardware reset**: Flashing our open-source bridge firmware adds `AT#MSMS_HARD_RESET`, toggling `GPIO 5` (LOW 1.2s → HIGH) to hard power-cycle a wedged modem remotely.

#### 2. Pure Overseas VoWiFi SIMs: USB PC/SC Smart Card Reader (`ACR38U` / `ACR39U` / `OmniKey 3121`)

If an overseas SIM (or physical eSIM card like BeeSIM / 9eSIM / 5ber) only needs Software Wi-Fi Calling and never connects to local cell towers, a $6–$10 PC/SC CCID reader with a full-size SIM adapter is **strictly better than a 4G modem**:
- Zero RF heat or antenna interference.
- `< 50 mA` power draw (virtually no load on USB Hubs).
- Native driverless support on macOS (`PCSC.framework`) and Linux (`pcscd`).
- Faster, more reliable APDU execution than serial `AT+CSIM`.

### Model Comparison

| Hardware | Platform / Class | VoLTE / IMS SMS (CN All-Carrier) | VoWiFi APDU Auth | macOS Native Driverless | Verdict |
| :--- | :--- | :---: | :---: | :---: | :--- |
| **OneMO `ML307A-DSLN`** + ESP32-C3 Bridge | ASR1606 (Cat.1 Voice) | **Yes** (`+CAVIMS: 1`) | **Yes** (`AT+CSIM/CCHO/CGLA`) | **Yes** (USB-CDC) | **Best all-rounder** — low cost, CN all-carrier VoLTE SMS + VoWiFi |
| **USB PC/SC Reader** (`ACR39U` / `ACR38U` / `OmniKey 3121`) | CCID Smart Card | No (no cellular RF) | **Yes** (Native PC/SC) | **Yes** (`PCSC.framework`) | **Best for pure overseas VoWiFi** — cheap, `<50mA`, zero heat |
| **OneMO `ML307Y-DL`** + ESP32-C3 Bridge | Cat.1 bis (Data Lite) | **No** (`-DL` strips IMS) | **Yes** (`AT+CSIM/CCHO/CGLA`) | **Yes** (USB-CDC) | **VoWiFi auth only** (`AT+CFUN=4` to disable RF) or non-VoLTE SIMs |
| **Quectel `EG25-G`** (Full / Voice) | Qualcomm MDM9607 (Cat.4 Global) | **Yes** | **Yes** | No (needs USB-UART board or Linux) | Global cellular roaming + VoWiFi; pricey, higher power/heat |
| **Quectel `EC25-CN`** (Full / Voice) | Qualcomm MDM9x07 (Cat.4 CN) | **Yes** | **Yes** | No (needs USB-UART board or Linux) | Solid choice on Linux / soft-router hosts |
| **Quectel `EC20` / `EC200A` / `EC200M` / `EG25GLGD`** (Data-only Dongles) | Mixed (ASR / Old Qualcomm / Cat.1) | **No / High risk** | Varies | No | **Avoid** — see pitfalls below |

---

## Pitfalls & Practical Notes

1. **Avoid Data-Only / `-DL` Modules for Domestic SIMs**
   - In real testing, `ML307Y-DL` (`ML307Y-DL-MBRH0S01`) attaches to 4G LTE cleanly (`+CEREG: 0,1`) with full signal, yet receives **zero SMS** on SIMs requiring VoLTE (China Telecom and many China Unicom lines) because `-DL` strips the IMS stack (`AT+CAVIMS?` returns error). Moving the exact same SIM to `ML307A-DSLN` registered IMS immediately (`+CIREG: 1,1,15`) and delivered all queued messages at once.
   - Many marketplace USB dongles advertise "Qualcomm 4G" while shipping data-only or non-Qualcomm SKUs (`EC20` data-only, `EC200MCNLF`, `EC200A` which is ASR not Qualcomm, `EG25GLGD` cost-down data-only) or DTU firmware that hides native AT ports. Always verify before buying: (a) supports VoLTE / SMS over IMS for regular phone SIMs, (b) exposes raw AT commands (`AT+CMGL`, `AT+CSIM`), and (c) has external antenna connectors (built-in PCB antennas degrade badly when stacked on a hub).

2. **Use an Externally Powered USB Hub (12V 3A–5A)**
   - A 4G module can pull **1.5A–2.0A peak current** during boot and network registration.
   - **Real pitfall**: Plugging two 4G boards (or a 4G board + an external SSD) into an unpowered or chained hub causes a 5V brownout — the low-power ESP32-C3 still lights its red PWR LED and replies to `AT#MSMS_INFO`, while the ML307 modem silently dies (blue `NET` LED stays off, zero `AT` response).
   - For 2+ 4G modules, always use a **12V 3A–5A externally powered USB Hub**. For VoWiFi-only cards, use PC/SC readers (`<50mA`) or run `AT+CFUN=4` on 4G modems to disable cellular RF.

3. **ESP32-C3 + ML307 Boards: Flash Clean Bridge Firmware (Do Not Erase Blindly)**
   - Stock vendor firmware spams Wi-Fi/Web logs over USB and prefixes AT lines with `Debug> `, breaking AT parsers.
   - **Do not wipe the ESP32 flash**: Mac USB connects to the ESP32-C3, which bridges UART1 (`GPIO 4` RX, `GPIO 3` TX, `115200 8N1`) to the ML307 and must drive **`GPIO 5` HIGH** to power on the modem. Back up the 4 MB factory flash first with `esptool`, then flash [`firmware/esp32c3-ml307-bridge/prebuilt/esp32c3-ml307-bridge.ino.merged.bin`](firmware/esp32c3-ml307-bridge/prebuilt/esp32c3-ml307-bridge.ino.merged.bin).
   - **ML307 boards without ESP32**: Boards wired directly to ML307's native USB work well on Linux/Windows, but may not enumerate a driverless serial port on macOS. For macOS, prefer boards with ESP32-C3 or a USB-UART chip (CH340/CP2102).

4. **Never Hot-Swap SIM Cards**
   - Always unplug USB power before inserting or removing SIMs (especially slightly thicker programmable eSIM cards like BeeSIM). Hot-swapping or misaligned insertion can prevent detection or trigger `SIM_VCC` protection and stop the modem from booting.

5. **Overseas VoWiFi Prerequisites**
   - **Carrier provisioning**: Enable Wi-Fi Calling on your carrier account/app first (US carriers like T-Mobile / Ultra Mobile / Mint require registering an E911 address before ePDG accepts connections).
   - **UDP proxy required**: IKEv2/IPsec ePDG uses **UDP 500 / 4500 (NAT-T)**. HTTP proxies will not work — configure a `socks5://host:port` proxy that supports **UDP ASSOCIATE** per SIM.

6. **RF Spacing & Port Drift**
   - Keep external antennas spaced apart when running multiple 4G modems on one hub to prevent RF interference.
   - Serial device names (`/dev/cu.usbmodem*`, `/dev/ttyUSB*`) change across replugs/reboots; M-SMS automatically binds slot settings by SIM **ICCID**.

---

## Installation

### macOS App (Recommended)

1. Download `M-SMS-v0.3.0-darwin-arm64.dmg` (Apple Silicon) or `M-SMS-v0.3.0-darwin-x86_64.dmg` (Intel) from [Releases](https://github.com/ruoxiweb/M-SMS/releases).
2. Drag **M-SMS.app** into **Applications**.
3. Since releases are ad-hoc signed, clear Gatekeeper quarantine once if macOS prompts on first launch:
   ```bash
   xattr -cr /Applications/M-SMS.app
   ```
4. Launch **M-SMS**. Closing the main window keeps it running in the top Menu Bar.

### Windows (Single Executable, Zero Dependencies)

Download `msms-windows-amd64.exe` (or `msms-windows-arm64.exe`) from [Releases](https://github.com/ruoxiweb/M-SMS/releases):

- Double-click `msms-windows-amd64.exe` — it starts the gateway, auto-discovers `COM*` 4G modems and native Windows PC/SC smart card readers (`winscard.dll`), and automatically opens `http://127.0.0.1:8787` in your browser.
- For headless/background mode without opening a browser:
  ```powershell
  .\msms-windows-amd64.exe --addr 0.0.0.0:8787 --db .\msms.db --open=false
  ```

### Headless Server (Linux / Raspberry Pi / macOS CLI)

Download `msms-linux-amd64` or `msms-linux-arm64` from [Releases](https://github.com/ruoxiweb/M-SMS/releases):

```bash
chmod +x msms-linux-arm64
./msms-linux-arm64 --addr 0.0.0.0:8787 --db ./msms.db
# Open http://<host>:8787
```

### Flash ESP32-C3 + ML307 Bridge Firmware

Back up stock firmware first, then flash the prebuilt silent bridge:

```bash
# 1. Backup factory 4MB flash
esptool --chip esp32c3 --port /dev/cu.usbmodem14101 read-flash 0x0 0x400000 factory_backup.bin

# 2. Flash M-SMS transparent bridge
esptool --chip esp32c3 --port /dev/cu.usbmodem14101 --baud 921600 \
  write-flash -z 0x0 firmware/esp32c3-ml307-bridge/prebuilt/esp32c3-ml307-bridge.ino.merged.bin
```

See [`firmware/esp32c3-ml307-bridge/README.md`](firmware/esp32c3-ml307-bridge/README.md) for pinout and build instructions.

### Build From Source (macOS)

```bash
chmod +x scripts/build-macos-dmg.sh
./scripts/build-macos-dmg.sh
# Outputs dist/M-SMS.app and dist/M-SMS-v0.3.0-darwin-arm64.dmg
```

---

## Roadmap

### Shipped (`v0.3`)

- [x] Auto-discovery for 1–N USB 4G modems & macOS PC/SC readers, bound by ICCID
- [x] 4G VoLTE SMS engine (UCS2 / GSM-7 PDU, multipart reassembly, OTP extraction, outgoing SMS)
- [x] Pure-userspace Software VoWiFi verified on real T-Mobile US / BeeSIM (IPv6 dual-stack IKEv2/ESP + inner 3GPP `sec-agree` IPsec + userspace SIP/TCP + stale-contact cleanup + MSISDN auto-fill)
- [x] Smart overseas VoWiFi ↔ cellular failover (auto `AT+CFUN=4` on VoWiFi OK; 3 retries → SMS-only no-data cellular roaming fallback)
- [x] Multi-channel forwarding (Telegram, Feishu, WeCom, DingTalk, Bark, Webhook) + scheduled daily online status reports & device online/offline alerts
- [x] Native SwiftUI macOS app (Menu Bar + Notifications), single-binary Windows (`winscard.dll` PC/SC + auto-open Web UI), & headless Linux binaries
- [x] Open-source ESP32-C3 + ML307 transparent USB-UART bridge firmware

### Planned

- [ ] **More Forwarding Channels**: Email (SMTP), Slack, Pushover, Gotify, and custom message templates
- [ ] **eSIM & SIM Management**: `lpac` integration for removable eSIM cards (BeeSIM / 9eSIM / 5ber) and USSD queries
- [ ] **VoWiFi Improvements**: More verified carrier presets, outgoing VoWiFi MO-SMS, and incoming call alerts
- [ ] **Cross-Platform & Packaging**: Official Homebrew Cask tap, Docker image (NAS / Raspberry Pi), Windows system tray mode, and Linux `pcscd` support
- [ ] **UI & Security**: Conversation thread view, SMS export/backup, and optional Web UI login for LAN/remote access

---

## References & Acknowledgments

M-SMS's userspace VoWiFi / IMS implementation learned from and was inspired by the following open-source projects:

- **[GoodBoyboy666/OpenVoWiFi](https://github.com/GoodBoyboy666/OpenVoWiFi)** (MIT) — Pure-userspace ESP tunnel, RFC 3329 `ipsec-3gpp` (`sec-agree`) inner transport-mode IPsec, and lightweight userspace SIP/TCP architecture.
- **[damonto/ims-go](https://github.com/damonto/ims-go)** — Comprehensive Go 3GPP IMS / VoWiFi protocol reference (registration, `reginfo` subscription, carrier IMS behaviors).
- **[pagecat/vowifi_gateway](https://github.com/pagecat/vowifi_gateway)** — T-Mobile US VoWiFi SMS-over-IP reference and 6-byte `RP-ACK` (`SMS-DELIVER-REPORT`) routing details.
- **[selvakn/gsm-sip-bridge](https://github.com/selvakn/gsm-sip-bridge)** — 3GPP TS 33.203 `sec-agree` & IMS SIP reference.

---

## License

[MIT](LICENSE)
