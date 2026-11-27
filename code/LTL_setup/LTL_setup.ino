#include <ESP8266WiFi.h>
#include <Wire.h>
#include "credentials.h"

// LTL Setup Sketch
// Flash once to check the SHT40 sensor, read the ESP MAC address, and scan nearby WiFi networks.
// Also verifies WiFi credentials by attempting a real connection.
// Output is read by ltl_programmer.py to configure the production firmware.
// Serial: 115200 baud. Output ends with SETUP_DONE.

#define SHT40_ADDR 0x44  // on the sensor island: SDA = GPIO12, SCL = GPIO14

// Send one command, then read two CRC-checked 16-bit words; false on NACK or CRC error
bool sht40_cmd(uint8_t cmd, uint16_t &a, uint16_t &b) {
  Wire.beginTransmission(SHT40_ADDR);
  Wire.write(cmd);
  if (Wire.endTransmission() != 0) return false;
  delay(10);  // longest command (0xFD measurement) takes 8.3 ms
  uint8_t d[6];
  if (Wire.requestFrom(SHT40_ADDR, 6) != 6) return false;
  for (int i = 0; i < 6; i++) d[i] = Wire.read();
  for (int w = 0; w < 6; w += 3) {  // Sensirion CRC-8: poly 0x31, init 0xFF
    uint8_t crc = 0xFF;
    for (int i = 0; i < 2; i++) {
      crc ^= d[w + i];
      for (int k = 0; k < 8; k++) crc = (crc & 0x80) ? (crc << 1) ^ 0x31 : crc << 1;
    }
    if (crc != d[w + 2]) return false;
  }
  a = (d[0] << 8) | d[1];
  b = (d[3] << 8) | d[4];
  return true;
}

void setup() {
  Serial.begin(115200);
  delay(500);  // Let serial port stabilise after boot

  Serial.println("DBG:START");

  // MAC address
  Serial.println("DBG:WIFI_MODE");
  WiFi.mode(WIFI_STA);
  Serial.print("MAC:");
  Serial.println(WiFi.macAddress());

  // SHT40: serial number + one measurement. Format: SHT40:<serial hex>|<°C>|<%RH>
  Serial.println("DBG:SHT40");
  Wire.begin(12, 14);
  uint16_t s1, s2, rawT, rawRH;
  if (!sht40_cmd(0x89, s1, s2) || !sht40_cmd(0xFD, rawT, rawRH)) {
    Serial.println("SHT40:NOT_FOUND");
  } else {
    char line[48];
    snprintf(line, sizeof(line), "SHT40:%04X%04X|%.2f|%.1f", s1, s2,
             -45.0 + 175.0 * rawT / 65535.0, constrain(-6.0 + 125.0 * rawRH / 65535.0, 0.0, 100.0));
    Serial.println(line);
  }

  // WiFi scan (passive scan — no connection yet)
  Serial.println("DBG:WIFI_SCAN");
  int n = WiFi.scanNetworks();
  if (n == 0) {
    Serial.println("WIFI:NONE");
  } else {
    for (int i = 0; i < n; i++) {
      // Format: WIFI:SSID|BSSID|channel|RSSI
      Serial.print("WIFI:");
      Serial.print(WiFi.SSID(i));
      Serial.print("|");
      Serial.print(WiFi.BSSIDstr(i));
      Serial.print("|");
      Serial.print(WiFi.channel(i));
      Serial.print("|");
      Serial.println(WiFi.RSSI(i));
    }
  }

  // WiFi connection test using credentials from credentials.h
  Serial.println("DBG:WIFI_CONNECT");
  WiFi.begin(ssid, password);
  unsigned long start = millis();
  while (WiFi.status() != WL_CONNECTED && millis() - start < 15000) {
    delay(100);
  }
  if (WiFi.status() == WL_CONNECTED) {
    Serial.println("WIFI_OK");
  } else {
    Serial.println("WIFI_FAIL");
  }
  WiFi.disconnect(true);

  Serial.println("SETUP_DONE");
}

void loop() {}  // nothing to do after setup
