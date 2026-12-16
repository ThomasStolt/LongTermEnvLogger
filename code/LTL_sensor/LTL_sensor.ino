#include <ESP8266WiFi.h>
#include <WiFiUdp.h>
#include <EEPROM.h>
#include <Wire.h>
#include "credentials.h"
#if __has_include("fw_version.h")
#include "fw_version.h"   // written by the build (gitignored), e.g. #define FW_VERSION "5.0.0+12db532"
#endif
#ifndef FW_VERSION
#define FW_VERSION "0.0.0+dev"
#endif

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

// Readings go as one UDP datagram to the bridge (ltl-bridge) on the host named mqtt_server,
// which answers exactly "OK" (or "UPD" once OTA exists; treated like OK until then).
const uint16_t udp_port = 1885;

// Learned access point (BSSID + channel) in flash: connecting to it skips the channel scan.
// Written only when it changes (flash wear), so normally never after the first wake.
// weak = 1: this AP was below WEAK_RSSI when it was learned, so a weak pinned connect to it is not
// rescanned again (otherwise a room with only one, weak AP would scan on every wake).
struct ApMemo { uint8_t magic, channel, bssid[6], weak; };
const uint8_t AP_MAGIC = 0xA6;                 // 0xA5 = layout without "weak"; changed so old memos are relearned
// A pinned connect below this signal strength scans once for a better AP of the same network (the learned AP
// can be a far one: room 254 stayed four hours at -78 dBm instead of -54 dBm).
const int WEAK_RSSI = -75;
// Measured on board V5 (WPA2, -55..-66 dBm): a pinned connect takes 1.07-1.12 s from WiFi.begin().
// With 1000 ms it timed out every time and fell back to the 4 s normal connect.
const unsigned long PINNED_TIMEOUT_MS = 2000;
const unsigned long ACK_TIMEOUT_MS = 1500;     // how long to keep resending while the bridge's OK is missing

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
// Returns 1 = pinned connect worked, 0 = normal connect (pinned failed or no AP learned),
// 2 = pinned connect was weak, normal connect done to look for a better AP, -1 = no WiFi (power already cut).
int setup_wifi() {
  WiFi.persistent(false);  // the SDK would otherwise rewrite its flash config when pinning changes
  // No forceSleepBegin/forceSleepWake around the measurement any more (2026-12-11): it saved only a few ms
  // of radio current and is the suspected reason why the static IP was sometimes not in effect (see loop()).
  WiFi.mode(WIFI_STA);
  char hostname[11];
  sprintf(hostname, "sensor_%03d", roomNumber);
  WiFi.hostname(hostname);
  WiFi.config(staticIP, gateway, subnet, dns);

  ApMemo ap;
  EEPROM.begin(sizeof(ApMemo));
  EEPROM.get(0, ap);
  int result = 0;
  if (ap.magic == AP_MAGIC) {
    WiFi.begin(ssid, password, ap.channel, ap.bssid);
    if (WiFi.waitForConnectResult(PINNED_TIMEOUT_MS) == WL_CONNECTED) {
      if (ap.weak || WiFi.RSSI() >= WEAK_RSSI) return 1;
      result = 2;  // weak link to an AP that was strong when learned: look for a better one
    }
    WiFi.disconnect();
  }
  WiFi.begin(ssid, password);
  if (WiFi.waitForConnectResult(5000) != WL_CONNECTED) {
    digitalWrite(DONE, HIGH);
    return -1;  // hardware cuts power immediately
  }
  ApMemo now = { AP_MAGIC, (uint8_t)WiFi.channel() };
  memcpy(now.bssid, WiFi.BSSID(), 6);
  now.weak = WiFi.RSSI() < WEAK_RSSI;
  // Flash write only on a change. At most once per normal connect (a few per day), because a weak AP is
  // stored with weak = 1 and then not rescanned until a normal connect finds it strong again.
  if (memcmp(&now, &ap, sizeof(ApMemo)) != 0) {
    EEPROM.put(0, now);
    EEPROM.commit();
  }
  return result;
}

void setup() {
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
  // School (Meraki), 2026-12-11: most wakes connected but had no usable IP (the sensor's only frame was
  // "ARP who-has 6.129.81.137 tell 0.0.0.0", no DHCP) and nothing was sent; at home about 1 % of wakes were lost.
  // Set the static IP again if the stack does not use it; pinned + 10 in the datagram reports that it was needed.
  if (WiFi.localIP() != staticIP) {
    WiFi.config(staticIP, gateway, subnet, dns);
    pinned += 10;
  }
  digitalWrite(MARK_PIN, HIGH);

  // WiFi takes far longer than the measurement; this is only a safety net.
  while (millis() - measureStart < 10) delay(1);

  // Datagram: room;temp;hum;adc;awake_ms;pinned;rssi;bssid;channel;fw  (temp/hum empty on a sensor bus/CRC error)
  // RSSI (dBm), BSSID (12 hex digits) and channel come from the WiFi stack: no extra radio traffic.
  char tempString[8] = "", humString[8] = "";
  float temperature, humidity;
  if (sht40_read(temperature, humidity)) {
    dtostrf(temperature, 1, 2, tempString);
    dtostrf(humidity, 1, 1, humString);
  }
  const uint8_t *b = WiFi.BSSID();
  char apString[16];
  snprintf(apString, sizeof(apString), "%02X%02X%02X%02X%02X%02X;%d", b[0], b[1], b[2], b[3], b[4], b[5], WiFi.channel());
  char msg[112];

  // Send and resend every 100 ms until the bridge's "OK" arrives, then give up after ACK_TIMEOUT_MS.
  // Normally the OK is back after 30-50 ms. But right after a pinned connect the access point sometimes
  // forwards nothing for a while (measured on board V5: 0.83 s, after a 5-minute pause); with only two
  // attempts those wakes were lost.
  // awake_ms is written per attempt: the bridge gets the value of the attempt that came through, so
  // sensor/awake shows for every room how long a wake really takes (compare with the two timeouts above).
  IPAddress bridge;
  bridge.fromString(mqtt_server);
  WiFiUDP udp;
  udp.begin(udp_port);
  unsigned long firstSent = millis();
  bool acked = false;
  do {
    snprintf(msg, sizeof(msg), "%d;%s;%s;%d;%lu;%d;%d;%s;%s",
             roomNumber, tempString, humString, adcValue, millis(), pinned, (int)WiFi.RSSI(), apString, FW_VERSION);
    udp.beginPacket(bridge, udp_port);
    udp.write(msg);
    udp.endPacket();
    unsigned long sent = millis();
    while (millis() - sent < 100 && !acked) {
      if (udp.parsePacket()) {   // only the exact replies count; any other packet is ignored
        char reply[4] = "";
        int n = udp.read(reply, sizeof(reply) - 1);
        reply[n > 0 ? n : 0] = 0;
        acked = !strcmp(reply, "OK") || !strcmp(reply, "UPD");
      } else {
        delay(1);
      }
    }
  } while (!acked && millis() - firstSent < ACK_TIMEOUT_MS);
  digitalWrite(MARK_PIN, LOW);

  // Cut power to the entire circuit
  digitalWrite(DONE, HIGH);
}
