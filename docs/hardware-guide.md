# M-SMS Hardware Selection Guide

> See also the full hardware selection, model comparison, and pitfalls guide in [README.md](../README.md#hardware-selection-guide) ([简体中文](../README.zh-CN.md#硬件选型指南)).

## Quick Matrix

| Hardware | Platform | VoLTE / IMS SMS (CN All-Carrier) | VoWiFi APDU Auth | macOS Native Driverless | Best For |
| :--- | :--- | :---: | :---: | :---: | :--- |
| **OneMO `ML307A-DSLN`** + ESP32-C3 Bridge | ASR1606 (Cat.1 Voice) | **Yes (`+CAVIMS: 1`)** | **Yes (`AT+CSIM/CCHO/CGLA`)** | **Yes (USB-CDC)** | **Best budget all-rounder** (CN all-carrier VoLTE SMS + VoWiFi auth) |
| **USB PC/SC Reader** (`ACR38U` / `ACR39U` / `OmniKey 3121`) | CCID Smart Card | No (no cellular RF) | **Yes (Native PC/SC)** | **Yes (`PCSC.framework`)** | **Best for pure overseas VoWiFi** (`<50mA`, zero heat) |
| **OneMO `ML307Y-DL`** + ESP32-C3 Bridge | Cat.1 bis (Data Lite) | **No (`-DL` strips IMS)** | **Yes (`AT+CSIM/CCHO/CGLA`)** | **Yes (USB-CDC)** | Overseas VoWiFi SIM auth (`AT+CFUN=4`) / non-VoLTE SMS only |
| **Quectel `EG25-G`** (Full / Voice) | Qualcomm MDM9607 (Cat.4 Global) | **Yes** | **Yes** | No (needs USB-UART board or Linux) | Global cellular roaming + VoWiFi |
| **Quectel `EC25-CN`** (Full / Voice) | Qualcomm MDM9x07 (Cat.4 CN) | **Yes** | **Yes** | No (needs USB-UART board or Linux) | Linux / soft-router hosts (CN all-carrier) |

## Key Hardware Rules

- **No Data-Only / `-DL` SKUs for VoLTE SIMs**: China Telecom and many China Unicom 4G lines require VoLTE/IMS to receive SMS. Avoid data-only SKUs (`ML307Y-DL`, `EC20` data-only, `EC200MCNLF`, `EG25GLGD` cost-down data-only).
- **Powered USB Hub (12V 3A–5A)**: Each 4G module draws up to **1.5A–2.0A peak**. Unpowered hubs cause 5V brownouts where ESP32 stays alive while the ML307 modem silently hangs (blue `NET` LED off).
- **No SIM Hot-Swap**: Always disconnect USB power before swapping SIM / eSIM cards.
- **ESP32-C3 + ML307 Pinout**: `GPIO 4` (Modem RX), `GPIO 3` (Modem TX), `GPIO 5` (`MODEM_EN`, HIGH = ON, LOW 1.2s → HIGH = hard reset), `GPIO 8` (LED, active LOW). Always back up factory 4 MB flash before flashing the M-SMS bridge firmware.
