# OTA Part 2: Sensor Firmware Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** One universal, secret-free sensor firmware that keeps room/network/WiFi settings in a config record in flash, configures itself in a serial setup mode, reports its version in every datagram, and on `UPD` installs a signed image from the bridge over HTTP.

**Architecture:** All pure logic (config record and CRC, `CFG_*` line parser, datagram formatting, exact reply parsing, firmware URL) moves into one header-only module `ltl_logic.h` without Arduino dependencies, tested on the Mac with `c++` and `assert`. `LTL_sensor.ino` keeps only the hardware glue: EEPROM, serial, WiFi, I²C, UDP and `ESPhttpUpdate`. Signing uses the ESP8266 core's automatic mode; the sketch refuses to compile without the keys, so no build that accepts unsigned updates can exist. Everything the host cannot test is checked on the bench with explicit expected output.

**Tech Stack:** C++ (Arduino ESP8266 core 3.1.2, `arduino-cli` 1.6), host compiler `c++` (Apple clang) for the logic test, Python 3 stdlib for a bench stand-in of the bridge, `esptool`, OpenSSL.

**Spec:** `docs/superpowers/specs/2026-12-16-ota-updates-design.md` (sections 1, 2a–2e, Migration step 3, Open points). Read it before starting.

## Global Constraints

Copied from the spec; every task must hold them.

- Datagram, 10 fields, version required: `room;temp;hum;adc;awake_ms;pinned;rssi;bssid;channel;fw`, example `253;21.04;40.5;845;1290;1;-51;788A20D17751;1;5.1.0+ab12cd3`.
- `fw` = `FW_VERSION`, injected at build time from `VERSION` plus the short git hash (max. 20 characters).
- Version injection (shared with plan 3, tool/release): the release script writes `code/LTL_sensor/fw_version.h` containing `#define FW_VERSION "<fw>"` into its build copy; the sketch includes it with `#if __has_include("fw_version.h")`, otherwise `FW_VERSION` defaults to `"0.0.0+dev"`. `code/LTL_sensor/fw_version.h` is gitignored. `FW_VERSION`: 1–20 characters from `[0-9A-Za-z.+-]`.
- Update threshold shared with plan 1 (Go bridge, flag `-update-min-adc`): ADC **772** (3.7 × 10/49 × 1023 = 772.5, rounded down).
- The reply is compared exactly: `OK` → `DONE` as today; `UPD` → update. Today's loop accepts *any* packet as acknowledgement (`udp.available()`); that changes.
- Resend logic, `ACK_TIMEOUT_MS` (1500), `PINNED_TIMEOUT_MS` (2000), `MARK_PIN` (GPIO13) and the battery check stay as they are.
- UDP port 1885; firmware URL `http://<bridge>:8266/fw/ltl.bin` (fixed).
- Config record (field list exactly as in the spec):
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
- `ApMemo` stays at offset 0; `Config` sits behind it at a fixed offset. Written once in setup mode, never during normal operation.
- `credentials_<location>.h` is no longer compiled in; the image contains no WiFi credentials, no network data and no room number.
- Setup mode, serial 115200 baud: self-test lines `MAC:`, `SHT40:<serial>|<°C>|<%RH>` or `SHT40:NOT_FOUND`, `WIFI:<ssid>|<bssid>|<channel>|<rssi>` per network; then `FW:<version>`, then `WAITING_FOR_CONFIG`; the tool sends `CFG_IP:192.168.120.253/24`, `CFG_GW:…`, `CFG_DNS:…`, `CFG_BRIDGE:…`, `CFG_SSID:…`, `CFG_PASS:…`, one per line, value = rest of the line, then `CONFIG:<room>` commits; firmware answers `CONFIG_SAVED`, then `WIFI_OK`/`WIFI_FAIL`, then `SETUP_DONE` and starts the normal cycle.
- No complete config within **60 s** → `DONE` HIGH.
- Update only if `adcValue` is above the update threshold (~3.7 V); otherwise `DONE` as after `OK`. `MARK_PIN` stays HIGH during the download. Any failure → `DONE`; the old image keeps running.
- Signing: `private.key` and `public.key` (RSA-2048) next to the sketch during the build; `public.key` is committed, `private.key` is gitignored and lives only on the maintainer's Mac. OTA image: `gzip -9` first, then sign the `.gz` (`signing.py --mode sign`).
- The first cable flash is not signature-checked (by design).
- No backward compatibility: datagram format and flash layout may change freely.
- Work in a git worktree on a branch (superpowers:using-git-worktrees); the main working copy holds unrelated uncommitted changes. Never commit `private.key` or any `credentials*.h`.

## Decisions taken in this plan

Where the spec leaves a choice open, this plan takes the simplest option:

1. **Flash layout:** FQBN `esp8266:esp8266:generic:eesz=4M` (ESP-12F 4 MB, no file system, OTA ~1019 KB). In core 3.1.2 `eagle.flash.4m.ld` sets `_EEPROM_start = 0x405fb000`, so the EEPROM sector is at flash address **0x3FB000**; the cable erase of the config is `esptool.py --chip esp8266 erase_region 0x3FB000 0x1000` (this also erases the learned AP, which is relearned on the next wake). The generic board defaults to 1 MB, so the size option must always be given.
2. **Config offset:** `CFG_OFFSET = 16`; `EEPROM.begin(CFG_OFFSET + sizeof(Config))` once in `setup()`, used by both `ApMemo` and `Config`.
3. **Config integrity:** `CFG_MAGIC = 0xC1`; CRC32 (IEEE, reflected polynomial 0xEDB88320) over all bytes before `crc` (`offsetof`). The parser zeroes the record first, so padding bytes are deterministic.
4. **DHCP:** `CFG_IP:dhcp` stores 0.0.0.0; `CFG_GW` and `CFG_DNS` are then optional. Static: `a.b.c.d/nn` with prefix 1–30 (the old `static_assert` range, now checked at runtime).
5. **Errors in setup mode:** a bad value answers `CFG_ERR:<key>` (key only, never the value, so passwords do not echo); `CONFIG:<room>` with a missing key or invalid room answers `CFG_ERR:CONFIG`. Setup mode keeps waiting inside the same 60 s. Unknown or empty lines are ignored.
6. **Unsigned builds are impossible:** the sketch includes `<Updater_Signing.h>` and stops with `#error` if `ARDUINO_SIGNING` is 0.
7. **Version:** `FW_VERSION` comes from an optional `code/LTL_sensor/fw_version.h` (`#define FW_VERSION "<fw>"`, gitignored), included via `__has_include`; without it `"0.0.0+dev"`. Bench builds in this plan write that file before compiling and delete it after. Writing it from `VERSION` + git hash belongs to plan 3 (`tool/ltl_release.py`). A `constexpr` check (`ltl::valid_fw_version`) rejects versions longer than 20 characters or outside `[0-9A-Za-z.+-]` at compile time.
8. **Update threshold:** `update_volt_min = 772` (3.7 V with the board's 39k/10k divider: 3.7 × 10/49 × 1023 = 772.5, rounded down), the same value as plan 1's `-update-min-adc`; calibrated on real boards in Task 5 (a changed value must be changed in the bridge flag too).
9. **Host-testable logic:** `code/LTL_sensor/ltl_logic.h` + `code/LTL_sensor/test/test_logic.cpp`. `arduino-cli` compiles only the sketch root and `src/`, so `test/` stays out of the firmware (verified by the build in Task 3).
10. **Bench stand-in:** `code/LTL_sensor/test/fake_bridge.py` (stdlib only) answers 10-field datagrams and serves one image on 8266, because `ltl_udp_bridge.py` accepts at most 9 fields and the Go bridge comes with plan 1.
11. **`code/LTL_setup/` is deleted in Task 3.** Until plan 3 (tool, release, Grafana) is done, `ltl_programmer.py` cannot flash the new firmware; on the bench, use `arduino-cli upload` and `arduino-cli monitor`.
12. **arduino-cli and automatic signing (spec open point):** the core's `platform.txt` runs `signing.py` in `recipe.hooks.sketch.prebuild` (writes `Updater_Signing.h`) and `recipe.objcopy.hex.2` (writes `.bin.signed`). These are platform recipes, so `arduino-cli compile` runs them like the IDE. Task 2 confirms it from the build output.

Context7 sources used (ESP8266 Arduino core docs, `/esp8266/arduino`): automatic signing ("include private.key and public.key in the sketch directory … the binary will automatically only accept signed updates"); compress then sign (`gzip -9`, `signing.py --mode sign`); `ESPhttpUpdate.update()` returns `HTTP_UPDATE_FAILED` / `HTTP_UPDATE_NO_UPDATES` / `HTTP_UPDATE_OK` and reboots on success (`rebootOnUpdate`); EEPROM "uses one sector of flash located just after the embedded filesystem", size 4–4096 bytes; flash layout Sketch | OTA | FS | EEPROM | SDK config, and eboot copies the new sketch over the old one on the next reboot. Verified in the installed core 3.1.2: `update(WiFiClient& client, const String& url, …)` (`ESP8266httpUpdate.h:119`), `Updater.cpp` installs the generated signature verifier when `ARDUINO_SIGNING` is set.

---

## File Structure

| File | Action | Responsibility |
|---|---|---|
| `code/LTL_sensor/ltl_logic.h` | Create | Pure logic shared contracts: `Config`, CRC32, `CFG_*` parser, datagram formatting, reply parsing, firmware URL |
| `code/LTL_sensor/test/test_logic.cpp` | Create | Host test of `ltl_logic.h` (assert-based, one binary) |
| `code/LTL_sensor/test/fake_bridge.py` | Create | Bench stand-in: answers `OK`/`UPD`, serves `/fw/ltl.bin` on 8266 |
| `code/LTL_sensor/LTL_sensor.ino` | Rewrite | Hardware glue: setup mode, config load, WiFi, measurement, datagram, `OK`/`UPD`, update |
| `code/LTL_sensor/public.key` | Create (commit) | Project public key, compiled into the firmware |
| `code/LTL_sensor/private.key` | Create (never commit) | Project private key, maintainer's Mac only |
| `code/LTL_setup/` | Delete | Self-test moves into the setup mode |
| `.gitignore` | Modify | Ignore `code/LTL_sensor/private.key` |
| `README.md` | Modify | Setup mode, config, OTA firmware side, bench results |
| `CHANGELOG.md` | Modify | Unreleased entries |

---

### Task 1: Pure logic module with host test

**Files:**
- Create: `code/LTL_sensor/ltl_logic.h`
- Test: `code/LTL_sensor/test/test_logic.cpp`

**Interfaces:**
- Consumes: nothing.
- Produces (namespace `ltl`, all `inline`):
  - `const uint8_t CFG_MAGIC = 0xC1; const uint16_t ROOM_MAX = 9999;`
  - `struct Config` (layout from Global Constraints)
  - `uint32_t crc32(const uint8_t *d, size_t n)`
  - `uint32_t config_crc(const Config &c)`; `bool config_valid(const Config &c)`; `bool is_dhcp(const Config &c)`
  - `bool parse_ip(const char *s, uint8_t out[4], const char **end = nullptr)`
  - `struct CfgParser { Config cfg; uint8_t have; }`; `void cfg_begin(CfgParser &p)`
  - `enum CfgResult { CFG_IGNORED, CFG_ACCEPTED, CFG_COMMIT, CFG_ERROR }`; `CfgResult cfg_line(CfgParser &p, const char *line)`
  - `int format_datagram(char *out, size_t n, uint16_t room, const char *temp, const char *hum, int adc, unsigned long awake_ms, int pinned, int rssi, const uint8_t bssid[6], int channel, const char *fw)` (returns `snprintf` length)
  - `enum Reply { REPLY_NONE, REPLY_OK, REPLY_UPD }`; `Reply parse_reply(const char *b, int n)`
  - `int fw_url(char *out, size_t n, const uint8_t bridge[4])`
  - `constexpr bool valid_fw_version(const char *s, int n = 0)` (1–20 characters from `[0-9A-Za-z.+-]`)

- [ ] **Step 1: Write the failing test**

Create `code/LTL_sensor/test/test_logic.cpp`:

```cpp
// Host test for ltl_logic.h. Run from the repo root:
//   c++ -std=c++17 -Wall -Wextra -Werror -I code/LTL_sensor code/LTL_sensor/test/test_logic.cpp -o /tmp/ltl_logic_test && /tmp/ltl_logic_test
#include <cassert>
#include <cstdio>
#include <cstring>
#include "ltl_logic.h"

using namespace ltl;

static CfgParser feed(const char *const *lines) {
  CfgParser p;
  cfg_begin(p);
  for (; *lines; lines++) cfg_line(p, *lines);
  return p;
}

int main() {
  // CRC32 check value of the IEEE polynomial
  assert(crc32((const uint8_t *)"123456789", 9) == 0xCBF43926u);

  // static config, values with ';' and '=' survive, CONFIG commits
  {
    CfgParser p;
    cfg_begin(p);
    assert(cfg_line(p, "CFG_IP:192.168.120.253/24") == CFG_ACCEPTED);
    assert(cfg_line(p, "CFG_GW:192.168.120.1") == CFG_ACCEPTED);
    assert(cfg_line(p, "CFG_DNS:192.168.120.1") == CFG_ACCEPTED);
    assert(cfg_line(p, "CFG_BRIDGE:192.168.120.2") == CFG_ACCEPTED);
    assert(cfg_line(p, "CFG_SSID:LTL;School=1") == CFG_ACCEPTED);
    assert(cfg_line(p, "CFG_PASS:a:b;c=d") == CFG_ACCEPTED);
    assert(cfg_line(p, "") == CFG_IGNORED);
    assert(cfg_line(p, "DBG:whatever") == CFG_IGNORED);
    assert(cfg_line(p, "CONFIG:253") == CFG_COMMIT);
    const Config &c = p.cfg;
    assert(config_valid(c) && !is_dhcp(c));
    assert(c.room == 253 && c.mask == 24);
    assert(c.ip[0] == 192 && c.ip[3] == 253 && c.gw[3] == 1 && c.bridge[3] == 2);
    assert(strcmp(c.ssid, "LTL;School=1") == 0 && strcmp(c.pass, "a:b;c=d") == 0);
    Config broken = c;
    broken.pass[0] ^= 1;
    assert(!config_valid(broken));
    broken = c;
    broken.magic = 0xFF;
    assert(!config_valid(broken));
  }

  // DHCP: GW and DNS optional
  {
    const char *l[] = {"CFG_IP:dhcp", "CFG_BRIDGE:10.0.0.2", "CFG_SSID:x", "CFG_PASS:", nullptr};
    CfgParser p = feed(l);
    assert(cfg_line(p, "CONFIG:9999") == CFG_COMMIT);
    assert(config_valid(p.cfg) && is_dhcp(p.cfg) && p.cfg.room == 9999);
  }

  // missing keys and bad values
  {
    const char *l[] = {"CFG_IP:192.168.120.253/24", "CFG_BRIDGE:192.168.120.2", "CFG_SSID:x", "CFG_PASS:y", nullptr};
    CfgParser p = feed(l);
    assert(cfg_line(p, "CONFIG:253") == CFG_ERROR);        // static IP needs GW and DNS
    assert(cfg_line(p, "CFG_GW:192.168.120.1") == CFG_ACCEPTED);
    assert(cfg_line(p, "CFG_DNS:192.168.120.1") == CFG_ACCEPTED);
    assert(cfg_line(p, "CONFIG:0") == CFG_ERROR);
    assert(cfg_line(p, "CONFIG:10000") == CFG_ERROR);
    assert(cfg_line(p, "CONFIG:25a") == CFG_ERROR);
    assert(cfg_line(p, "CONFIG:") == CFG_ERROR);
    assert(cfg_line(p, "CONFIG:1") == CFG_COMMIT);
  }
  {
    CfgParser p;
    cfg_begin(p);
    assert(cfg_line(p, "CFG_IP:192.168.120.253/31") == CFG_ERROR);
    assert(cfg_line(p, "CFG_IP:192.168.120.253") == CFG_ERROR);   // prefix required for a static IP
    assert(cfg_line(p, "CFG_IP:192.168.120.256/24") == CFG_ERROR);
    assert(cfg_line(p, "CFG_GW:192.168.120") == CFG_ERROR);
    assert(cfg_line(p, "CFG_GW:192.168.120.1x") == CFG_ERROR);
    assert(cfg_line(p, "CFG_SSID:") == CFG_ERROR);
    assert(cfg_line(p, "CFG_SSID:123456789012345678901234567890123") == CFG_ERROR);   // 33 chars
    char longpass[80] = "CFG_PASS:";
    memset(longpass + 9, 'p', 65);
    longpass[74] = 0;
    assert(cfg_line(p, longpass) == CFG_ERROR);   // 65 chars
  }

  // datagram: exactly the spec example; empty temp/hum after a sensor error
  {
    const uint8_t bssid[6] = {0x78, 0x8A, 0x20, 0xD1, 0x77, 0x51};
    char b[96];
    int n = format_datagram(b, sizeof(b), 253, "21.04", "40.5", 845, 1290, 1, -51, bssid, 1, "5.1.0+ab12cd3");
    assert(strcmp(b, "253;21.04;40.5;845;1290;1;-51;788A20D17751;1;5.1.0+ab12cd3") == 0 && n == (int)strlen(b));
    format_datagram(b, sizeof(b), 9999, "", "", 700, 4900, 12, -80, bssid, 13, "12.34.56+0123456789");
    assert(strcmp(b, "9999;;;700;4900;12;-80;788A20D17751;13;12.34.56+0123456789") == 0);
  }

  // reply: exact compare only
  assert(parse_reply("OK", 2) == REPLY_OK);
  assert(parse_reply("UPD", 3) == REPLY_UPD);
  assert(parse_reply("OKAY", 4) == REPLY_NONE);
  assert(parse_reply("ok", 2) == REPLY_NONE);
  assert(parse_reply("OK\n", 3) == REPLY_NONE);
  assert(parse_reply("UP", 2) == REPLY_NONE);
  assert(parse_reply("", 0) == REPLY_NONE);

  // firmware URL
  {
    const uint8_t br[4] = {192, 168, 120, 2};
    char u[48];
    fw_url(u, sizeof(u), br);
    assert(strcmp(u, "http://192.168.120.2:8266/fw/ltl.bin") == 0);
  }

  // firmware version: 1–20 characters out of [0-9A-Za-z.+-], checkable at compile time
  static_assert(valid_fw_version("5.1.0+ab12cd3"), "compile-time use");
  assert(valid_fw_version("0.0.0+dev"));
  assert(valid_fw_version("12345678901234567890"));     // 20
  assert(!valid_fw_version("123456789012345678901"));   // 21
  assert(!valid_fw_version(""));
  assert(!valid_fw_version("5.1.0 dev"));
  assert(!valid_fw_version("5.1.0;x"));
  assert(!valid_fw_version("5.1.0\"x"));

  puts("ltl_logic: all tests passed");
  return 0;
}
```

- [ ] **Step 2: Run the test to verify it fails**

Run (repo root): `c++ -std=c++17 -Wall -Wextra -Werror -I code/LTL_sensor code/LTL_sensor/test/test_logic.cpp -o /tmp/ltl_logic_test && /tmp/ltl_logic_test`
Expected: compile error `'ltl_logic.h' file not found`.

- [ ] **Step 3: Write the implementation**

Create `code/LTL_sensor/ltl_logic.h`:

```cpp
// ltl_logic.h — pure logic of the sensor firmware. No Arduino dependencies, so it also builds on the host
// (test/test_logic.cpp). The datagram, the replies, the firmware URL and the setup protocol are contracts with
// the bridge and the programmer tool, see docs/superpowers/specs/2026-12-16-ota-updates-design.md.
#pragma once
#include <stddef.h>
#include <stdint.h>
#include <stdio.h>
#include <stdlib.h>
#include <string.h>

namespace ltl {

const uint8_t CFG_MAGIC = 0xC1;
const uint16_t ROOM_MAX = 9999;

struct Config {
  uint8_t  magic;            // CFG_MAGIC; anything else = no config → setup mode
  uint16_t room;             // 1–9999, independent of the IP address (>254 sensors, larger subnets, DHCP)
  uint8_t  ip[4], mask, gw[4], dns[4];   // ip all zero = DHCP
  uint8_t  bridge[4];        // UDP 1885 and HTTP 8266 target
  char     ssid[33], pass[65];
  uint32_t crc;              // CRC32 over the fields above
};

inline uint32_t crc32(const uint8_t *d, size_t n) {
  uint32_t c = 0xFFFFFFFFu;
  while (n--) {
    c ^= *d++;
    for (int k = 0; k < 8; k++) c = (c >> 1) ^ (0xEDB88320u & (0u - (c & 1u)));
  }
  return ~c;
}

inline uint32_t config_crc(const Config &c) { return crc32((const uint8_t *)&c, offsetof(Config, crc)); }
inline bool config_valid(const Config &c) {
  return c.magic == CFG_MAGIC && c.crc == config_crc(c) && c.room >= 1 && c.room <= ROOM_MAX;
}
inline bool is_dhcp(const Config &c) { return !(c.ip[0] | c.ip[1] | c.ip[2] | c.ip[3]); }

// "a.b.c.d"; with end != nullptr the rest of the string is left to the caller, otherwise it must be empty
inline bool parse_ip(const char *s, uint8_t out[4], const char **end = nullptr) {
  for (int i = 0; i < 4; i++) {
    if (*s < '0' || *s > '9') return false;
    char *e;
    long v = strtol(s, &e, 10);
    if (v > 255 || e - s > 3) return false;
    out[i] = (uint8_t)v;
    s = e;
    if (i < 3 && *s++ != '.') return false;
  }
  if (end) *end = s;
  return end || *s == 0;
}

enum CfgKey : uint8_t { K_IP = 1, K_GW = 2, K_DNS = 4, K_BRIDGE = 8, K_SSID = 16, K_PASS = 32 };
enum CfgResult { CFG_IGNORED, CFG_ACCEPTED, CFG_COMMIT, CFG_ERROR };
struct CfgParser { Config cfg; uint8_t have; };

inline void cfg_begin(CfgParser &p) { memset(&p, 0, sizeof(p)); }   // zeroed: padding stays deterministic for the CRC

// One line of the setup protocol (without line end). Value = everything after the first ':'.
inline CfgResult cfg_line(CfgParser &p, const char *line) {
  Config &c = p.cfg;
  auto is = [&](const char *key) { size_t k = strlen(key); return strncmp(line, key, k) == 0 ? line + k : nullptr; };
  const char *v;
  if ((v = is("CFG_IP:"))) {
    if (strcmp(v, "dhcp") == 0) {
      memset(c.ip, 0, 4);
      c.mask = 0;
    } else {
      const char *rest;
      if (!parse_ip(v, c.ip, &rest) || *rest != '/' || rest[1] < '0' || rest[1] > '9') return CFG_ERROR;
      char *e;
      long m = strtol(rest + 1, &e, 10);
      if (*e || m < 1 || m > 30) return CFG_ERROR;
      c.mask = (uint8_t)m;
    }
    p.have |= K_IP;
    return CFG_ACCEPTED;
  }
  if ((v = is("CFG_GW:"))) { if (!parse_ip(v, c.gw)) return CFG_ERROR; p.have |= K_GW; return CFG_ACCEPTED; }
  if ((v = is("CFG_DNS:"))) { if (!parse_ip(v, c.dns)) return CFG_ERROR; p.have |= K_DNS; return CFG_ACCEPTED; }
  if ((v = is("CFG_BRIDGE:"))) { if (!parse_ip(v, c.bridge)) return CFG_ERROR; p.have |= K_BRIDGE; return CFG_ACCEPTED; }
  if ((v = is("CFG_SSID:"))) {
    size_t n = strlen(v);
    if (n < 1 || n > 32) return CFG_ERROR;
    memset(c.ssid, 0, sizeof(c.ssid));
    memcpy(c.ssid, v, n);
    p.have |= K_SSID;
    return CFG_ACCEPTED;
  }
  if ((v = is("CFG_PASS:"))) {   // empty = open network
    size_t n = strlen(v);
    if (n > 64) return CFG_ERROR;
    memset(c.pass, 0, sizeof(c.pass));
    memcpy(c.pass, v, n);
    p.have |= K_PASS;
    return CFG_ACCEPTED;
  }
  if ((v = is("CONFIG:"))) {
    uint8_t need = K_IP | K_BRIDGE | K_SSID | K_PASS;
    if ((p.have & K_IP) && !is_dhcp(c)) need |= K_GW | K_DNS;
    char *e;
    long room = strtol(v, &e, 10);
    if ((p.have & need) != need || *v < '0' || *v > '9' || *e || room < 1 || room > ROOM_MAX) return CFG_ERROR;
    c.room = (uint16_t)room;
    c.magic = CFG_MAGIC;
    c.crc = config_crc(c);
    return CFG_COMMIT;
  }
  return CFG_IGNORED;
}

inline int format_datagram(char *out, size_t n, uint16_t room, const char *temp, const char *hum, int adc,
                           unsigned long awake_ms, int pinned, int rssi, const uint8_t bssid[6], int channel,
                           const char *fw) {
  return snprintf(out, n, "%u;%s;%s;%d;%lu;%d;%d;%02X%02X%02X%02X%02X%02X;%d;%s", (unsigned)room, temp, hum, adc,
                  awake_ms, pinned, rssi, bssid[0], bssid[1], bssid[2], bssid[3], bssid[4], bssid[5], channel, fw);
}

enum Reply { REPLY_NONE, REPLY_OK, REPLY_UPD };
inline Reply parse_reply(const char *b, int n) {   // exact compare, nothing else counts as an answer
  if (n == 2 && memcmp(b, "OK", 2) == 0) return REPLY_OK;
  if (n == 3 && memcmp(b, "UPD", 3) == 0) return REPLY_UPD;
  return REPLY_NONE;
}

inline int fw_url(char *out, size_t n, const uint8_t b[4]) {
  return snprintf(out, n, "http://%u.%u.%u.%u:8266/fw/ltl.bin", b[0], b[1], b[2], b[3]);
}

// FW_VERSION goes into the datagram unescaped: 1–20 characters out of [0-9A-Za-z.+-] (usable in static_assert)
constexpr bool valid_fw_version(const char *s, int n = 0) {
  return *s == 0 ? (n >= 1 && n <= 20)
                 : (((*s >= '0' && *s <= '9') || (*s >= 'A' && *s <= 'Z') || (*s >= 'a' && *s <= 'z') ||
                     *s == '.' || *s == '+' || *s == '-') && valid_fw_version(s + 1, n + 1));
}

}  // namespace ltl
```

- [ ] **Step 4: Run the test to verify it passes**

Run: `c++ -std=c++17 -Wall -Wextra -Werror -I code/LTL_sensor code/LTL_sensor/test/test_logic.cpp -o /tmp/ltl_logic_test && /tmp/ltl_logic_test`
Expected: `ltl_logic: all tests passed`

- [ ] **Step 5: Commit**

```bash
git add code/LTL_sensor/ltl_logic.h code/LTL_sensor/test/test_logic.cpp
git commit -m "feat(firmware): host-tested logic for config, setup protocol, datagram and replies"
```

---

### Task 2: Signing keys, signed-only build, 4 MB layout, version

**Files:**
- Create: `code/LTL_sensor/public.key`, `code/LTL_sensor/private.key` (not committed)
- Modify: `.gitignore`
- Modify: `code/LTL_sensor/LTL_sensor.ino` (top of file only)

**Interfaces:**
- Consumes: `ltl::valid_fw_version` (Task 1).
- Produces: `FW_VERSION` macro (string literal, 1–20 chars from `[0-9A-Za-z.+-]`, default `"0.0.0+dev"`), taken from the optional, gitignored `code/LTL_sensor/fw_version.h`; the bench build used by every later task:
  `printf '#define FW_VERSION "%s"\n' <version> > code/LTL_sensor/fw_version.h && arduino-cli compile --fqbn esp8266:esp8266:generic:eesz=4M --output-dir <dir> code/LTL_sensor; rm -f code/LTL_sensor/fw_version.h`
  which writes `<dir>/LTL_sensor.ino.bin` (cable flash) and `<dir>/LTL_sensor.ino.bin.signed`.

- [ ] **Step 1: Ignore the private key before it exists**

Append to `.gitignore`:

```gitignore
# OTA signing: the private key lives only on the maintainer's Mac (backed up in a password manager)
code/LTL_sensor/private.key
# firmware version, written per build by tool/ltl_release.py (or by hand on the bench)
code/LTL_sensor/fw_version.h
```

Run: `git check-ignore -v code/LTL_sensor/private.key code/LTL_sensor/fw_version.h`
Expected: one `.gitignore:<line>:…` match for each of the two paths.

- [ ] **Step 2: Create the key pair (once for the project)**

```bash
cd code/LTL_sensor
openssl genrsa -out private.key 2048
openssl rsa -in private.key -outform PEM -pubout -out public.key
cd ../..
git status --short code/LTL_sensor
```

Expected: only `?? code/LTL_sensor/public.key` is listed (private.key is ignored). Store `private.key` in the password manager now; losing it means re-flashing every sensor by cable.

- [ ] **Step 3: Write the failing check (build must refuse to run without keys)**

Add at the top of `LTL_sensor.ino`, directly after the existing `#include` lines:

```cpp
#include "ltl_logic.h"        // from Task 1, for the version check
#include <Updater_Signing.h>  // generated by the core's signing.py when public.key/private.key lie next to the sketch

// Only signed builds exist: without keys the firmware would accept unsigned OTA images.
#if !ARDUINO_SIGNING
#error "Signing keys missing: put private.key and public.key next to LTL_sensor.ino (README, OTA updates)."
#endif

#if __has_include("fw_version.h")
#include "fw_version.h"      // written by tool/ltl_release.py: #define FW_VERSION "<VERSION>+<git hash>"
#endif
#ifndef FW_VERSION
#define FW_VERSION "0.0.0+dev"
#endif
static_assert(ltl::valid_fw_version(FW_VERSION), "FW_VERSION must be 1-20 characters out of [0-9A-Za-z.+-]");
```

Then move the private key away and build:

```bash
mv code/LTL_sensor/private.key /tmp/ltl_private.key
arduino-cli compile --fqbn esp8266:esp8266:generic:eesz=4M code/LTL_sensor 2>&1 | grep -E "Not enabling binary signing|Signing keys missing"
```

Expected: both lines appear (`Not enabling binary signing` from `signing.py`, then the `#error`), compile fails.
Note: the sketch still includes `credentials.h` at this point; the build needs `code/LTL_sensor/credentials.h` (copy your `credentials_<location>.h`, it is gitignored). Task 3 removes that include.

- [ ] **Step 4: Build with keys**

```bash
mv /tmp/ltl_private.key code/LTL_sensor/private.key
printf '#define FW_VERSION "%s"\n' 5.1.0+dev > code/LTL_sensor/fw_version.h
arduino-cli compile --fqbn esp8266:esp8266:generic:eesz=4M \
  --output-dir /tmp/ltl-build code/LTL_sensor 2>&1 | grep -E "Enabling binary signing|Signed binary"
rm -f code/LTL_sensor/fw_version.h
ls /tmp/ltl-build/LTL_sensor.ino.bin /tmp/ltl-build/LTL_sensor.ino.bin.signed
```

Expected: `Enabling binary signing` and `Signed binary: …LTL_sensor.ino.bin.signed`; both files exist. This answers the spec's open point "Automatic signing with arduino-cli" (write the result into the README in Task 5).

- [ ] **Step 5: Version guard**

```bash
for v in 123456789012345678901 '5.1.0 dev'; do
  printf '#define FW_VERSION "%s"\n' "$v" > code/LTL_sensor/fw_version.h
  arduino-cli compile --fqbn esp8266:esp8266:generic:eesz=4M code/LTL_sensor 2>&1 | grep -c "FW_VERSION must be 1-20 characters"
done
rm -f code/LTL_sensor/fw_version.h
```

Expected: `1` twice (21 characters and a space are both rejected at compile time).

- [ ] **Step 6: Commit**

```bash
git add .gitignore code/LTL_sensor/public.key code/LTL_sensor/LTL_sensor.ino
git status --short | grep private.key && echo "STOP: private.key must not be staged"
git commit -m "feat(firmware): signed-only builds, 4 MB layout, FW_VERSION"
```

---

### Task 3: Config area, setup mode, 10-field datagram, exact reply

**Files:**
- Rewrite: `code/LTL_sensor/LTL_sensor.ino`
- Create: `code/LTL_sensor/test/fake_bridge.py`
- Delete: `code/LTL_setup/` (whole directory)
- Modify: `README.md` (new section), `CHANGELOG.md`

**Interfaces:**
- Consumes: everything from Task 1 (`Config`, `config_valid`, `is_dhcp`, `CfgParser`, `cfg_begin`, `cfg_line`, `format_datagram`, `parse_reply`), `FW_VERSION` and the guard from Task 2.
- Produces: in the sketch, `Config cfg` (global), `IPAddress ip4(const uint8_t a[4])`, `void applyNetwork()`, `const int CFG_OFFSET = 16`, `Reply reply` evaluated at the end of `loop()` (Task 4 hooks the `UPD` branch in there); `fake_bridge.py [--target VERSION] [--fw FILE]`.

- [ ] **Step 1: Write the bench stand-in for the bridge**

Create `code/LTL_sensor/test/fake_bridge.py`:

```python
#!/usr/bin/env python3
"""Bench stand-in for the LTL bridge (stdlib only).

Answers every 10-field datagram on UDP 1885 with OK, or with UPD while the reported fw differs from --target.
With --fw it also serves that file as http://<this host>:8266/fw/ltl.bin. Bench use only; the real bridge is
bridge/go. Configure the sensor with CFG_BRIDGE:<IP of this computer>.
"""
import argparse
import http.server
import socket
import threading

ap = argparse.ArgumentParser(description=__doc__)
ap.add_argument("--target", help="answer UPD while the sensor reports another fw than this")
ap.add_argument("--fw", help="file served as /fw/ltl.bin on port 8266")
args = ap.parse_args()

if args.fw:
    class FwHandler(http.server.BaseHTTPRequestHandler):
        def do_GET(self):
            if self.path != "/fw/ltl.bin":
                self.send_error(404)
                return
            with open(args.fw, "rb") as f:
                data = f.read()
            print(f"HTTP GET /fw/ltl.bin from {self.client_address[0]}: {len(data)} bytes", flush=True)
            self.send_response(200)
            self.send_header("Content-Type", "application/octet-stream")
            self.send_header("Content-Length", str(len(data)))
            self.end_headers()
            self.wfile.write(data)

    server = http.server.ThreadingHTTPServer(("", 8266), FwHandler)
    threading.Thread(target=server.serve_forever, daemon=True).start()

sock = socket.socket(socket.AF_INET, socket.SOCK_DGRAM)
sock.bind(("", 1885))
print("listening on UDP 1885" + (f", serving {args.fw} on 8266" if args.fw else ""), flush=True)
while True:
    data, addr = sock.recvfrom(256)
    text = data.decode("ascii", "replace").strip()
    fields = text.split(";")
    if len(fields) != 10:
        print(f"{addr[0]} {text!r} -> ignored ({len(fields)} fields)", flush=True)
        continue
    reply = b"UPD" if args.target and fields[9] != args.target else b"OK"
    print(f"{addr[0]} {text} -> {reply.decode()}", flush=True)
    sock.sendto(reply, addr)
```

Check it on the Mac: `python3 code/LTL_sensor/test/fake_bridge.py --target 5.2.0` in one terminal, then in another:

```bash
python3 - <<'EOF'
import socket
s = socket.socket(socket.AF_INET, socket.SOCK_DGRAM); s.settimeout(2)
for msg in (b"253;21.04;40.5;845;1290;1;-51;788A20D17751;1;5.1.0", b"253;21.04;40.5;845;1290;1;-51;788A20D17751;1;5.2.0", b"253;1;2"):
    s.sendto(msg, ("127.0.0.1", 1885))
    try: print(s.recv(16))
    except socket.timeout: print("no reply")
EOF
```

Expected: `b'UPD'`, `b'OK'`, `no reply`. Stop the stand-in with Ctrl-C.

- [ ] **Step 2: Rewrite the sketch**

Replace `code/LTL_sensor/LTL_sensor.ino` with:

```cpp
#include <ESP8266WiFi.h>
#include <WiFiUdp.h>
#include <EEPROM.h>
#include <Wire.h>
#include <Updater_Signing.h>  // generated by the core's signing.py when public.key/private.key lie next to the sketch
#include "ltl_logic.h"

// Only signed builds exist: without keys the firmware would accept unsigned OTA images.
#if !ARDUINO_SIGNING
#error "Signing keys missing: put private.key and public.key next to LTL_sensor.ino (README, OTA updates)."
#endif

#if __has_include("fw_version.h")
#include "fw_version.h"      // written by tool/ltl_release.py: #define FW_VERSION "<VERSION>+<git hash>"
#endif
#ifndef FW_VERSION
#define FW_VERSION "0.0.0+dev"
#endif
static_assert(ltl::valid_fw_version(FW_VERSION), "FW_VERSION must be 1-20 characters out of [0-9A-Za-z.+-]");

using namespace ltl;

// One image for every sensor: room, network and WiFi come from the config record in the EEPROM sector
// (written once in setup mode, see setupMode()). No credentials are compiled in.

// Voltage limit (~3.3V) — below this the TPS73733 drops out and the ESP nears brownout anyway.
// Stopping here also leaves a flat cell some margin to recover from a small solar cell (V5).
// ADC = Vbat * 10k/(39k+10k) * 1023 / 1.0V; calibrate per board, the ESP8266 ADC varies.
const int volt_limit = 690;

const uint16_t udp_port = 1885;

// Learned access point (BSSID + channel) in flash: connecting to it skips the channel scan.
// Written only when it changes (flash wear), so normally never after the first wake.
// weak = 1: this AP was below WEAK_RSSI when it was learned, so a weak pinned connect to it is not
// rescanned again (otherwise a room with only one, weak AP would scan on every wake).
struct ApMemo { uint8_t magic, channel, bssid[6], weak; };
const uint8_t AP_MAGIC = 0xA6;
// Config record behind the AP memo in the same EEPROM sector (flash 0x3FB000 with eesz=4M).
const int CFG_OFFSET = 16;
static_assert(sizeof(ApMemo) <= CFG_OFFSET, "ApMemo overlaps the config record");
const size_t EEPROM_SIZE = CFG_OFFSET + sizeof(Config);

// A pinned connect below this signal strength scans once for a better AP of the same network (the learned AP
// can be a far one: room 254 stayed four hours at -78 dBm instead of -54 dBm).
const int WEAK_RSSI = -75;
// Measured on board V5 (WPA2, -55..-66 dBm): a pinned connect takes 1.07-1.12 s from WiFi.begin().
// With 1000 ms it timed out every time and fell back to the 4 s normal connect.
const unsigned long PINNED_TIMEOUT_MS = 2000;
const unsigned long ACK_TIMEOUT_MS = 1500;     // how long to keep resending while the bridge's reply is missing
const unsigned long SETUP_TIMEOUT_MS = 60000;  // setup mode without a complete config: power off

// GPIO13 (ESP-12F pad 7, otherwise unused): HIGH from WiFi connected until the bridge answered.
// Scope timing marker together with the 3.3 V rail (power on/off).
#define MARK_PIN 13

// SHT40 temperature/humidity sensor on the board's sensor island (I2C address 0x44)
#define SDA_PIN 12
#define SCL_PIN 14
#define SHT40_ADDR 0x44
#define DONE 15

Config cfg;

IPAddress ip4(const uint8_t a[4]) { return IPAddress(a[0], a[1], a[2], a[3]); }

// Static IP from the config; nothing to do for DHCP
void applyNetwork() {
  if (is_dhcp(cfg)) return;
  uint32_t m = 0xFFFFFFFFu << (32 - cfg.mask);   // mask is 1–30, checked by cfg_line()
  WiFi.config(ip4(cfg.ip), ip4(cfg.gw), IPAddress(m >> 24, (m >> 16) & 0xFF, (m >> 8) & 0xFF, m & 0xFF), ip4(cfg.dns));
}

// Sensirion CRC-8 (poly 0x31, init 0xFF) over one 16-bit word
uint8_t sht_crc(const uint8_t *d) {
  uint8_t crc = 0xFF;
  for (int i = 0; i < 2; i++) {
    crc ^= d[i];
    for (int b = 0; b < 8; b++) crc = (crc & 0x80) ? (crc << 1) ^ 0x31 : crc << 1;
  }
  return crc;
}

// Read 6 bytes (two CRC-checked words) after a command; false on NACK or CRC error
bool sht40_words(uint16_t &a, uint16_t &b) {
  uint8_t d[6];
  if (Wire.requestFrom(SHT40_ADDR, 6) != 6) return false;
  for (int i = 0; i < 6; i++) d[i] = Wire.read();
  if (sht_crc(d) != d[2] || sht_crc(d + 3) != d[5]) return false;
  a = (d[0] << 8) | d[1];
  b = (d[3] << 8) | d[4];
  return true;
}

// Read the result of a measurement started with 0xFD; false on NACK or CRC error
bool sht40_read(float &t, float &rh) {
  uint16_t rt, rrh;
  if (!sht40_words(rt, rrh)) return false;
  t  = -45.0f + 175.0f * rt / 65535.0f;
  rh = constrain(-6.0f + 125.0f * rrh / 65535.0f, 0.0f, 100.0f);
  return true;
}

void sht40_command(uint8_t cmd) {
  Wire.beginTransmission(SHT40_ADDR);
  Wire.write(cmd);
  Wire.endTransmission();
}

// Setup mode (no valid config): self-test on serial, then take the config from the programmer tool.
// Returns after SETUP_DONE; without a complete config within SETUP_TIMEOUT_MS it cuts the power.
void setupMode() {
  Serial.begin(115200);
  delay(500);   // let the serial port settle after boot
  WiFi.persistent(false);
  WiFi.mode(WIFI_STA);
  Serial.print("MAC:");
  Serial.println(WiFi.macAddress());

  // SHT40: serial number (0x89) + one measurement. Format: SHT40:<serial hex>|<°C>|<%RH>
  uint16_t s1, s2;
  float t, rh;
  sht40_command(0x89);
  delay(10);
  bool ok = sht40_words(s1, s2);
  if (ok) {
    sht40_command(0xFD);
    delay(10);   // high-precision measurement takes up to 8.3 ms
    ok = sht40_read(t, rh);
  }
  if (ok) Serial.printf("SHT40:%04X%04X|%.2f|%.1f\n", s1, s2, t, rh);
  else Serial.println("SHT40:NOT_FOUND");

  int n = WiFi.scanNetworks();
  if (n <= 0) Serial.println("WIFI:NONE");
  for (int i = 0; i < n; i++)
    Serial.printf("WIFI:%s|%s|%d|%d\n", WiFi.SSID(i).c_str(), WiFi.BSSIDstr(i).c_str(), WiFi.channel(i), WiFi.RSSI(i));

  Serial.println("FW:" FW_VERSION);
  Serial.println("WAITING_FOR_CONFIG");

  CfgParser p;
  cfg_begin(p);
  char line[128];
  size_t len = 0;
  unsigned long start = millis();
  while (millis() - start < SETUP_TIMEOUT_MS) {
    if (!Serial.available()) { delay(5); continue; }
    char c = Serial.read();
    if (c == '\r') continue;
    if (c != '\n') { if (len < sizeof(line) - 1) line[len++] = c; continue; }
    line[len] = 0;
    len = 0;
    CfgResult r = cfg_line(p, line);
    if (r == CFG_ERROR) {   // name the key, never echo the value (passwords)
      char *colon = strchr(line, ':');
      if (colon) *colon = 0;
      Serial.printf("CFG_ERR:%s\n", line);
    }
    if (r != CFG_COMMIT) continue;
    cfg = p.cfg;
    EEPROM.put(CFG_OFFSET, cfg);
    EEPROM.commit();
    Serial.println("CONFIG_SAVED");
    applyNetwork();
    WiFi.begin(cfg.ssid, cfg.pass);
    Serial.println(WiFi.waitForConnectResult(15000) == WL_CONNECTED ? "WIFI_OK" : "WIFI_FAIL");
    WiFi.disconnect(true);
    Serial.println("SETUP_DONE");
    Serial.flush();
    return;   // loop() runs the normal cycle with the new config
  }
  digitalWrite(DONE, HIGH);   // no complete config within 60 s: power off, next try at the next wake
  for (;;) delay(1000);
}

// Connect to WiFi: first to the learned AP, else a normal (scanning) connect.
// Returns 1 = pinned connect worked, 0 = normal connect (pinned failed or no AP learned),
// 2 = pinned connect was weak, normal connect done to look for a better AP, -1 = no WiFi (power already cut).
int setup_wifi() {
  WiFi.persistent(false);  // the SDK would otherwise rewrite its flash config when pinning changes
  WiFi.mode(WIFI_STA);
  char hostname[13];
  snprintf(hostname, sizeof(hostname), "sensor_%03u", cfg.room);
  WiFi.hostname(hostname);
  applyNetwork();

  ApMemo ap;
  EEPROM.get(0, ap);
  int result = 0;
  if (ap.magic == AP_MAGIC) {
    WiFi.begin(cfg.ssid, cfg.pass, ap.channel, ap.bssid);
    if (WiFi.waitForConnectResult(PINNED_TIMEOUT_MS) == WL_CONNECTED) {
      if (ap.weak || WiFi.RSSI() >= WEAK_RSSI) return 1;
      result = 2;  // weak link to an AP that was strong when learned: look for a better one
    }
    WiFi.disconnect();
  }
  WiFi.begin(cfg.ssid, cfg.pass);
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
  EEPROM.begin(EEPROM_SIZE);
  EEPROM.get(CFG_OFFSET, cfg);
  if (!config_valid(cfg)) setupMode();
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
  sht40_command(0xFD);
  unsigned long measureStart = millis();

  int pinned = setup_wifi();
  if (pinned < 0) return;
  // School (Meraki), 2026-12-11: most wakes connected but had no usable IP (the sensor's only frame was
  // "ARP who-has 6.129.81.137 tell 0.0.0.0", no DHCP) and nothing was sent; at home about 1 % of wakes were lost.
  // Set the static IP again if the stack does not use it; pinned + 10 in the datagram reports that it was needed.
  if (!is_dhcp(cfg) && WiFi.localIP() != ip4(cfg.ip)) {
    applyNetwork();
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
  char msg[96];

  // Send and resend every 100 ms until the bridge answers exactly OK or UPD, give up after ACK_TIMEOUT_MS.
  // Normally the answer is back after 30-50 ms. But right after a pinned connect the access point sometimes
  // forwards nothing for a while (measured on board V5: 0.83 s, after a 5-minute pause); with only two
  // attempts those wakes were lost.
  // awake_ms is written per attempt: the bridge gets the value of the attempt that came through.
  WiFiUDP udp;
  udp.begin(udp_port);
  Reply reply = REPLY_NONE;
  unsigned long firstSent = millis();
  do {
    format_datagram(msg, sizeof(msg), cfg.room, tempString, humString, adcValue, millis(), pinned,
                    (int)WiFi.RSSI(), WiFi.BSSID(), WiFi.channel(), FW_VERSION);
    udp.beginPacket(ip4(cfg.bridge), udp_port);
    udp.write(msg);
    udp.endPacket();
    unsigned long sent = millis();
    while (millis() - sent < 100 && reply == REPLY_NONE) {
      if (!udp.parsePacket()) { delay(1); continue; }
      char r[8];
      int n = udp.read(r, sizeof(r));
      reply = parse_reply(r, n < 0 ? 0 : n);   // anything but exactly OK/UPD is not an answer
    }
  } while (reply == REPLY_NONE && millis() - firstSent < ACK_TIMEOUT_MS);
  digitalWrite(MARK_PIN, LOW);

  // OK, UPD (handled from the next firmware step on) and no answer all end here: cut power.
  digitalWrite(DONE, HIGH);
}
```

- [ ] **Step 3: Delete the setup sketch and build**

```bash
git rm -r code/LTL_setup
rm -f code/LTL_sensor/credentials.h
printf '#define FW_VERSION "%s"\n' 5.1.0+bench1 > code/LTL_sensor/fw_version.h
arduino-cli compile --fqbn esp8266:esp8266:generic:eesz=4M \
  --output-dir /tmp/ltl-b1 code/LTL_sensor 2>&1 | tail -3
rm -f code/LTL_sensor/fw_version.h
grep -c "WIFI_PASS\|password" /tmp/ltl-b1/LTL_sensor.ino.bin || true
c++ -std=c++17 -Wall -Wextra -Werror -I code/LTL_sensor code/LTL_sensor/test/test_logic.cpp -o /tmp/ltl_logic_test && /tmp/ltl_logic_test
```

Expected: the build succeeds without `credentials.h` (so `test/test_logic.cpp`, which has its own `main()`, was not compiled into the firmware); the binary contains no credentials; `ltl_logic: all tests passed`.

- [ ] **Step 4: Bench — setup mode by cable**

Flash mode on the board (hold FLASH, tap WAKE, tap RESET, release FLASH), then:

```bash
arduino-cli upload --fqbn esp8266:esp8266:generic:eesz=4M -p <PORT> --input-dir /tmp/ltl-b1 code/LTL_sensor
esptool.py --chip esp8266 --port <PORT> erase_region 0x3FB000 0x1000   # board with an old config: start clean
arduino-cli monitor -p <PORT> -c baudrate=115200
```

Tap RESET (and WAKE if the board is off). Expected on the monitor, in this order:

```
MAC:5C:CF:7F:…
SHT40:<8 hex digits>|<°C>|<%RH>
WIFI:<ssid>|<bssid>|<channel>|<rssi>      (one line per network)
FW:5.1.0+bench1
WAITING_FOR_CONFIG
```

Type, line by line (the monitor sends a newline after each line; use the bench WiFi and this Mac's IP as bridge):

```
CFG_IP:192.168.2.199/31
CFG_IP:192.168.2.199/24
CFG_GW:192.168.2.1
CFG_DNS:192.168.2.1
CFG_BRIDGE:<IP of this Mac>
CFG_SSID:<bench SSID>
CONFIG:199
CFG_PASS:<bench password>
CONFIG:199
```

Expected replies: `CFG_ERR:CFG_IP` after the `/31` line, `CFG_ERR:CONFIG` after the first `CONFIG:199` (password missing), then `CONFIG_SAVED`, `WIFI_OK`, `SETUP_DONE`.

- [ ] **Step 5: Bench — normal cycle with the stand-in**

```bash
python3 code/LTL_sensor/test/fake_bridge.py
```

Tap WAKE. Expected on the stand-in within ~2 s:
`192.168.2.199 199;<°C>;<%RH>;<adc>;<ms>;<0|1>;<rssi>;<12 hex>;<ch>;5.1.0+bench1 -> OK`
and on the scope the 3.3 V rail switches off right after the answer. Tap WAKE again: no serial output, `pinned` = 1 (learned AP). Stop the stand-in and tap WAKE: no answer, the rail stays on ~1.5 s longer, then switches off (unchanged give-up behaviour).

- [ ] **Step 6: Bench — exact reply, 60 s timeout, cable erase**

1. Start a responder that answers garbage:
   ```bash
   python3 -c "
   import socket; s=socket.socket(socket.AF_INET,socket.SOCK_DGRAM); s.bind(('',1885))
   while True:
       d,a=s.recvfrom(256); print(d); s.sendto(b'OKAY',a)"
   ```
   Tap WAKE. Expected: the datagram is resent about every 100 ms for 1.5 s (≈15 lines), then the rail switches off. Before this change any packet ended the wake.
2. Erase the config by cable (`erase_region 0x3FB000 0x1000` as above), open the monitor, tap RESET, send nothing. Expected: `WAITING_FOR_CONFIG`, then after 60 s the rail switches off (scope or bench supply current drops to the sleep current).

- [ ] **Step 7: Document and commit**

Add to `README.md`, after the section `### Battery Life Optimization`:

```markdown
### Setup Mode and Config (one firmware for all sensors)

The firmware contains no room number, network data or WiFi credentials. They live in a config record in the
EEPROM sector (flash 0x3FB000 with the 4 MB layout), behind the learned access point. A sensor without a valid
record starts in setup mode at 115200 baud: it prints `MAC:`, `SHT40:`, one `WIFI:` line per network, `FW:<version>`
and `WAITING_FOR_CONFIG`, then reads one setting per line:

| Line | Value |
|---|---|
| `CFG_IP:` | `192.168.120.253/24` (prefix 1–30) or `dhcp` |
| `CFG_GW:`, `CFG_DNS:` | `a.b.c.d` (not needed with `dhcp`) |
| `CFG_BRIDGE:` | `a.b.c.d` of the bridge host (UDP 1885, firmware download on 8266) |
| `CFG_SSID:`, `CFG_PASS:` | rest of the line, `;` and `=` allowed |
| `CONFIG:<room>` | room 1–9999, stores the record |

Answers: `CONFIG_SAVED`, `WIFI_OK`/`WIFI_FAIL`, `SETUP_DONE`; a bad line answers `CFG_ERR:<key>`. Without a
complete config within 60 s the sensor switches itself off. To configure a sensor again, erase the record by cable:
`esptool.py --chip esp8266 --port <PORT> erase_region 0x3FB000 0x1000`.

Build (always with the 4 MB layout and the signing keys next to the sketch, see *OTA updates*):
`arduino-cli compile --fqbn esp8266:esp8266:generic:eesz=4M code/LTL_sensor`.
Bench stand-in for the bridge: `python3 code/LTL_sensor/test/fake_bridge.py`.
```

Add under `## [Unreleased]` → `### Changed` in `CHANGELOG.md`:

```markdown
- **`code/LTL_sensor/LTL_sensor.ino`** — one firmware for all sensors: room, network and WiFi come from a config
  record in flash, written in a serial setup mode that replaces `code/LTL_setup/` (removed). Datagram gets the
  firmware version as 10th field; only an exact `OK` or `UPD` counts as an answer (before, any packet did).
  Pure logic in `ltl_logic.h` with a host test.
```

```bash
git add code/LTL_sensor/LTL_sensor.ino code/LTL_sensor/test/fake_bridge.py README.md CHANGELOG.md
git commit -m "feat(firmware): config in flash, setup mode, version in the datagram, exact OK/UPD"
```

---

### Task 4: Update on `UPD`

**Files:**
- Modify: `code/LTL_sensor/LTL_sensor.ino`
- Modify: `README.md`, `CHANGELOG.md`

**Interfaces:**
- Consumes: `fw_url()` (Task 1), `cfg`, `reply`, `adcValue` in `loop()` (Task 3), build command (Task 2), `fake_bridge.py --target --fw` (Task 3).
- Produces: `void doUpdate()` (returns only on failure); `const int update_volt_min` (ADC value, calibrated in Task 5); the manual OTA image recipe that plan 3 (`tool/ltl_release.py`) automates:
  `gzip -9 -k <dir>/LTL_sensor.ino.bin` then `signing.py --mode sign --privatekey code/LTL_sensor/private.key --bin <dir>/LTL_sensor.ino.bin.gz --out <dir>/ltl.bin.gz.signed`.

- [ ] **Step 1: Add the update function and threshold**

In `LTL_sensor.ino`, add `#include <ESP8266httpUpdate.h>` after `#include <WiFiUdp.h>`, and after the `volt_limit` constant:

```cpp
// Minimum battery for an OTA update (~3.7 V by the formula above): a flat cell must not brown out while the
// new image is being written. Calibrated on the bench (README, OTA updates).
const int update_volt_min = 772;   // same value as the bridge's -update-min-adc (plan 1)
```

Add this function directly above `void setup()`:

```cpp
// Download the image from the bridge and install it. The core checks the signature before anything is committed
// (ARDUINO_SIGNING); on success it restarts into the new image, which reports its new version with the next
// datagram. Returns only on failure, the old image stays in place.
void doUpdate() {
  char url[48];
  fw_url(url, sizeof(url), cfg.bridge);
  WiFiClient client;
  ESPhttpUpdate.rebootOnUpdate(true);
  digitalWrite(MARK_PIN, HIGH);   // scope: duration of the download
  ESPhttpUpdate.update(client, url);
  digitalWrite(MARK_PIN, LOW);
}
```

Replace the end of `loop()`:

```cpp
  // OK, UPD (handled from the next firmware step on) and no answer all end here: cut power.
  digitalWrite(DONE, HIGH);
}
```

with:

```cpp
  // UPD: install the new image (only with enough battery). OK, failure and no answer: cut power.
  if (reply == REPLY_UPD && adcValue >= update_volt_min) doUpdate();
  digitalWrite(DONE, HIGH);
}
```

- [ ] **Step 2: Build two versions and the OTA image**

```bash
SIGN=~/Library/Arduino15/packages/esp8266/hardware/esp8266/3.1.2/tools/signing.py
for v in bench2 bench3; do
  printf '#define FW_VERSION "%s"\n' "5.1.0+$v" > code/LTL_sensor/fw_version.h
  arduino-cli compile --fqbn esp8266:esp8266:generic:eesz=4M \
    --output-dir /tmp/ltl-$v code/LTL_sensor | tail -1
done
rm -f code/LTL_sensor/fw_version.h
gzip -9 -k -f /tmp/ltl-bench3/LTL_sensor.ino.bin
python3 $SIGN --mode sign --privatekey code/LTL_sensor/private.key \
  --bin /tmp/ltl-bench3/LTL_sensor.ino.bin.gz --out /tmp/ltl-bench3/ltl.bin.gz.signed
ls -l /tmp/ltl-bench3/ltl.bin.gz.signed
```

Expected: two successful builds, `Signed binary: /tmp/ltl-bench3/ltl.bin.gz.signed`, file size roughly 250–350 KB.

- [ ] **Step 3: Bench — successful update**

Cable-flash `bench2` (`arduino-cli upload … --input-dir /tmp/ltl-bench2 code/LTL_sensor`; the config from Task 3 stays, so no setup mode). Start:

```bash
python3 code/LTL_sensor/test/fake_bridge.py --target 5.1.0+bench3 --fw /tmp/ltl-bench3/ltl.bin.gz.signed
```

Tap WAKE. Expected on the stand-in:

```
… 199;…;5.1.0+bench2 -> UPD
HTTP GET /fw/ltl.bin from 192.168.2.199: <size> bytes
… 199;…;5.1.0+bench3 -> OK            (a few seconds later, without pressing WAKE: the restart runs a normal cycle)
```

On the scope: `MARK_PIN` HIGH for the download, the rail stays on through the restart and switches off after the final `OK`. Write down the total time from `UPD` to power off (needed for Task 5).

- [ ] **Step 4: Bench — low battery skips the update**

Power the board from the bench supply at 3.55 V (below the threshold, above `volt_limit`), cable-flash `bench2` again, keep the stand-in running as in Step 3, tap WAKE. Expected: `…;5.1.0+bench2 -> UPD`, no HTTP GET, rail switches off right after the answer. Back to 4.0 V: the next wake updates.

- [ ] **Step 5: Document and commit**

Add to `README.md` after the setup-mode section:

```markdown
### OTA Updates (firmware side)

The bridge answers every datagram with `OK` or `UPD`. On `UPD` (and with the battery above `update_volt_min`,
~3.7 V) the sensor keeps its power on, downloads `http://<bridge>:8266/fw/ltl.bin` with `ESPhttpUpdate`, and the
core checks the image's signature before writing it. Success: restart into the new image, which sends its new
version right away. Any failure: power off, the old image keeps running.

Signing uses the core's automatic mode: `public.key` (committed) and `private.key` (never committed, maintainer's
Mac only, backed up in the password manager) lie next to `LTL_sensor.ino`. Without them the sketch does not compile,
so there is no firmware that would accept unsigned updates. OTA image by hand (`tool/ltl_release.py` automates it):
`gzip -9` the `.bin`, then `signing.py --mode sign --privatekey code/LTL_sensor/private.key --bin <bin.gz> --out
ltl.bin.gz.signed`. The first cable flash is not signature-checked: physical access is trusted.
```

Add under `## [Unreleased]` → `### Added` in `CHANGELOG.md`:

```markdown
- **`code/LTL_sensor/LTL_sensor.ino`** — OTA update on the bridge's `UPD`: signed, gzip-compressed image from
  `http://<bridge>:8266/fw/ltl.bin`, only with the battery above ~3.7 V; unsigned builds do not compile.
```

```bash
git add code/LTL_sensor/LTL_sensor.ino README.md CHANGELOG.md
git commit -m "feat(firmware): signed OTA update on UPD"
```

---

### Task 5: Bench checks before relying on OTA

These close the spec's open points that concern the sensor. No code changes except the calibrated threshold; record every result in the README. Stop and report if a result contradicts an expectation marked **gate**.

**Files:**
- Modify: `code/LTL_sensor/LTL_sensor.ino` (`update_volt_min` only, if calibration changes it)
- Modify: `README.md`, `CHANGELOG.md`

**Interfaces:**
- Consumes: builds and images from Task 4, `fake_bridge.py`.
- Produces: measured values for plan 1 (bridge) and plan 3 (tool): update duration, the TPL5111 window, the calibrated `update_volt_min`.

- [ ] **Step 1: TPL5111 without DONE (gate)**

Throwaway sketch, not committed, saved as `/tmp/nodone/nodone.ino`:

```cpp
// Never asserts DONE: shows what the TPL5111 does when the ESP keeps running past one interval.
void setup() { pinMode(13, OUTPUT); pinMode(15, OUTPUT); digitalWrite(15, LOW); }
void loop() { digitalWrite(13, (millis() / 500) % 2); delay(10); }
```

```bash
arduino-cli compile --fqbn esp8266:esp8266:generic:eesz=4M /tmp/nodone
arduino-cli upload --fqbn esp8266:esp8266:generic:eesz=4M -p <PORT> /tmp/nodone
```

(This sketch has no signing guard and no keys; it is never distributed.) Scope: channel 1 the 3.3 V rail, channel 2 GPIO13, roll mode, 20 minutes. Tap WAKE once. Record: how long the rail stays on, whether it switches off at the next timer interval, and how long it stays off. **Gate:** the time the rail stays on after a wake must be at least 3× the update time from Task 4 Step 3. If it is shorter, stop: the update cannot rely on a single interval, and the spec needs revising.

Re-flash the real firmware afterwards (`--input-dir /tmp/ltl-bench3`).

- [ ] **Step 2: Signature rejection (gate)**

```bash
SIGN=~/Library/Arduino15/packages/esp8266/hardware/esp8266/3.1.2/tools/signing.py
openssl genrsa -out /tmp/foreign.key 2048
python3 $SIGN --mode sign --privatekey /tmp/foreign.key \
  --bin /tmp/ltl-bench3/LTL_sensor.ino.bin.gz --out /tmp/foreign.bin.gz.signed
```

Cable-flash `bench2`, then run the stand-in three times, tapping WAKE once per run and waiting for the second datagram (tap WAKE again after the power-off):

1. `--target 5.1.0+bench3 --fw /tmp/foreign.bin.gz.signed` → expected: `UPD`, `HTTP GET`, power off, next wake still reports `5.1.0+bench2`.
2. `--target 5.1.0+bench3 --fw /tmp/ltl-bench3/LTL_sensor.ino.bin` (unsigned) → expected: same as 1.
3. `--target 5.1.0+bench3 --fw /tmp/ltl-bench3/ltl.bin.gz.signed` → expected: next datagram reports `5.1.0+bench3`.

**Gate:** 1 and 2 must not change the version.

- [ ] **Step 3: Config and learned AP survive the update**

After Step 2.3: the updated sensor sent its datagram with room 199 and the static IP without entering setup mode (no `WAITING_FOR_CONFIG` on the monitor, if connected), and the following wake reports `pinned` = 1. This confirms the OTA did not touch the EEPROM sector (spec open point "Config area").

- [ ] **Step 4: Calibrate the update threshold**

On three boards: bench supply at 3.70 V, tap WAKE with `fake_bridge.py` (OK only) running, read `adc` from the datagram; repeat at 3.30 V to check `volt_limit`. Set `update_volt_min` to the highest of the three 3.70 V readings (so no board updates below 3.7 V) and note the value for plan 1's `-update-min-adc`, which must match, keep `volt_limit` unless a 3.30 V reading is above 690 + 10. If the boards differ by more than ±15, note it for the spec's "per-board offset" idea; do not implement it here.

- [ ] **Step 5: Migration flash of one existing sensor**

Take one sensor running the old per-room firmware (room 253 at home), flash `bench3` by cable with the 4 MB layout, configure it in setup mode with its old room, static IP, home WiFi and the bridge address, then put it back. Expected: datagrams with 10 fields. Note for plan 1 (bridge): the home bridge (`ltl_udp_bridge.py`) ignores 10-field datagrams, so until the Go bridge runs, point `CFG_BRIDGE` of this sensor at a Mac running `fake_bridge.py`, or keep the sensor on the old firmware.

- [ ] **Step 6: Record and commit**

Add to `README.md` under *OTA Updates (firmware side)* a table with the measured values:

```markdown
| Bench result (board V5, core 3.1.2) | Value |
|---|---|
| `arduino-cli compile` runs automatic signing | yes (`Enabling binary signing`, `.bin.signed`) |
| OTA image size (gzip, signed) | <from Task 4 Step 2> |
| Update time, `UPD` to power off | <from Task 4 Step 3> |
| TPL5111 without DONE: rail stays on for | <from Step 1> |
| Foreign key / unsigned image | rejected, old version keeps running |
| Config and learned AP after OTA | kept |
| `update_volt_min` (3.70 V) | <calibrated value> |
```

Fill the placeholders `<…>` with the measured numbers before committing (they are the output of this task, not open items).

```bash
git add README.md CHANGELOG.md code/LTL_sensor/LTL_sensor.ino
git commit -m "docs(firmware): OTA bench results, calibrated update threshold"
```

---

## Self-Review

- **Spec coverage:** 2a config record, offsets, no credentials compiled in → Tasks 1, 3; runtime mask check → Task 1 (`cfg_line`). 2b setup mode, self-test lines, `FW:`, `WAITING_FOR_CONFIG`, `CFG_*`, `CONFIG:<room>`, `CONFIG_SAVED`, `WIFI_OK`/`WIFI_FAIL`, `SETUP_DONE`, 60 s → Task 3; cable erase → Task 3 Step 6, README. 2c 10-field datagram, `fw` ≤ 20 chars, exact compare, unchanged timeouts and pins → Tasks 1–3. 2d battery check, `ESPhttpUpdate`, `MARK_PIN` HIGH, failure → `DONE` → Task 4. 2e automatic signing, committed `public.key`, gitignored `private.key`, gzip then sign, unsigned cable flash → Tasks 2, 4, 5. Open points: TPL5111 → Task 5 Step 1; config area/OTA untouched → Task 5 Step 3, flash address in Decisions; flash layout option → Decision 1, Task 2; battery threshold → Task 5 Step 4; signing with `arduino-cli` → Decision 12, Task 2 Step 4. Signature trailer format for the Go verifier is plan 1's (out of scope here). Migration step 3 → Task 5 Step 5 (manual; plan 3 automates it). Release build and `fw_version.h` from `VERSION` + git hash → plan 3. Shared values checked against plans 1 and 3: `fw_version.h` / `FW_VERSION` charset and length, update threshold 772.
- **Placeholders:** none in code; the `<…>` cells in Task 5 Step 6 are measured values that the task itself produces.
- **Type consistency:** `cfg_line`/`CfgResult`, `format_datagram`, `parse_reply`/`Reply`, `fw_url`, `valid_fw_version`, `config_valid`, `is_dhcp`, `ip4`, `applyNetwork`, `CFG_OFFSET`, `update_volt_min`, `doUpdate` are used with the signatures defined in Tasks 1, 3 and 4.
