/*
 * M-SMS Transparent USB-UART Bridge for ESP32-C3 + ML307 (ML307Y / ML307A / ML307R)
 *
 * Pinout (verified on ESP32-C3 + ML307Y board):
 *   - GPIO 4 : UART1 RX  (connects to ML307 TX)
 *   - GPIO 3 : UART1 TX  (connects to ML307 RX)
 *   - GPIO 5 : MODEM_EN  (HIGH = power on, LOW 1200ms -> HIGH = hard power cycle)
 *   - GPIO 8 : LED       (active LOW, brief flash on UART activity)
 *
 * Features:
 *   - 100% silent boot: no Wi-Fi, no web server, no debug log pollution
 *   - Zero-latency full-duplex USB-CDC <-> UART1 transparent forwarding (115200 8N1)
 *   - Two optional host control commands (intercepted only on exact prefix match):
 *       AT#MSMS_INFO        -> returns bridge metadata & pinout
 *       AT#MSMS_HARD_RESET  -> hard power-cycles ML307 via GPIO 5 (LOW 1200ms -> HIGH)
 */

#include <Arduino.h>

static constexpr int PIN_MODEM_RX = 4;
static constexpr int PIN_MODEM_TX = 3;
static constexpr int PIN_MODEM_EN = 5;
static constexpr int PIN_LED      = 8;

static constexpr uint32_t MODEM_BAUD      = 115200;
static constexpr size_t   UART_BUF_SIZE   = 4096;
static constexpr uint32_t LED_BLINK_MS    = 25;

// Magic prefix for bridge-local commands (never collides with standard 3GPP AT/PDU/APDU)
static const char* MAGIC_PREFIX = "AT#MSMS_";
static constexpr size_t MAGIC_PREFIX_LEN = 8;

static char     cmdBuf[48];
static size_t   cmdLen = 0;
static bool     inMagicCmd = false;
static uint32_t lastPrefixMs = 0;

static uint32_t ledOffAt = 0;
static bool     ledIsOn  = false;

static void pulseLed() {
  if (!ledIsOn) {
    digitalWrite(PIN_LED, LOW); // active LOW
    ledIsOn = true;
  }
  ledOffAt = millis() + LED_BLINK_MS;
}

static void serviceLed() {
  if (ledIsOn && (int32_t)(millis() - ledOffAt) >= 0) {
    digitalWrite(PIN_LED, HIGH);
    ledIsOn = false;
  }
}

static void hardResetModem() {
  digitalWrite(PIN_LED, LOW);
  digitalWrite(PIN_MODEM_EN, LOW);
  delay(1200);
  digitalWrite(PIN_MODEM_EN, HIGH);
  // Drain stale bytes during power transition
  while (Serial1.available() > 0) {
    Serial1.read();
  }
  digitalWrite(PIN_LED, HIGH);
  ledIsOn = false;
}

static void handleMagicCommand(const char* line) {
  if (strcmp(line, "AT#MSMS_INFO") == 0) {
    Serial.print("\r\n+MSMS: bridge=esp32c3,ver=1.0.1,rx=4,tx=3,en=5,baud=115200\r\nOK\r\n");
  } else if (strcmp(line, "AT#MSMS_HARD_RESET") == 0) {
    Serial.print("\r\n+MSMS: resetting_modem\r\n");
    Serial.flush();
    hardResetModem();
    Serial.print("OK\r\n");
  } else if (strcmp(line, "AT#MSMS_DIAG") == 0) {
    Serial.print("\r\n+MSMS_DIAG: begin\r\n");
    Serial1.end();
    pinMode(PIN_MODEM_RX, INPUT);
    int rxLevel = digitalRead(PIN_MODEM_RX);
    Serial.printf("+MSMS_DIAG: gpio4_rx_level=%d gpio5_en_level=%d\r\n", rxLevel, digitalRead(PIN_MODEM_EN));
    const uint32_t bauds[] = {115200, 9600, 57600, 38400, 19200, 230400, 460800, 921600};
    for (size_t i = 0; i < sizeof(bauds) / sizeof(bauds[0]); i++) {
      Serial1.begin(bauds[i], SERIAL_8N1, PIN_MODEM_RX, PIN_MODEM_TX);
      delay(30);
      while (Serial1.available()) Serial1.read();
      Serial1.print("AT\r\n");
      delay(120);
      int n = Serial1.available();
      if (n > 0) {
        Serial.printf("+MSMS_DIAG: baud=%lu rx_bytes=%d hex=", (unsigned long)bauds[i], n);
        for (int k = 0; k < n && k < 32; k++) {
          Serial.printf("%02X", (uint8_t)Serial1.read());
        }
        Serial.print("\r\n");
      }
      Serial1.end();
    }
    Serial1.begin(MODEM_BAUD, SERIAL_8N1, PIN_MODEM_RX, PIN_MODEM_TX);
    Serial.print("OK\r\n");
  } else {
    // Unknown AT#MSMS_* command -> forward as-is to modem
    Serial1.write((const uint8_t*)line, strlen(line));
    Serial1.write('\r');
  }
}

static void flushCmdBufToModem() {
  if (cmdLen > 0) {
    Serial1.write((const uint8_t*)cmdBuf, cmdLen);
    cmdLen = 0;
  }
  inMagicCmd = false;
}

static void processUsbByte(uint8_t b) {
  if (inMagicCmd) {
    if (b == '\r' || b == '\n') {
      cmdBuf[cmdLen] = '\0';
      if (cmdLen > 0) {
        handleMagicCommand(cmdBuf);
      }
      cmdLen = 0;
      inMagicCmd = false;
      return;
    }
    if (cmdLen < sizeof(cmdBuf) - 1) {
      cmdBuf[cmdLen++] = (char)b;
    } else {
      // Too long to be a magic command; flush transparently
      flushCmdBufToModem();
      Serial1.write(b);
    }
    return;
  }

  // Only buffer while bytes match MAGIC_PREFIX ("AT#MSMS_")
  if (cmdLen < MAGIC_PREFIX_LEN && b == (uint8_t)MAGIC_PREFIX[cmdLen]) {
    cmdBuf[cmdLen++] = (char)b;
    lastPrefixMs = millis();
    if (cmdLen == MAGIC_PREFIX_LEN) {
      inMagicCmd = true;
    }
    return;
  }

  // Prefix mismatch: flush any buffered prefix bytes immediately (0ms latency for normal AT)
  if (cmdLen > 0) {
    Serial1.write((const uint8_t*)cmdBuf, cmdLen);
    cmdLen = 0;
    // Re-check if current byte starts a fresh prefix ('A')
    if (b == (uint8_t)MAGIC_PREFIX[0]) {
      cmdBuf[cmdLen++] = (char)b;
      lastPrefixMs = millis();
      return;
    }
  }

  Serial1.write(b);
}

void setup() {
  pinMode(PIN_LED, OUTPUT);
  digitalWrite(PIN_LED, HIGH); // LED off

  Serial.setRxBufferSize(UART_BUF_SIZE);
  Serial.begin(MODEM_BAUD);

  Serial1.setRxBufferSize(UART_BUF_SIZE);
  Serial1.begin(MODEM_BAUD, SERIAL_8N1, PIN_MODEM_RX, PIN_MODEM_TX);

  pinMode(PIN_MODEM_EN, OUTPUT);
  digitalWrite(PIN_MODEM_EN, HIGH); // Keep ML307 powered on
}

void loop() {
  bool active = false;

  // USB Host -> ML307 Modem
  while (Serial.available() > 0) {
    uint8_t b = (uint8_t)Serial.read();
    processUsbByte(b);
    active = true;
  }

  // Flush partial prefix after 15ms so slow interactive typing gets immediate echo
  if (cmdLen > 0 && !inMagicCmd && (millis() - lastPrefixMs) > 15) {
    flushCmdBufToModem();
  }

  // ML307 Modem -> USB Host (chunked for throughput)
  uint8_t rxBuf[256];
  int avail = Serial1.available();
  if (avail > 0) {
    int toRead = avail > (int)sizeof(rxBuf) ? (int)sizeof(rxBuf) : avail;
    int n = Serial1.readBytes(rxBuf, toRead);
    if (n > 0) {
      Serial.write(rxBuf, n);
      active = true;
    }
  }

  if (active) {
    pulseLed();
  }
  serviceLed();
}
