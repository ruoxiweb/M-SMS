# M-SMS Hardware Selection Guide

M-SMS supports mixing **4G cellular USB modules** (for domestic/roaming SIMs) and **USB PC/SC smart card readers** (for overseas SIMs using Software Wi-Fi Calling / VoWiFi) on the same powered USB Hub.

## 1. Cellular 4G Modules (Domestic / Roaming SMS + Optional VoWiFi Auth)

| Module | Platform | VoLTE / China Telecom SMS | `AT+CSIM` / `CCHO` (VoWiFi Auth) | macOS Native Serial | Recommended Use |
| :--- | :--- | :---: | :---: | :---: | :--- |
| **Quectel EG25-G** (Full / Voice) | Qualcomm MDM9607 (Cat 4 Global) | Yes | Yes | Via USB-UART board or Linux VM | Global all-rounder |
| **Quectel EC25-CN** (Full / Voice) | Qualcomm MDM9x07 (Cat 4 CN) | Yes | Yes | Via USB-UART board or Linux VM | Best value for all CN carriers (incl. China Telecom) |
| **OneMO ML307A-DSLN** + ESP32-C3 Bridge | ASR1606 (Cat 1 Voice/VoLTE) | **Yes (`AT+CAVIMS: 1`)** | **Yes (`AT+CSIM/CCHO/CGLA`)** | **Yes (Native USB-CDC)** | **Best budget all-rounder (CN all-carrier VoLTE SMS + VoWiFi auth)** |
| **OneMO ML307Y-DL** + ESP32-C3 Bridge | Cat 1 bis (Data Lite) | No (`-DL` data-only) | **Yes (`AT+CSIM/CCHO/CGLA`)** | **Yes (Native USB-CDC)** | Low-cost overseas VoWiFi SIM auth / non-VoLTE SMS |

> **Warning on Data-Only Variants**: China Telecom 4G SMS requires VoLTE/IMS. Avoid data-only (`纯数据版`) SKUs if you plan to insert a China Telecom SIM card.

## 2. USB Smart Card Readers (Best for Pure Overseas VoWiFi)

If an overseas SIM card only needs **Software Wi-Fi Calling (VoWiFi)** and never connects to local cellular towers, a standard PC/SC CCID USB smart card reader (e.g., **ACR38U / ACR39U / OmniKey 3121**, with a full-size SIM adapter) is strongly recommended:

- Zero RF heat or antenna interference
- `< 50mA` power draw (no strain on USB Hubs)
- Native driverless PC/SC support on both macOS (`PCSC.framework`) and Linux (`pcscd`)
- Fast, reliable APDU execution for EAP-AKA authentication and eSIM profile management (`lpac`)

## 3. Powered USB Hub

Each 4G cellular module can draw **1.5A–2.0A peak current** during network registration and transmission. Always use an **externally powered USB Hub (12V 3A–5A)** when connecting 2 or more 4G modules.
