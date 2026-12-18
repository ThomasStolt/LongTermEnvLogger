#include <ESP8266WiFi.h>
#include <ESP8266httpUpdate.h>
#include <lwip/etharp.h>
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

// Room number (1–254, also the last octet of the static IP) lives in flash, so one image serves a whole site.
// A cable flash compiles it in (ltl_programmer.py substitutes it) and the first wake stores it; the OTA site image
// is built with 0 and uses the stored one. No valid room in flash and none compiled in: the sensor switches off.
const int builtInRoom = /*ROOM_NUMBER*/0;
int roomNumber;          // set at the start of loop()
struct RoomMemo { uint8_t magic, room, check; };
const uint8_t ROOM_MAGIC = 0x5A;
const int ROOM_ADDR = 16;  // behind the ApMemo at 0
// The bridge's MAC address, learned on a wake whose datagram got through (see the send loop)
struct MacMemo { uint8_t magic, mac[6]; };
const uint8_t MAC_MAGIC = 0x6B;
const int MAC_ADDR = 20;
const size_t EEPROM_SIZE = 32;

// Firmware version, reported in every datagram; the bridge offers an update when its image has another one.
// Substituted at build time (ltl_programmer.py, tool/ota_publish.py).
const char fwVersion[] = /*FW_VERSION*/"dev";

// Debug output on the UART (115200 baud) for a board on the programming cable:
// arduino-cli compile --build-property compiler.cpp.extra_flags=-DLTL_DEBUG=1 ...
#ifndef LTL_DEBUG
#define LTL_DEBUG 0
#endif
#define DBG(...) do { if (LTL_DEBUG) Serial.printf(__VA_ARGS__); } while (0)

// Voltage limit (~3.3V) — below this the TPS73733 drops out and the ESP nears brownout anyway.
// Stopping here also leaves a flat cell some margin to recover from a small solar cell (V5).
// ADC = Vbat * 10k/(39k+10k) * 1023 / 1.0V; calibrate per board, the ESP8266 ADC varies.
const int volt_limit = 690;

// Static IP (last octet = room number) — prefix from credentials.h
IPAddress staticIP;      // net_a.net_b.net_c.roomNumber, set with the room
IPAddress gateway (gw_a,  gw_b,  gw_c,  gw_d);
IPAddress subnet  ((_subnet_bits>>24)&0xFF, (_subnet_bits>>16)&0xFF,
                   (_subnet_bits>>8)&0xFF,   _subnet_bits&0xFF);
IPAddress dns     (dns_a, dns_b, dns_c, dns_d);

// Readings go as one UDP datagram to bridge/ltl_udp_bridge.py on the host named mqtt_server, which answers "OK"
// or "OK;UPDATE". No TCP/MQTT handshakes on the sensor. (bridge/go answers "UPD" and serves /fw/ltl.bin: not yet.)
const uint16_t udp_port = 1885;
// Over-the-air update: on the bridge's reply "OK;UPDATE" the sensor fetches http://<mqtt_server>:8266/fw/<room>.bin.
// The build signs the image (code/LTL_sensor/private.key, never committed); the firmware installs only images
// that match code/LTL_sensor/public.key, so nobody else on the network can load firmware onto a sensor.
const uint16_t ota_port = 8266;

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
    DBG("%lu ms: no WiFi, status %d\n", millis(), WiFi.status());
    if (LTL_DEBUG) Serial.flush();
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
  if (LTL_DEBUG) Serial.begin(115200);
  Wire.begin(SDA_PIN, SCL_PIN);
  pinMode(DONE, OUTPUT);
  pinMode(MARK_PIN, OUTPUT);
}

// Enter ip -> mac into lwIP's ARP table as if the bridge had answered an ARP request (an ARP reply addressed to us)
void arp_preload(const ip4_addr_t &ip, const uint8_t *mac) {
  struct netif *nif = netif_default;
  struct pbuf *p = pbuf_alloc(PBUF_RAW, 28, PBUF_RAM);  // the ARP packet as ethernet_input passes it on
  if (!p) return;
  uint8_t *a = (uint8_t *)p->payload;
  const uint8_t head[8] = {0, 1, 8, 0, 6, 4, 0, 2};    // Ethernet, IPv4, 6/4 byte addresses, reply
  memcpy(a, head, 8);
  memcpy(a + 8, mac, 6);
  memcpy(a + 14, &ip.addr, 4);
  memcpy(a + 18, nif->hwaddr, 6);
  memcpy(a + 24, &netif_ip4_addr(nif)->addr, 4);
  etharp_input(p, nif);  // frees p
}

// Room from flash; a compiled-in room (cable flash) wins and is stored once
int load_room() {
  RoomMemo m;
  EEPROM.get(ROOM_ADDR, m);
  int stored = (m.magic == ROOM_MAGIC && m.check == (uint8_t)~m.room) ? m.room : 0;
  if (builtInRoom >= 1 && builtInRoom <= 254 && builtInRoom != stored) {
    m = { ROOM_MAGIC, (uint8_t)builtInRoom, (uint8_t)~builtInRoom };
    EEPROM.put(ROOM_ADDR, m);
    EEPROM.commit();
    return builtInRoom;
  }
  return stored >= 1 && stored <= 254 ? stored : 0;
}

void loop() {
  EEPROM.begin(EEPROM_SIZE);
  roomNumber = load_room();
  if (roomNumber == 0) {
    DBG("\nLTL: no room in flash, switching off\n");
    if (LTL_DEBUG) Serial.flush();
    digitalWrite(DONE, HIGH);
    return;
  }
  staticIP = IPAddress(net_a, net_b, net_c, roomNumber);
  // Check battery voltage — power off immediately if below deep-discharge limit
  int adcValue = analogRead(A0);
  DBG("\nLTL room %d fw %s, adc %d\n", roomNumber, fwVersion, adcValue);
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
  DBG("%lu ms: connected, pinned %d, ip %s, rssi %d, channel %d\n", millis(), pinned,
      WiFi.localIP().toString().c_str(), WiFi.RSSI(), WiFi.channel());
  // Enterprise WiFi, 2026-12-11: most wakes connected but had no usable IP (the sensor's only frame was
  // "ARP who-has 6.129.81.137 tell 0.0.0.0", no DHCP) and nothing was sent; at home about 1 % of wakes were lost.
  // Set the static IP again if the stack does not use it; pinned + 10 in the datagram reports that it was needed.
  if (WiFi.localIP() != staticIP) {
    WiFi.config(staticIP, gateway, subnet, dns);
    pinned += 10;
  }
  // Enterprise WiFi, 2026-12-18: on ~65 % of the wakes the AP saw association, handshake and disassociation but not
  // one data frame. Its 2.4 GHz minimum bitrate is 12 Mbps (802.11b rates off) and the ESP's rate control may fall
  // back to 5.5/2/1 Mbps, so data goes at a fixed 12 Mbps (OFDM; any 802.11g/n AP has it). That alone did not fix it:
  // what rescues most lost wakes is the reconnect and second round below. The cause is still unknown.
  wifi_set_user_fixed_rate(FIXED_RATE_MASK_STA, PHY_RATE_12);
  digitalWrite(MARK_PIN, HIGH);

  // WiFi takes far longer than the measurement; this is only a safety net.
  while (millis() - measureStart < 10) delay(1);

  // Datagram: room;temp;hum;adc;awake_ms;pinned;rssi;bssid;channel  (temp/hum empty on a sensor bus/CRC error)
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
  char msg[100];

  // Send and resend every 100 ms until the bridge's "OK" arrives, then give up after ACK_TIMEOUT_MS.
  // Normally the OK is back after 30-50 ms. But right after a pinned connect the access point sometimes
  // forwards nothing for a while (measured on board V5: 0.83 s, after a 5-minute pause); with only two
  // attempts those wakes were lost.
  // awake_ms is written per attempt: the bridge gets the value of the attempt that came through, so
  // sensor/awake shows for every room how long a wake really takes (compare with the two timeouts above).
  // Every datagram carries fwVersion as its last field (older bridges reject it: update the bridge first).
  IPAddress bridge;
  bridge.fromString(mqtt_server);
  WiFiUDP udp;
  udp.begin(udp_port);
  // Enterprise WiFi, 2026-12-18: on the lost wakes the bridge's MAC never resolved (debug build: ARP unanswered for
  // 3 s, a gratuitous ARP did not help), so no datagram left the sensor. The bridge's MAC is therefore kept in flash
  // and entered into the ARP table directly: no ARP lookup at all. No OK in the first round: forget it, resend with
  // a real ARP lookup (pinned + 20 when that round gets through) and store the MAC learned then.
  ip4_addr_t bridgeAddr;
  bridgeAddr.addr = (uint32_t)bridge;
  MacMemo bm;
  EEPROM.get(MAC_ADDR, bm);
  if (bm.magic == MAC_MAGIC) arp_preload(bridgeAddr, bm.mac);
  DBG("bridge MAC %s\n", bm.magic == MAC_MAGIC ? "preloaded from flash" : "unknown, ARP lookup");
  bool retried = false;
  unsigned long firstSent = millis();
  int attempts = 0;
  for (;;) {
  do {
    snprintf(msg, sizeof(msg), "%d;%s;%s;%d;%lu;%d;%d;%s;%s",
             roomNumber, tempString, humString, adcValue, millis(), pinned, (int)WiFi.RSSI(), apString, fwVersion);
    attempts++;
    udp.beginPacket(bridge, udp_port);
    udp.write(msg);
    udp.endPacket();
    unsigned long sent = millis();
    while (millis() - sent < 100 && !udp.parsePacket()) delay(1);
  } while (!udp.available() && millis() - firstSent < ACK_TIMEOUT_MS);
  struct eth_addr *mac; const ip4_addr_t *ip;
  bool resolved = etharp_find_addr(netif_default, &bridgeAddr, &mac, &ip) >= 0;
  DBG("%lu ms: %d datagram(s), %s, bridge ARP %s, status %d\n", millis(), attempts, udp.available() ? "reply" : "no reply",
      resolved ? "resolved" : "unresolved", WiFi.status());
  if (udp.available()) {
    // flash write only when the bridge's MAC is new or changed
    if (resolved && (bm.magic != MAC_MAGIC || memcmp(bm.mac, mac->addr, 6) != 0)) {
      bm.magic = MAC_MAGIC;
      memcpy(bm.mac, mac->addr, 6);
      EEPROM.put(MAC_ADDR, bm);
      EEPROM.commit();
      DBG("bridge MAC stored\n");
    }
    break;
  }
  if (retried) break;
  retried = true;
  pinned += 20;  // reported only if this second round gets through
  // Second round on a fresh connection, with the SDK's own rate control (in case the fixed rate is the problem
  // somewhere) and a real ARP lookup (the bridge's MAC may have changed: new server). Costs ~1-2 s, lost wakes only.
  wifi_set_user_fixed_rate(FIXED_RATE_MASK_NONE, PHY_RATE_12);
  {
    ApMemo ap;
    EEPROM.get(0, ap);
    WiFi.disconnect(false, false);
    if (ap.magic == AP_MAGIC) WiFi.begin(ssid, password, ap.channel, ap.bssid);
    else WiFi.begin(ssid, password);
    WiFi.waitForConnectResult(PINNED_TIMEOUT_MS);
    if (WiFi.isConnected() && WiFi.localIP() != staticIP) WiFi.config(staticIP, gateway, subnet, dns);
    DBG("%lu ms: reconnected, status %d, ip %s\n", millis(), WiFi.status(), WiFi.localIP().toString().c_str());
  }
  etharp_cleanup_netif(netif_default);  // drop a preloaded (maybe outdated) entry: the next datagram asks by ARP
  firstSent = millis();
  }
  digitalWrite(MARK_PIN, LOW);
  char ack[16] = "";
  int n = udp.read(ack, sizeof(ack) - 1);
  if (n > 0) ack[n] = 0;
  DBG("%lu ms: %d datagram(s), reply \"%s\"\n", millis(), attempts, ack);

  // The bridge has an image for this room with another version: fetch, verify the signature, install, restart.
  // On success the sensor restarts into the new firmware (power stays on until it cuts it itself);
  // on failure it sleeps as usual and tries again on the next wake.
  if (strcmp(ack, "OK;UPDATE") == 0) {
    char path[16];
    snprintf(path, sizeof(path), "/fw/%d.bin", roomNumber);
    WiFiClient client;
    t_httpUpdate_return r = ESPhttpUpdate.update(client, bridge.toString(), ota_port, path);
    DBG("%lu ms: update failed (%d): %s\n", millis(), (int)r, ESPhttpUpdate.getLastErrorString().c_str());
  }
  // Say goodbye to the AP before the power cut, so it does not keep the session of this wake open for minutes
  // (2026-12-18: did not fix the lost wakes on its own, see above).
  // (false, false): radio stays on, no credential write (persistent(false) anyway); wait at most 100 ms.
  WiFi.disconnect(false, false);
  unsigned long bye = millis();
  while (WiFi.isConnected() && millis() - bye < 100) delay(1);
  delay(5);  // let the deauth frame leave the radio
  DBG("%lu ms: disconnected, status %d\n", millis(), WiFi.status());
  if (LTL_DEBUG) Serial.flush();

  // Cut power to the entire circuit
  digitalWrite(DONE, HIGH);
}
