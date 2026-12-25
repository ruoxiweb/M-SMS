<p align="center">
  <img src="desktop/macos/Assets/m-sms.png" width="112" height="112" alt="M-SMS App Icon" />
</p>

<h1 align="center">M-SMS</h1>

<p align="center">
  A modern, cross-platform <strong>multi-SIM 4G SMS &amp; Software Wi-Fi Calling (VoWiFi)</strong> gateway with a 100% native macOS SwiftUI Menu Bar app and embedded Web UI.
</p>

## Highlights

- **Plug-and-Play 1 to N SIM Slots**: Auto-discover USB 4G modules & USB PC/SC smart card readers over a powered USB Hub, persistently bound by SIM ICCID.
- **4G Cellular VoLTE SMS Engine**: Standard 3GPP AT protocol (ML307A-DSLN, Quectel EC25/EG25-G/EC200U, Air780E, etc.) with full PDU decoding (UCS2 Chinese, GSM-7, multipart UDH reassembly), automatic OTP extraction, and outgoing SMS.
- **Pure-Userspace Software Wi-Fi Calling (Route A)**: Runs **without root/sudo or Linux VMs** — EAP-AKA / EAP-AKA' (via `AT+CSIM` or native macOS `PCSC.framework` readers) → per-SIM SOCKS5 UDP proxy → IKEv2/IPsec ePDG tunnel → userspace ESP → IMS SIP `REGISTER` & `SIP MESSAGE` (`3GPP RP-DATA` / `RP-ACK`).
- **Multi-Channel Forwarding**: Telegram Bot, Feishu, WeCom, DingTalk, Bark (iOS), and custom Webhooks with per-SIM & keyword routing rules.
- **100% Pure SwiftUI Native macOS `.app` + Menu Bar Popover**: Lightweight (~12 MB) pure SwiftUI (`NavigationSplitView` vibrancy sidebar + `MenuBarExtra` popover showing latest SMS with 1-click Copy OTP + native macOS Notifications + Launch at Login), with zero WebView overhead. Also ships an embedded React Web UI for Linux/Docker/remote browser access.
- **Open-Source ESP32-C3 Bridge Firmware**: Included in [`firmware/esp32c3-ml307-bridge`](firmware/esp32c3-ml307-bridge) to turn ESP32-C3 + ML307 boards into silent, driverless macOS USB AT modems.

## Installation (macOS)

### Option 1: Download DMG from GitHub Releases (Free, Zero-Cost Plan A)

1. Download `M-SMS-v0.2.0-darwin-arm64.dmg` (Apple Silicon) or `x86_64.dmg` (Intel) from Releases.
2. Drag **M-SMS.app** into **Applications**.
3. Because this open-source release is unsigned (ad-hoc signed), run once if macOS Gatekeeper warns on first launch:
   ```bash
   xattr -cr /Applications/M-SMS.app
   ```
4. Launch **M-SMS** — close the window anytime to keep it running in the top Menu Bar.

### Option 2: Headless Server (Linux / Raspberry Pi / macOS CLI)

```bash
./msms --addr 0.0.0.0:8787 --db ./msms.db
# Open http://<host>:8787 in any browser
```

## Build From Source (macOS)

```bash
chmod +x scripts/build-macos-dmg.sh
./scripts/build-macos-dmg.sh
# Outputs dist/M-SMS.app and dist/M-SMS-v0.2.0-darwin-arm64.dmg
```

## Repository Layout

```text
M-SMS/
├── backend/                    # Go core (AT/PCSC, PDU, VoWiFi IKEv2/ESP/IMS, Forwarders, SQLite)
├── frontend/                   # React + TypeScript + Tailwind UI (embedded via go:embed)
├── desktop/macos/              # Native macOS AppKit Menu Bar + WKWebView shell & icon generator
├── firmware/                   # Open-source ESP32-C3 + ML307 transparent USB-UART bridge firmware
├── packaging/homebrew/         # Homebrew Cask template (m-sms.rb)
├── scripts/                    # One-click macOS .app + .dmg packaging script
└── docs/                       # Hardware selection & VoWiFi carrier guide
```
