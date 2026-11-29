#include <ESP8266WiFi.h>
#include <WiFiUdp.h>
#include <EEPROM.h>
#include <Wire.h>
#include "credentials.h"

static_assert(net_mask >= 1 && net_mask <= 30,
    "net_mask in credentials.h must be between 1 and 30 (e.g. 24 for /24)");

// Convert CIDR prefix length to 4-octet subnet mask.
// net_mask is guaranteed 1–30 by static_assert above, so the shift is always defined.
// _subnet_bits must be declared here (global scope, before the IPAddress objects below).
constexpr uint32_t _subnet_bits = 0xFFFFFFFFu << (32 - net_mask);

// Room number — substituted by ltl_programmer.py (must be 1–254, used as IP last octet)
const int roomNumber = /*ROOM_NUMBER*/101;

// Voltage limit (~3.3V) — below this the TPS73733 drops out and the ESP nears brownout anyway.
// Stopping here also leaves a flat cell some margin to recover from a small solar cell (V5).
// ADC = Vbat * 10k/(39k+10k) * 1023 / 1.0V; calibrate per board, the ESP8266 ADC varies.
const int volt_limit = 690;

// Static IP (last octet = room number) — prefix from credentials.h
IPAddress staticIP(net_a, net_b, net_c, roomNumber);
IPAddress gateway (gw_a,  gw_b,  gw_c,  gw_d);
IPAddress subnet  ((_subnet_bits>>24)&0xFF, (_subnet_bits>>16)&0xFF,
                   (_subnet_bits>>8)&0xFF,   _subnet_bits&0xFF);
IPAddress dns     (dns_a, dns_b, dns_c, dns_d);

// Readings go as one UDP datagram to ltl_udp_bridge.py on the MQTT broker host (mqtt_server),
// which publishes them to MQTT and answers "OK". No TCP/MQTT handshakes on the sensor.
const uint16_t udp_port = 1885;

// Learned access point (BSSID + channel) in flash: connecting to it skips the channel scan.
// Written only when the AP changes (flash wear), so normally never after the first wake.
struct ApMemo { uint8_t magic, channel, bssid[6]; };
const uint8_t AP_MAGIC = 0xA5;
const unsigned long PINNED_TIMEOUT_MS = 1000;  // pinned connects take ~0.2-0.4 s; then fall back

// GPIO13 (ESP-12F pad 7, otherwise unused): HIGH from WiFi connected until the bridge answered.
// Scope timing marker together with the 3.3 V rail (power on/off).
#define MARK_PIN 13

// SHT40 temperature/humidity sensor on the board's sensor island (I2C address 0x44)
#define SDA_PIN 12
#define SCL_PIN 14
#define SHT40_ADDR 0x44
#define DONE 15

// Sensirion CRC-8 (poly 0x31, init 0xFF) over one 16-bit word
uint8_t sht_crc(const uint8_t *d) {
  uint8_t crc = 0xFF;
  for (int i = 0; i < 2; i++) {
    crc ^= d[i];
    for (int b = 0; b < 8; b++) crc = (crc & 0x80) ? (crc << 1) ^ 0x31 : crc << 1;
  }
  return crc;
}

// Read the result of a measurement started with 0xFD; false on NACK or CRC error
bool sht40_read(float &t, float &rh) {
  uint8_t d[6];
  if (Wire.requestFrom(SHT40_ADDR, 6) != 6) return false;
  for (int i = 0; i < 6; i++) d[i] = Wire.read();
  if (sht_crc(d) != d[2] || sht_crc(d + 3) != d[5]) return false;
  t  = -45.0f + 175.0f * ((d[0] << 8) | d[1]) / 65535.0f;
  rh = constrain(-6.0f + 125.0f * ((d[3] << 8) | d[4]) / 65535.0f, 0.0f, 100.0f);
  return true;
}

// Connect to WiFi: first to the learned AP, else a normal (scanning) connect.
// Returns 1 = pinned connect worked, 0 = normal connect, -1 = no WiFi (power already cut).
int setup_wifi() {
  WiFi.persistent(false);  // the SDK would otherwise rewrite its flash config when pinning changes
  WiFi.forceSleepWake();
  char hostname[11];
  sprintf(hostname, "sensor_%03d", roomNumber);
  WiFi.hostname(hostname);
  WiFi.config(staticIP, gateway, subnet, dns);

  ApMemo ap;
  EEPROM.begin(sizeof(ApMemo));
  EEPROM.get(0, ap);
  if (ap.magic == AP_MAGIC) {
    WiFi.begin(ssid, password, ap.channel, ap.bssid);
    if (WiFi.waitForConnectResult(PINNED_TIMEOUT_MS) == WL_CONNECTED) return 1;
    WiFi.disconnect();
  }
  WiFi.begin(ssid, password);
  if (WiFi.waitForConnectResult(5000) != WL_CONNECTED) {
    digitalWrite(DONE, HIGH);
    return -1;  // hardware cuts power immediately
  }
  ApMemo now = { AP_MAGIC, (uint8_t)WiFi.channel() };
  memcpy(now.bssid, WiFi.BSSID(), 6);
  if (memcmp(&now, &ap, sizeof(ApMemo)) != 0) {  // learn the new AP (rare flash write)
    EEPROM.put(0, now);
    EEPROM.commit();
  }
  return 0;
}

void setup() {
  WiFi.forceSleepBegin();
  Wire.begin(SDA_PIN, SCL_PIN);
  pinMode(DONE, OUTPUT);
  pinMode(MARK_PIN, OUTPUT);
}

void loop() {
  // Check battery voltage — power off immediately if below deep-discharge limit
  int adcValue = analogRead(A0);
  if (adcValue < volt_limit) {
    digitalWrite(DONE, HIGH);
    return;
  }
  // Start an SHT40 high-precision measurement (max 8.3 ms). It runs while WiFi connects;
  // the sensor holds the result until it is read.
  Wire.beginTransmission(SHT40_ADDR);
  Wire.write(0xFD);
  Wire.endTransmission();
  unsigned long measureStart = millis();

  int pinned = setup_wifi();
  if (pinned < 0) return;
  digitalWrite(MARK_PIN, HIGH);

  // WiFi takes far longer than the measurement; this is only a safety net.
  while (millis() - measureStart < 10) delay(1);

  // Datagram: room;temp;hum;adc;awake_ms;pinned;rssi  (temp/hum empty on a sensor bus/CRC error)
  // RSSI (dBm) is read from the WiFi stack: no extra radio traffic.
  char tempString[8] = "", humString[8] = "";
  float temperature, humidity;
  if (sht40_read(temperature, humidity)) {
    dtostrf(temperature, 1, 2, tempString);
    dtostrf(humidity, 1, 1, humString);
  }
  char msg[64];
  snprintf(msg, sizeof(msg), "%d;%s;%s;%d;%lu;%d;%d",
           roomNumber, tempString, humString, adcValue, millis(), pinned, (int)WiFi.RSSI());

  // Send, wait up to 100 ms for the bridge's "OK", send once more if it didn't come
  IPAddress bridge;
  bridge.fromString(mqtt_server);
  WiFiUDP udp;
  udp.begin(udp_port);
  for (int attempt = 0; attempt < 2; attempt++) {
    udp.beginPacket(bridge, udp_port);
    udp.write(msg);
    udp.endPacket();
    unsigned long sent = millis();
    while (millis() - sent < 100 && !udp.parsePacket()) delay(1);
    if (udp.available()) break;
  }
  digitalWrite(MARK_PIN, LOW);

  // Cut power to the entire circuit
  digitalWrite(DONE, HIGH);
}
