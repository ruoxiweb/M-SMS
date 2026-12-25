# ESP32-C3 + ML307 Transparent USB-UART Bridge

Replaces the stock Wi-Fi/Web firmware on ESP32-C3 + ML307 (ML307Y / ML307A / ML307R) boards with a silent, zero-latency USB-UART bridge for **M-SMS**.

## Verified Pinout

| Signal | ESP32-C3 GPIO | Notes |
| :--- | :---: | :--- |
| Modem RX (ESP32 RX) | `GPIO 4` | Connected to ML307 TX (`115200 8N1`) |
| Modem TX (ESP32 TX) | `GPIO 3` | Connected to ML307 RX (`115200 8N1`) |
| Modem Power Enable (`EN`) | `GPIO 5` | `HIGH` = ON, `LOW` 1200ms → `HIGH` = hard power cycle |
| Status LED | `GPIO 8` | Active LOW, flashes briefly on UART traffic |

## Host Bridge Commands

All standard 3GPP AT commands, PDU SMS frames, and `AT+CSIM` APDU commands are forwarded transparently. Two optional local control commands are intercepted by the bridge:

- `AT#MSMS_INFO` → returns `+MSMS: bridge=esp32c3,ver=1.0.0,rx=4,tx=3,en=5,baud=115200` + `OK`
- `AT#MSMS_HARD_RESET` → power-cycles the ML307 modem via `GPIO 5` and returns `OK`

## Build & Flash (`arduino-cli`)

```bash
arduino-cli compile \
  --fqbn esp32:esp32:esp32c3:CDCOnBoot=cdc,FlashSize=4M \
  firmware/esp32c3-ml307-bridge

arduino-cli upload \
  -p /dev/cu.usbmodem14101 \
  --fqbn esp32:esp32:esp32c3:CDCOnBoot=cdc,FlashSize=4M \
  firmware/esp32c3-ml307-bridge
```
