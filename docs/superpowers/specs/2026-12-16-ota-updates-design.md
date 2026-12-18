# Design: Signed OTA Updates, One Universal Firmware, Go Bridge

**Date:** 2026-12-16
**Status:** Draft — not implemented

## Problem

Every firmware change means collecting each sensor, opening the housing and flashing it by cable (FLASH + WAKE +
RESET). That is fine for a handful of boards. It does not work for 70 sensors in a school building, and not at all
for 700.

Two more things stand in the way:

- **Per-room builds.** `LTL_sensor.ino` gets the room number compiled in (`/*ROOM_NUMBER*/` via
  `substitute_template()`), and WiFi and network settings come from `credentials_<location>.h`. Every sensor
  therefore runs its own binary, which an OTA server would have to hold once per room.
- **The sensor is almost never reachable.** The TPL5111 powers the board for about 1.3 s every 5 minutes, then
  GPIO15 (`DONE`) cuts the regulator. Push OTA (ArduinoOTA, espota) has nobody to talk to.

## Goal

- Sensors update themselves over WiFi and accept **only images signed with the project key**.
- **One firmware image** for every sensor and every location; the image contains no secrets.
- Teachers flash new sensors and start rollouts without ever handling keys, compilers or SSH.
- Works for 70 sensors today and 700 later, without flooding an access point.
- The firmware version of every sensor is visible in Grafana.

## Scope

- `code/LTL_sensor/LTL_sensor.ino` — config area, setup mode, version field, `OK`/`UPD`, HTTP update
- `code/LTL_setup/` — removed (its self-test moves into the setup mode)
- `bridge/` — rewritten in Go (`bridge/go/`, binary `ltl-bridge`) **without MQTT**; `ltl_udp_bridge.py` stays in
  service until the Go bridge replaces it
- `tool/ltl_programmer.py` — flashes the released image instead of compiling, sends the config, two rollout
  actions; `substitute_template()` and the setup-sketch phase go away
- `tool/ltl_release.py` (new) — maintainer-only: build, sign, publish a release
- Grafana: firmware dashboard and two alerts on the site's Grafana

Out of scope: HTTPS for the download (signing covers authenticity; TLS on the ESP8266 is slow and costs RAM),
automatic rollback to the previous image (the TPL5111 restarts a crashing sensor every 5 minutes anyway, and the
fix is the next update), LoRa board V6.L, multiple signing keys.

No backward compatibility: the migration is one cable flash per sensor (see *Migration*), so the datagram format,
the bridge and the flash layout may change freely.

---

## Design

### 1. Update flow

```
sensor wakes ──UDP 1885──▶ bridge ── version == target? ──yes──▶ "OK"  ──▶ sensor cuts power (DONE)
 ...;fw=5.1.0+ab12cd3                 │
                                      └─ no, room in rollout, slot free, RSSI and battery good ──▶ "UPD"
                                                                                                   │
sensor keeps power (no DONE) ◀─────────────────────────────────────────────────────────────────────┘
  └─ ESPhttpUpdate GET http://<bridge>:8266/fw/ltl.bin ── verify signature ── write ── restart
       └─ new firmware: normal cycle, next datagram reports fw=5.2.0+cd34ef5 ──▶ bridge frees the slot
```

- The sensor never asks for an update on its own; the bridge decides per datagram.
- The download URL is fixed. The bridge always serves the current target image under `/fw/ltl.bin`.
- An update takes about 5–15 s (image ~300 KB gzip-compressed). It must finish inside one TPL5111 interval,
  see *Open points*.

### 2. Firmware (`LTL_sensor.ino`)

#### 2a. Config area instead of compiled-in values

Room, network and WiFi settings move out of the code into a config record in the EEPROM sector, next to the
existing `ApMemo` (offset 0). OTA rewrites only the sketch area, so config and learned AP survive every update.

```cpp
struct Config {
  uint8_t  magic;            // CFG_MAGIC; anything else = no config → setup mode
  uint16_t room;             // 1–9999, independent of the IP address (>254 sensors, larger subnets, DHCP)
  uint8_t  ip[4], mask, gw[4], dns[4];   // ip all zero = DHCP
  uint8_t  bridge[4];        // UDP 1885 and HTTP 8266 target
  char     ssid[33], pass[65];
  uint32_t crc;              // CRC32 over the fields above
};
```

- `ApMemo` stays at offset 0; `Config` sits behind it at a fixed offset (`EEPROM.begin()` grows to cover both).
- Written once in setup mode, never during normal operation (flash wear unchanged).
- `credentials_<location>.h` is no longer compiled in. The programmer tool reads it and sends its values during
  setup. This is what makes the image secret-free and identical for all locations, so it can be published on the
  public GitHub repository.
- `roomNumber`, `staticIP`, `gateway`, `subnet`, `dns`, `mqtt_server` become fields of the loaded config.
  `static_assert` on `net_mask` moves to a runtime check in setup mode.

#### 2b. Setup mode (replaces `LTL_setup.ino`)

At boot, `setup()` loads the config. Magic or CRC wrong → setup mode, otherwise the normal cycle.

Setup mode, on serial at 115200 baud:

1. Self-test, same lines as today's setup sketch: `MAC:`, `SHT40:<serial>|<°C>|<%RH>` or `SHT40:NOT_FOUND`,
   `WIFI:<ssid>|<bssid>|<channel>|<rssi>` per network (`parse_serial_output()` keeps working).
2. `FW:<version>`, then `WAITING_FOR_CONFIG`.
3. The tool sends one key per line, value = rest of the line (SSIDs and passwords may contain `;` or `=`):
   `CFG_IP:192.168.120.253/24`, `CFG_GW:…`, `CFG_DNS:…`, `CFG_BRIDGE:…`, `CFG_SSID:…`, `CFG_PASS:…`, then
   `CONFIG:<room>` commits.
4. Firmware writes the record, answers `CONFIG_SAVED`, tests the WiFi connect with the new values
   (`WIFI_OK`/`WIFI_FAIL`), prints `SETUP_DONE` and starts the normal cycle.
5. No complete config within **60 s** → `DONE` HIGH. A sensor with a damaged config in the field therefore
   costs one minute per wake instead of draining the cell.

Re-test or re-assign a sensor: the tool erases the config record by cable (esptool), the next boot runs setup
mode again.

#### 2c. Datagram and reply

New format, 10 fields, version required:

```
room;temp;hum;adc;awake_ms;pinned;rssi;bssid;channel;fw
253;21.04;40.5;845;1290;1;-51;788A20D17751;1;5.1.0+ab12cd3
```

- `fw` = `FW_VERSION`, injected at build time from `VERSION` plus the short git hash (max. 20 characters).
- The reply is compared exactly: `OK` → `DONE` as today; `UPD` → update (2d). Today's loop accepts *any*
  packet as acknowledgement (`udp.available()`); that changes.
- Resend logic, `ACK_TIMEOUT_MS` (1500), `PINNED_TIMEOUT_MS` (2000), `MARK_PIN` (GPIO13) and the battery
  check stay as they are.

#### 2d. Update on `UPD`

1. Battery check on the sensor as well: `adcValue` must be above the update threshold (~3.7 V, ADC value per
   *Open points*); otherwise `DONE` as after `OK`.
2. `ESPhttpUpdate.update(client, "http://<bridge>:8266/fw/ltl.bin")`. `MARK_PIN` stays HIGH during the
   download (scope marker for the update duration).
3. The core verifies the signature before it commits the image (2e). Success → restart into the new image,
   which runs a normal cycle and reports the new `fw`. Any failure → `DONE`; the old image keeps running.

#### 2e. Signing (ESP8266 core, automatic mode)

- `private.key` and `public.key` (RSA-2048, created once with `openssl genrsa` / `openssl rsa -pubout`) lie
  next to the sketch during the release build. The core's `signing.py` then compiles the public key into the
  firmware and signs the binary. From then on `Updater` accepts **only** images signed with that key; unsigned
  or foreign images are rejected before anything is written.
- `public.key` is committed (the bridge needs it). `private.key` is gitignored and lives only on the
  maintainer's Mac, backed up in a password manager.
- Automatic signing runs on Mac and Linux only. Releases are built on the maintainer's Mac.
- OTA image: `gzip -9` first, then sign the `.gz` (`signing.py --mode sign`). eboot decompresses.
- The first cable flash is **not** signature-checked (ROM bootloader). That is intended: physical access to
  a sensor is trusted, and that is how the public key gets onto it.
- Key lost → no more OTA; key stolen → anyone on the school network could flash sensors. In both cases: new key
  pair, new release, every sensor re-flashed by cable once.

### 3. Releases (`tool/ltl_release.py`, maintainer only)

One command on the maintainer's Mac:

1. Refuse to run without `code/LTL_sensor/private.key`.
2. Copy the sketch and both keys to a temp sketch dir, `arduino-cli compile` with `FW_VERSION` set and the
   flash size fixed to 4 MB (ESP-12F).
3. Produce two assets: `ltl-<version>.bin` (cable flash, signed) and `ltl-<version>.bin.gz.signed` (OTA).
4. `gh release create v<version>` with both assets and the CHANGELOG section as release notes.

The image contains no WiFi credentials, no network data and no room number (2a), so a public release is safe.

### 4. Bridge in Go (`bridge/go/`, binary `ltl-bridge`)

#### 4a. Why Go, what stays the same

A single static binary, cross-compiled on the Mac (`GOOS=linux GOARCH=arm64` or `arm`), copied to the Pi,
run by one systemd unit `ltl-bridge.service`. No Python version or `paho-mqtt` issues, no `pip`, and the
firmware download is served by the same process (`net/http`), so there is no separate web server.

Data path: sensor → `ltl-bridge` (`OK`/`UPD`, on-disk spool, firmware download) → InfluxDB → Grafana.
**MQTT is removed completely**: the Go bridge has no MQTT client and publishes no topics. At the school only
InfluxDB and Grafana consume the data.

Kept from `ltl_udp_bridge.py`: UDP port 1885, the validation rules of `parse_datagram()` (adapted to 10
fields and rooms 1–9999) and the InfluxDB point layout (`ltl,room=…` with `temp`, `hum`, `volt`, `awake`,
`pinned`, `rssi`, `bssid`, `channel`, now plus `fw`). Dropped: the MQTT topics `sensor/<field>/<room>`. The
parser tests move to `go test`.

#### 4b. `OK` independent of the database

- Valid datagram → reply (`OK` or `UPD`) **immediately**. Invalid → no reply, as today.
- The measurement is appended to a small on-disk spool (`/var/lib/ltl/spool`, line protocol). A worker sends
  it to InfluxDB (plain HTTP `/api/v2/write`, token from `INFLUX_TOKEN`); failed writes stay in the spool and
  are retried every 10 s. Spool capped at 100 MB (~3 days at 700 sensors), oldest lines dropped first with a
  log line.
- Today's bridge sends the `OK` only after a successful MQTT publish, so a missing broker kept every sensor
  awake for the full 1.5 s. With no MQTT and the spool, neither the broker nor InfluxDB can delay the `OK`.

#### 4c. Firmware service and manifest

`/opt/ltl/fw/` on the bridge host:

```
manifest.json          {"version": "5.2.0+cd34ef5", "file": "ltl-5.2.0+cd34ef5.bin.gz.signed",
                        "rooms": [253] | "all"}
ltl-5.2.0+cd34ef5.bin.gz.signed
state.json             per room: attempts, last offer, wave; rollout status (running/halted)
```

- `GET /fw/ltl.bin` serves the manifest's file.
- `PUT /admin/release` (token from the credentials file, see 5) uploads a new image. The bridge verifies the
  signature with `public.key` (SHA-256, RSA PKCS#1 v1.5, image ‖ signature ‖ length trailer as written by
  `signing.py`) and **refuses unsigned or foreign images** with a clear error to the tool, the log and
  `ltl_ota` (`event="rejected"`). It never offers an image it could not verify.
- `PUT /admin/rollout` sets `rooms` (canary list or `"all"`) and resumes a halted rollout.

#### 4d. Who gets `UPD` (scaling to 700 sensors)

The bottleneck is WiFi airtime per access point, not the Pi. The bridge hands out update slots:

| Rule | Value |
|---|---|
| Concurrent updates, whole site | 5 |
| Concurrent updates per access point (BSSID from the datagram) | 1–2 |
| Slot released | sensor reports the target version, or 60 s timeout |
| Only for sensors with | RSSI better than −75 dBm and battery above ~3.7 V |
| Attempts per room | at most 3, then the room is skipped and alerted |

No slot → plain `OK`; the sensor gets its next chance 5 minutes later. Weak or low-battery sensors come last
by construction and show up in Grafana instead of failing repeatedly.

**Staged rollout:** `rooms: [canary]` first. "Roll out to all" then runs two waves automatically: a random
10 % of the remaining rooms, then the rest once the first wave reported the new version. **Automatic halt:**
two failures within a wave (old version reported again after an attempt, or no datagram for 15 min after
`UPD`) stop all `UPD` replies until the rollout is resumed from the tool.

Estimate: ~15 s per update, 5 slots → ~20 updates per minute: 70 sensors in ~7 min, 700 in ~35–40 min.

### 5. Programmer tool (`tool/ltl_programmer.py`)

For teachers. No keys, no compiler, no SSH.

**Flash a sensor (replaces the two-phase workflow):**

1. Download the latest release asset `ltl-<version>.bin` from GitHub (public repo, no login), cached locally.
2. Flash it with esptool (same FLASH + WAKE + RESET sequence, same verified-hash check as `_upload()` today).
3. Read the self-test lines with `parse_serial_output()`, show MAC / SHT40 / networks as today.
4. Ask for the room, send the `CFG_*` lines from the selected `credentials_<location>.h`, then `CONFIG:<room>`.
5. Wait for `CONFIG_SAVED`, `WIFI_OK`, `SETUP_DONE`; update `sensors_<location>.csv` as today.

`arduino-cli` is no longer needed for flashing. `substitute_template()`, `SETUP_SKETCH_DIR` and the compile
phase are removed.

**Update sensors:** fetch the latest signed OTA asset, show version and release notes, upload it to the bridge
(`PUT /admin/release`), ask for the canary room (default: last room flashed), set `rooms: [<canary>]`.

**Roll out to all:** `PUT /admin/rollout` with `"all"`. Also resumes a halted rollout after confirmation.

The bridge address comes from `mqtt_server` in the credentials file (renamed to `bridge_server`; `mqtt_port`
is dropped); a new field `bridge_token` holds the admin token. Both stay in the gitignored `credentials_<location>.h`.

### 6. Monitoring in Grafana

- `ltl` gets the text field `fw` with every datagram.
- New measurement `ltl_ota`, tags `room`, fields `event` (`offered`, `started`, `succeeded`, `failed`,
  `rejected`, `halted`), `version`, `attempt`.
- Dashboard "LTL Firmware":
  - stat: *X / N on target version*
  - bar chart: sensors per version
  - table per room: room, version, last seen, battery, RSSI, attempts
  - state timeline: version per room over time
- Alerts: room silent for more than 15 min after `UPD`; room used all 3 attempts; rollout halted.

---

## Migration

1. Release 1 of the universal firmware (`tool/ltl_release.py`).
2. Go bridge on the bridge host, Python bridge stopped. The InfluxDB layout keeps existing dashboards
   working; the `fw` field is new.
   - **MQTT goes away.** Nothing reads the `sensor/…` topics any more:
     - School: only InfluxDB and Grafana consume the data. Once `ltl-bridge` runs, Mosquitto can be stopped
       and disabled.
     - Home (raspi-053): ioBroker's MQTT adapter on 1883 only acted as the broker. Room 253 is already written
       to InfluxDB directly by the bridge (`--influx-bucket iobroker/autogen`). The ioBroker `influxdb.0`
       logging of `mqtt.0.sensor.temp/volt` for rooms 250–252 becomes obsolete (those sensors are not
       reporting) and can be switched off.
3. Every sensor is flashed **once by cable** with the tool (section 5). From then on all updates go over WiFi.

Implementation order: firmware → Go bridge → programmer tool.

---

## Open points (bench checks before relying on them)

- **TPL5111 without DONE:** what does the timer do if DONE stays missing past one interval (does it cut power
  at the next interval, and after how long)? Measure on the scope with the 3.3 V rail and `MARK_PIN` before
  relying on a 5-minute window for the update.
- **Config area:** exact EEPROM offset and size, and the flash address of the EEPROM sector for the
  esptool erase, with the 4 MB layout of the release build. Confirm that an OTA update leaves the sector
  untouched.
- **Flash layout option:** the exact FQBN option for 4 MB on `esp8266:esp8266:generic`, and that the OTA image
  fits the free space.
- **Battery thresholds:** ADC value for ~3.7 V. The ADC varies per board (`volt_limit` comment); calibrate on
  a few boards, maybe store a per-board offset in the config.
- **Automatic signing with `arduino-cli`:** the core documents it for the IDE; confirm that `arduino-cli compile`
  runs the same `signing.py` recipe, otherwise call `signing.py` explicitly in `ltl_release.py`.
- **Signature trailer format** for the Go verifier: confirm against the core version used.

---

## Alternatives Considered

- **Push OTA (ArduinoOTA/espota):** impossible, the sensor is powered ~1.3 s per 5 minutes.
- **Keep two sketches (setup + production):** two cable uploads per sensor, two sketches to maintain, and the
  self-test could never be updated over the air. Rejected in favour of the setup mode.
- **Credentials compiled into the image:** would need one image per location and would put the WiFi password
  into a public release. Rejected; credentials go into the config area.
- **`OK` only after the InfluxDB write:** moves today's MQTT dependency to InfluxDB. Rejected for spool + retry.
- **Keep MQTT as an optional output:** no consumer at the school, and at home ioBroker only relayed it. Removed
  to keep the bridge to one output; add a sink later if a consumer appears.
- **Signing in GitHub Actions:** more convenient, but the private key would sit in the GitHub account.
  Rejected; the key stays on the maintainer's Mac.
- **Hardware keys (Nitrokey):** too much effort for school sensors.
- **Telegraf `socket_listener` instead of a bridge:** cannot send the `OK`, so every sensor would wait out the
  full 1.5 s.
