# OTA Part 3: Programmer Tool, Releases and Grafana Monitoring Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Teachers flash the signed release image and configure a sensor over serial without a compiler, start OTA rollouts with two buttons, the maintainer publishes signed releases with one command, and Grafana shows the firmware state of every sensor.

**Architecture:** `tool/ltl_programmer.py` keeps its pattern: pure, unit-tested helper functions at the top, the Textual TUI below. Downloads come from the public GitHub Releases API (stdlib `urllib`), flashing uses `esptool` as a Python module, the bridge admin API is plain HTTP with a bearer token. `tool/ltl_release.py` (maintainer only) and `tool/ltl_grafana.py` (dashboard + alert rules via the Grafana HTTP API) are new standalone scripts with their own pure helpers and tests.

**Tech Stack:** Python 3.10+, Textual, pyserial, esptool ≥ 5.0 (pip), arduino-cli + ESP8266 core (maintainer only), GitHub CLI `gh` (maintainer only), Grafana 13 HTTP API, InfluxDB 2 Flux.

**Spec:** `docs/superpowers/specs/2026-12-16-ota-updates-design.md` (sections 3, 5, 6 and the tool side of *Migration*). Plans 1 (Go bridge, `2026-12-16-ota-1-go-bridge.md`) and 2 (firmware, `2026-12-16-ota-2-firmware.md`) implement the other side of every contract listed below.

## Global Constraints

Copied from the spec; every task implicitly includes them.

- Serial setup protocol, 115200 baud. Firmware prints self-test lines `MAC:`, `SHT40:<serial>|<°C>|<%RH>` or `SHT40:NOT_FOUND`, `WIFI:<ssid>|<bssid>|<channel>|<rssi>`, then `FW:<version>`, then `WAITING_FOR_CONFIG`.
- Tool sends one key per line, value = rest of the line (SSIDs and passwords may contain `;` or `=`): `CFG_IP:192.168.120.253/24`, `CFG_GW:…`, `CFG_DNS:…`, `CFG_BRIDGE:…`, `CFG_SSID:…`, `CFG_PASS:…`, then `CONFIG:<room>` commits.
- Firmware answers `CONFIG_SAVED`, then `WIFI_OK`/`WIFI_FAIL`, then `SETUP_DONE`, then starts the normal cycle. No complete config within **60 s** → the sensor switches itself off.
- Room 1–9999, independent of the IP address. Static IP = `CFG_IP:a.b.c.d/nn` with prefix 1–30; DHCP = the literal `CFG_IP:dhcp`, then `CFG_GW` and `CFG_DNS` are optional (the tool omits them).
- Config limits from the firmware record: `ssid[33]`, `pass[65]` (so at most 32 and 64 characters).
- `fw` = `VERSION` plus the short git hash, max. 20 characters, e.g. `5.1.0+ab12cd3`.
- Release assets: `ltl-<version>.bin` (cable flash, signed) and `ltl-<version>.bin.gz.signed` (OTA). `gzip -9` first, then sign the `.gz` (`signing.py --mode sign`).
- `gh release create v<version>` with both assets and the CHANGELOG section as release notes. Flash size fixed to 4 MB (ESP-12F).
- `ltl_release.py` refuses to run without `code/LTL_sensor/private.key`. `public.key` is committed, `private.key` is gitignored.
- Teachers: no keys, no compiler, no SSH. `arduino-cli` is no longer needed for flashing. `substitute_template()`, `SETUP_SKETCH_DIR` and the compile phase are removed.
- Credentials: `mqtt_server` is renamed to `bridge_server`, `mqtt_port` is dropped, new field `bridge_token`. Both stay in the gitignored `credentials_<location>.h`.
- Bridge: UDP 1885, HTTP 8266, `GET /fw/ltl.bin`, `PUT /admin/release`, `PUT /admin/rollout` (`rooms` = canary list or `"all"`; also resumes a halted rollout). The bridge refuses unsigned or foreign images.
- "Update sensors": fetch the latest signed OTA asset, show version and release notes, upload it (`PUT /admin/release`), ask for the canary room (default: last room flashed), set `rooms: [<canary>]`. "Roll out to all": `PUT /admin/rollout` with `"all"`, after confirmation.
- InfluxDB: `ltl` gets the text field `fw`; new measurement `ltl_ota`, tag `room`, fields `event` (`offered`, `started`, `succeeded`, `failed`, `rejected`, `halted`), `version`, `attempt`.
- Dashboard "LTL Firmware": stat *X / N on target version*; bar chart sensors per version; table per room: room, version, last seen, battery, RSSI, attempts; state timeline version per room over time.
- Alerts: room silent for more than 15 min after `UPD`; room used all 3 attempts; rollout halted.
- Update threshold (~3.7 V): raw ADC value **772**, used by bridge (plan 1) and firmware (plan 2). An update is only offered/started above it.

## Decisions Taken in This Plan

Where the spec leaves a detail open, this plan picks the simplest option. Items marked **contract** must match plans 1 and 2.

1. **contract** – Admin auth header: `Authorization: Bearer <bridge_token>`.
2. **contract** – `PUT /admin/release?version=<fw, URL-encoded>`, body = raw bytes of `ltl-<version>.bin.gz.signed`, `Content-Type: application/octet-stream`. Success = HTTP 200; any other status carries a plain-text reason that the tool shows verbatim.
3. **contract** – `PUT /admin/rollout`, body `{"rooms": [253]}` or `{"rooms": "all"}`, `Content-Type: application/json`, success = HTTP 200.
4. **contract** – Site-wide `ltl_ota` events (`halted`, `rejected`) carry **no** `room` tag; Flux selects them with `not exists r.room`, room events with `exists r.room`. `version` is the target version of the event. `attempt` is an integer.
5. **contract** – Firmware version injection: the release build writes `fw_version.h` (`#define FW_VERSION "<fw>"`) into the temporary sketch copy. The firmware includes it with `__has_include` and falls back to `"0.0.0+dev"`.
6. **contract** – Flash layout FQBN `esp8266:esp8266:generic:eesz=4M` (4 MB, no file system, largest OTA space). EEPROM sector at flash offset `0x3FB000`. `ltl_release.py` checks `_EEPROM_start` in the ELF and refuses to publish if the layout differs (spec open point *Config area*).
7. GitHub asset names use `-` instead of `+` (`ltl-5.1.0-ab12cd3.bin`), because `+` is not safe in release asset names. The tool turns the name back into `5.1.0+ab12cd3`. Tag = `v<VERSION>` without the hash, created on the built commit (`--target <sha>`).
8. Every cable flash also writes an erased EEPROM sector (4096 × `0xFF` at `0x3FB000`) in the same esptool call. This forces setup mode even on a sensor that was configured before (re-assign / re-test). A separate "erase config" action is skipped; flashing does it.
9. The room (and IP) is asked **before** flashing, so the `CFG_*` lines go out right after `WAITING_FOR_CONFIG`, well inside the 60 s window.
10. Sensor IP: empty input = `<net_prefix>.<room>` (rooms 1–254 only), `dhcp` = `CFG_IP:dhcp` without `CFG_GW`/`CFG_DNS`, otherwise an explicit `a.b.c.d`. Rooms above 254 need an explicit IP or `dhcp`.
11. `WIFI_FAIL` is a warning, not an error: a sensor configured on the bench for another site cannot reach that site's WiFi.
12. Old credentials files are upgraded in place on first use (`mqtt_server` → `bridge_server`, `mqtt_port` removed, empty `bridge_token` added).
13. Releases are downloaded from `https://api.github.com/repos/ThomasStolt/LongTermEnvLogger/releases/latest` without login and cached in `tool/.cache/`.
14. Grafana: `tool/ltl_grafana.py` takes host, token file, datasource UID and bucket as arguments, so nothing site-specific is committed. The repo's `grafana/` directory stays gitignored. Rules are published with the legacy provisioning endpoint `PUT /api/v1/provisioning/folder/{uid}/rule-groups/{group}` with `X-Disable-Provenance: true`, so teachers can still edit them in the UI. Contact points and notification policies are the site's existing defaults.
15. Target version for the stat panel = the `version` of the newest `ltl_ota` record. Without any `ltl_ota` data the stat shows `no rollout`.
16. Battery is shown as the raw ADC value (`volt`), because the ADC-to-volt factor differs per board (spec open point *Battery thresholds*). The update threshold is ADC 772: a room below it in the *Rooms* table will not get an update.
17. **contract** – The bridge writes the `room` tag zero-padded with `%03d` (`007`, `253`, `1253`). The Flux queries never compare room strings; the *Rooms* table sorts by `int(v: r.room)`, and alert labels show the padded value. The tool never parses room tags: it sends rooms as integers (`CONFIG:<room>`, `{"rooms": [253]}`) and keeps its own `f"{room:03d}"` registry format.

## File Structure

| File | Responsibility |
|---|---|
| `tool/ltl_programmer.py` (modify) | Pure helpers (credentials, setup protocol, releases, esptool args, bridge admin client) and the TUI workflow (flash, update, roll out) |
| `tool/arduino_config.py` (modify) | `ESPTOOL_BAUD`, `EEPROM_SECTOR`; `BOARD_FQBN` is removed |
| `tool/requirements.txt` (modify) | adds `esptool>=5.0` |
| `tool/tests/test_utils.py` (modify) | tests for the changed helpers; `substitute_template` and MQTT tests go away |
| `tool/tests/test_net.py` (create) | release download and bridge admin client against a local `http.server` |
| `tool/ltl_release.py` (create) | maintainer release: build, check, sign, publish |
| `tool/tests/test_release.py` (create) | pure helpers of `ltl_release.py` |
| `tool/ltl_grafana.py` (create) | builds and publishes the "LTL Firmware" dashboard and three alert rules, then verifies every query |
| `tool/tests/test_grafana.py` (create) | dashboard and rule builder |
| `credentials.example.h` (modify) | `bridge_server`, `bridge_token` |
| `.gitignore`, `README.md`, `CHANGELOG.md` (modify) | cache, dist, private key; docs for teachers and maintainer |

---

### Task 1: Credentials point to the bridge

**Files:**
- Modify: `tool/ltl_programmer.py:101-260` (credentials helpers), `:508-636` (`NetworkConfigModal`), `:640-800` (`NewCredentialsModal`), `:1499-1522` (`_update_creds_info`), `:1597-1621` (`action_ctx_edit`)
- Modify: `credentials.example.h`
- Test: `tool/tests/test_utils.py`

**Interfaces:**
- Produces: `read_network_from_credentials(cred_path) -> dict | None` with keys `net_prefix`, `net_mask`, `gateway`, `dns_server`, `bridge_server`, `bridge_token` (no `mqtt_*`); `read_password_from_credentials(cred_path) -> str | None`; `upgrade_credentials_text(content: str) -> str`; `write_network_to_credentials(cred_path, updates)` and `write_credentials_file(cred_path, fields)` take `bridge_server` and `bridge_token` instead of `mqtt_server`/`mqtt_port`.

- [ ] **Step 1: Write the failing tests**

In `tool/tests/test_utils.py`, change `_VALID_CREDS` so its last two lines are:

```python
const char*    bridge_server = "10.0.5.2";
const char*    bridge_token  = "s3cr3t-token";
```

Replace `test_read_network_valid`, `test_read_network_missing_mqtt_server`, `test_read_network_nonstandard_port`, `test_write_network_roundtrip` and every other test that uses `mqtt_server`/`mqtt_port` keys (`grep -n mqtt tool/tests/test_utils.py`) with:

```python
def test_read_network_valid(tmp_path):
    cred = tmp_path / "credentials_Test.h"
    cred.write_text(_VALID_CREDS)
    assert read_network_from_credentials(cred) == {
        "net_prefix": "10.0.5",
        "net_mask": 24,
        "bridge_server": "10.0.5.2",
        "bridge_token": "s3cr3t-token",
        "gateway": "10.0.5.1",
        "dns_server": "8.8.8.8",
    }


def test_read_network_missing_bridge_server(tmp_path):
    cred = tmp_path / "credentials_Test.h"
    cred.write_text(_VALID_CREDS.replace('const char*    bridge_server = "10.0.5.2";\n', ""))
    assert read_network_from_credentials(cred) is None


def test_read_network_token_optional(tmp_path):
    cred = tmp_path / "credentials_Test.h"
    cred.write_text(_VALID_CREDS.replace('const char*    bridge_token  = "s3cr3t-token";\n', ""))
    assert read_network_from_credentials(cred)["bridge_token"] == ""


def test_upgrade_credentials_text_renames_mqtt():
    old = ('const char*    password    = "pw";\n'
           'const char*    mqtt_server = "192.168.120.2";\n'
           "const int      mqtt_port   = 1883;  // comment\n")
    new = upgrade_credentials_text(old)
    assert 'bridge_server = "192.168.120.2";' in new
    assert "mqtt" not in new
    assert 'bridge_token = "";' in new
    assert upgrade_credentials_text(new) == new  # idempotent


def test_write_network_roundtrip(tmp_path):
    cred = tmp_path / "credentials_Test.h"
    cred.write_text(_VALID_CREDS)
    updates = {"net_prefix": "172.16.0", "net_mask": 16, "gateway": "172.16.0.1",
               "dns_server": "8.8.4.4", "bridge_server": "172.16.0.10", "bridge_token": "abc123"}
    write_network_to_credentials(cred, updates)
    assert read_network_from_credentials(cred) == updates


def test_read_password(tmp_path):
    cred = tmp_path / "credentials_Test.h"
    cred.write_text('const char*    password    = "p;w=1";\n')
    assert read_password_from_credentials(cred) == "p;w=1"
```

In `test_write_credentials_file_roundtrip` and `test_write_credentials_file_contains_ssid`, replace `"mqtt_server": …, "mqtt_port": …` in the `fields` dict with `"bridge_server": "10.0.5.2", "bridge_token": "t"`. Add `upgrade_credentials_text` and `read_password_from_credentials` to the import list.

- [ ] **Step 2: Run tests to verify they fail**

Run: `cd tool && pytest tests/test_utils.py -v`
Expected: FAIL with `ImportError: cannot import name 'upgrade_credentials_text'`

- [ ] **Step 3: Implement**

In `tool/ltl_programmer.py`, replace `read_ssid_from_credentials` with a shared reader and add the new helpers:

```python
def _read_c_string(cred_path: Path, name: str) -> str | None:
    """Value of `const char* <name> = "...";` in a credentials file."""
    try:
        m = re.search(rf'const\s+char\s*\*\s*{name}\s*=\s*"([^"]*)"', cred_path.read_text())
    except OSError:
        return None
    return m.group(1) if m else None


def read_ssid_from_credentials(cred_path: Path) -> str | None:
    return _read_c_string(cred_path, "ssid")


def read_password_from_credentials(cred_path: Path) -> str | None:
    return _read_c_string(cred_path, "password")


def upgrade_credentials_text(content: str) -> str:
    """Files from before OTA: mqtt_server becomes bridge_server, mqtt_port goes, an empty bridge_token is added."""
    content = re.sub(r'const\s+char\s*\*\s*mqtt_server(\s*=)', r'const char*    bridge_server\1', content)
    content = re.sub(r'^const\s+int\s+mqtt_port\s*=.*\n?', '', content, flags=re.M)
    if not re.search(r'const\s+char\s*\*\s*bridge_token\s*=', content):
        content = content.rstrip("\n") + '\nconst char*    bridge_token = "";  // admin token of the bridge\n'
    return content
```

In `read_network_from_credentials`, replace the `m_server`/`m_port` lines, the `if not all(...)` check and the returned dict:

```python
    m_server = re.search(r'const\s+char\s*\*\s*bridge_server\s*=\s*"([^"]*)"', content)
    m_token = re.search(r'const\s+char\s*\*\s*bridge_token\s*=\s*"([^"]*)"', content)
    if not all([m_mask, m_server]):
        return None
    ...
    return {
        "net_prefix": f"{octet_map['a']}.{octet_map['b']}.{octet_map['c']}",
        "net_mask": int(m_mask.group(1)),
        "bridge_server": m_server.group(1),
        "bridge_token": m_token.group(1) if m_token else "",
        "gateway": _parse_ip("gw") or fallback,
        "dns_server": _parse_ip("dns") or fallback,
    }
```

In `write_network_to_credentials`, delete `_set_int` and the two `mqtt_*` setter calls. Upgrade the text first, then set the bridge values:

```python
    content = upgrade_credentials_text(cred_path.read_text())
    ...
    _set_str("bridge_server", updates["bridge_server"])
    _set_str("bridge_token", updates["bridge_token"])
```

In `write_credentials_file`, replace the `// MQTT broker` block with:

```python
        "// Bridge host: sensors send UDP 1885 and download firmware from HTTP 8266 there\n"
        f'const char*    bridge_server = "{fields["bridge_server"]}";\n'
        "// Admin token of the bridge (PUT /admin/release, /admin/rollout) — keep secret\n"
        f'const char*    bridge_token  = "{fields["bridge_token"]}";\n'
```

In `NetworkConfigModal.compose` and `NewCredentialsModal.compose`, replace the two MQTT label/input pairs with (prefix `nc-`/`ncf-` as in each modal):

```python
            yield Label("Bridge  (IP address)", classes="nc-label")
            yield Input(value=self._net["bridge_server"], id="nc-bridge", classes="nc-input")
            yield Label("Bridge admin token", classes="nc-label")
            yield Input(value=self._net["bridge_token"], id="nc-token", classes="nc-input", password=True)
```

(`NewCredentialsModal` has no `self._net`; use empty values.) In both `_try_save` methods, replace the MQTT validation with `if not _valid_ip4(bridge): error.update("Invalid bridge IP  (e.g. 192.168.120.2)"); return` and put `"bridge_server": bridge, "bridge_token": token` in the dismissed dict.

In `_update_creds_info` and `action_ctx_edit`, upgrade the file before reading it:

```python
        cred_path.write_text(upgrade_credentials_text(cred_path.read_text()))
        net = read_network_from_credentials(cred_path)
```

Replace the MQTT line of the info block with:

```python
                f"[white]Bridge     [/white]   {net['bridge_server']}"
                f"   token {'set' if net['bridge_token'] else '[yellow]missing[/yellow]'}\n"
```

In `credentials.example.h`, replace the MQTT block (last four lines) with:

```cpp
// Bridge host (IP address; no hostname). Sensors send UDP 1885 there and download firmware from HTTP 8266.
// The programmer tool sends this value to the sensor during setup; it is not compiled into the firmware.
const char*    bridge_server = "192.168.120.2";
// Admin token of the bridge for "Update sensors" / "Roll out to all". Keep secret.
const char*    bridge_token  = "";
```

- [ ] **Step 4: Run tests to verify they pass**

Run: `cd tool && pytest -v`
Expected: all PASS (the `substitute_template` tests still pass; they go in Task 4).

- [ ] **Step 5: Commit**

```bash
git add tool/ltl_programmer.py tool/tests/test_utils.py credentials.example.h
git commit -m "feat(tool): credentials name the bridge and its admin token instead of MQTT"
```

---

### Task 2: Setup protocol helpers

**Files:**
- Modify: `tool/ltl_programmer.py:48-92` (`parse_serial_output`), new helpers after it
- Test: `tool/tests/test_utils.py`

**Interfaces:**
- Consumes: `read_network_from_credentials()` dict from Task 1.
- Produces: `MAX_ROOM = 9999`; `parse_serial_output(lines)` additionally returns `fw: str | None`, `waiting_config: bool`, `config_saved: bool`; `sensor_ip(net: dict, room: int, ip_text: str = "") -> str` (raises `ValueError`); `build_config_lines(net: dict, ssid: str, password: str, room: int, ip: str) -> list[str]` (raises `ValueError`).

- [ ] **Step 1: Write the failing tests**

```python
def test_parse_setup_mode_lines():
    r = parse_serial_output(["MAC:AA:BB:CC:DD:EE:FF", "FW:5.1.0+ab12cd3", "WAITING_FOR_CONFIG"])
    assert r["fw"] == "5.1.0+ab12cd3"
    assert r["waiting_config"] is True
    assert r["config_saved"] is False
    r = parse_serial_output(["CONFIG_SAVED", "WIFI_OK", "SETUP_DONE"])
    assert r["config_saved"] and r["wifi_ok"] and r["done"]


_NET = {"net_prefix": "192.168.120", "net_mask": 24, "gateway": "192.168.120.1",
        "dns_server": "192.168.120.1", "bridge_server": "192.168.120.2", "bridge_token": ""}


def test_sensor_ip_default_and_explicit():
    assert sensor_ip(_NET, 253) == "192.168.120.253"
    assert sensor_ip(_NET, 1253, "10.1.4.233") == "10.1.4.233"
    assert sensor_ip(_NET, 1253, "DHCP") == "dhcp"


@pytest.mark.parametrize("room,text", [(255, ""), (12, "192.168.120"), (12, "1.2.3.256")])
def test_sensor_ip_rejects(room, text):
    with pytest.raises(ValueError):
        sensor_ip(_NET, room, text)


def test_build_config_lines_order_and_values():
    lines = build_config_lines(_NET, "Schule;WLAN=1", "p=w;x", 253, "192.168.120.253")
    assert lines == [
        "CFG_IP:192.168.120.253/24",
        "CFG_GW:192.168.120.1",
        "CFG_DNS:192.168.120.1",
        "CFG_BRIDGE:192.168.120.2",
        "CFG_SSID:Schule;WLAN=1",
        "CFG_PASS:p=w;x",
        "CONFIG:253",
    ]


def test_build_config_lines_dhcp_omits_gw_dns():
    assert build_config_lines(_NET, "s", "p", 1253, "dhcp") == [
        "CFG_IP:dhcp", "CFG_BRIDGE:192.168.120.2", "CFG_SSID:s", "CFG_PASS:p", "CONFIG:1253"]


def test_build_config_lines_rejects_bad_mask():
    with pytest.raises(ValueError):
        build_config_lines({**_NET, "net_mask": 31}, "s", "p", 1, "192.168.120.1")


@pytest.mark.parametrize("ssid,pw,room", [("a" * 33, "p", 1), ("s", "p" * 65, 1), ("s\n", "p", 1), ("s", "p", 0), ("s", "p", 10000)])
def test_build_config_lines_rejects(ssid, pw, room):
    with pytest.raises(ValueError):
        build_config_lines(_NET, ssid, pw, room, "dhcp")
```

Add `sensor_ip`, `build_config_lines`, `MAX_ROOM` to the imports.

- [ ] **Step 2: Run tests to verify they fail**

Run: `cd tool && pytest tests/test_utils.py -v -k "setup_mode or sensor_ip or config_lines"`
Expected: FAIL with `ImportError: cannot import name 'sensor_ip'`

- [ ] **Step 3: Implement**

In `parse_serial_output`, add `"fw": None, "waiting_config": False, "config_saved": False,` to `result` and these branches before `elif line == "WIFI_OK":`:

```python
        elif line.startswith("FW:"):
            result["fw"] = line[3:]
        elif line == "WAITING_FOR_CONFIG":
            result["waiting_config"] = True
        elif line == "CONFIG_SAVED":
            result["config_saved"] = True
```

Change its docstring to `"""Parse serial lines of the firmware's setup mode."""`. Add below it:

```python
MAX_ROOM = 9999   # room is independent of the IP address (spec 2a)


def _valid_ip4(s: str) -> bool:
    parts = s.split(".")
    return len(parts) == 4 and all(p.isdigit() and 0 <= int(p) <= 255 for p in parts)


def sensor_ip(net: dict, room: int, ip_text: str = "") -> str:
    """IP for CFG_IP: empty → <net_prefix>.<room> (rooms 1–254), 'dhcp' → 'dhcp', else an explicit a.b.c.d."""
    ip_text = ip_text.strip().lower()
    if ip_text == "dhcp":
        return "dhcp"
    if not ip_text:
        if not 1 <= room <= 254:
            raise ValueError("Rooms above 254 need an explicit IP address or dhcp")
        ip_text = f"{net['net_prefix']}.{room}"
    if not _valid_ip4(ip_text):
        raise ValueError(f"Invalid IP address: {ip_text}")
    return ip_text


def build_config_lines(net: dict, ssid: str, password: str, room: int, ip: str) -> list[str]:
    """Lines the tool sends after WAITING_FOR_CONFIG; CONFIG:<room> last, it commits the record."""
    if not 1 <= room <= MAX_ROOM:
        raise ValueError(f"Room must be 1–{MAX_ROOM}")
    if len(ssid) > 32 or len(password) > 64:
        raise ValueError("SSID max. 32, password max. 64 characters")
    if any(c in v for v in (ssid, password) for c in "\r\n"):
        raise ValueError("SSID and password must not contain line breaks")
    if ip == "dhcp":   # firmware: literal CFG_IP:dhcp, gateway and DNS come from DHCP
        net_lines = ["CFG_IP:dhcp"]
    else:
        if not 1 <= int(net["net_mask"]) <= 30:
            raise ValueError("Subnet prefix must be 1–30")
        net_lines = [f"CFG_IP:{ip}/{net['net_mask']}", f"CFG_GW:{net['gateway']}", f"CFG_DNS:{net['dns_server']}"]
    return net_lines + [
        f"CFG_BRIDGE:{net['bridge_server']}",
        f"CFG_SSID:{ssid}",
        f"CFG_PASS:{password}",
        f"CONFIG:{room}",
    ]
```

Remove the now duplicated local `_valid_ip4` helpers inside `NetworkConfigModal._try_save` and `NewCredentialsModal._try_save` (they call the module-level one).

- [ ] **Step 4: Run tests to verify they pass**

Run: `cd tool && pytest -v`
Expected: all PASS

- [ ] **Step 5: Commit**

```bash
git add tool/ltl_programmer.py tool/tests/test_utils.py
git commit -m "feat(tool): setup-mode protocol helpers (CFG_* lines, sensor IP, FW/CONFIG_SAVED parsing)"
```

---

### Task 3: Find and download the latest release

**Files:**
- Modify: `tool/ltl_programmer.py` (helpers after `detect_ports`), `.gitignore`
- Create: `tool/tests/test_net.py`
- Test: `tool/tests/test_utils.py`, `tool/tests/test_net.py`

**Interfaces:**
- Produces: `GITHUB_REPO = "ThomasStolt/LongTermEnvLogger"`, `CACHE_DIR: Path` (`tool/.cache`), `asset_version(name: str) -> str | None`, `pick_release_assets(release: dict) -> dict` with keys `tag`, `notes`, `version`, `bin`, `ota` (each asset `{"name", "url"}`), `fetch_latest_release(repo=GITHUB_REPO) -> dict` (same shape), `download_cached(asset: dict, cache_dir: Path = CACHE_DIR) -> Path`.

- [ ] **Step 1: Write the failing tests**

In `tool/tests/test_utils.py`:

```python
def test_asset_version():
    assert asset_version("ltl-5.1.0-ab12cd3.bin") == "5.1.0+ab12cd3"
    assert asset_version("ltl-5.1.0-ab12cd3.bin.gz.signed") == "5.1.0+ab12cd3"
    assert asset_version("Source code.zip") is None


def test_pick_release_assets():
    release = {"tag_name": "v5.1.0", "body": "- fixes", "assets": [
        {"name": "ltl-5.1.0-ab12cd3.bin", "browser_download_url": "https://x/a.bin"},
        {"name": "ltl-5.1.0-ab12cd3.bin.gz.signed", "browser_download_url": "https://x/a.gz.signed"},
    ]}
    r = pick_release_assets(release)
    assert r["version"] == "5.1.0+ab12cd3"
    assert r["bin"]["url"] == "https://x/a.bin"
    assert r["ota"]["name"] == "ltl-5.1.0-ab12cd3.bin.gz.signed"
    assert r["notes"] == "- fixes"


def test_pick_release_assets_missing_ota():
    with pytest.raises(ValueError):
        pick_release_assets({"tag_name": "v5.1.0", "assets": [
            {"name": "ltl-5.1.0-ab12cd3.bin", "browser_download_url": "u"}]})
```

Create `tool/tests/test_net.py` (real HTTP server, no mocks):

```python
import sys
import threading
from functools import partial
from http.server import SimpleHTTPRequestHandler, ThreadingHTTPServer
from pathlib import Path

sys.path.insert(0, str(Path(__file__).parent.parent))
import pytest
from ltl_programmer import download_cached


@pytest.fixture
def file_server(tmp_path):
    served = tmp_path / "served"
    served.mkdir()
    httpd = ThreadingHTTPServer(("127.0.0.1", 0), partial(SimpleHTTPRequestHandler, directory=str(served)))
    threading.Thread(target=httpd.serve_forever, daemon=True).start()
    yield served, f"http://127.0.0.1:{httpd.server_port}"
    httpd.shutdown()


def test_download_cached(file_server, tmp_path):
    served, base = file_server
    (served / "ltl-5.1.0-ab12cd3.bin").write_bytes(b"\xe9" * 1000)
    asset = {"name": "ltl-5.1.0-ab12cd3.bin", "url": f"{base}/ltl-5.1.0-ab12cd3.bin"}
    cache = tmp_path / "cache"
    p = download_cached(asset, cache)
    assert p.read_bytes() == b"\xe9" * 1000
    (served / "ltl-5.1.0-ab12cd3.bin").unlink()      # second call must not hit the server
    assert download_cached(asset, cache) == p
```

- [ ] **Step 2: Run tests to verify they fail**

Run: `cd tool && pytest -v`
Expected: FAIL with `ImportError: cannot import name 'asset_version'` / `'download_cached'`

- [ ] **Step 3: Implement**

Add `import json` and `from urllib.request import Request, urlopen` at the top of `tool/ltl_programmer.py`, then:

```python
GITHUB_REPO = "ThomasStolt/LongTermEnvLogger"
CACHE_DIR = Path(__file__).parent / ".cache"


def asset_version(name: str) -> str | None:
    """'ltl-5.1.0-ab12cd3.bin' → '5.1.0+ab12cd3' (asset names use '-' for the '+' of the version)."""
    m = re.fullmatch(r"ltl-(\d+\.\d+\.\d+)-([0-9a-f]{7,12})\.bin(?:\.gz\.signed)?", name)
    return f"{m.group(1)}+{m.group(2)}" if m else None


def pick_release_assets(release: dict) -> dict:
    """Cable image (.bin) and OTA image (.bin.gz.signed) of a GitHub release."""
    out = {"tag": release.get("tag_name", ""), "notes": release.get("body") or "",
           "version": None, "bin": None, "ota": None}
    for a in release.get("assets", []):
        version = asset_version(a["name"])
        if version is None:
            continue
        key = "ota" if a["name"].endswith(".gz.signed") else "bin"
        out[key] = {"name": a["name"], "url": a["browser_download_url"]}
        out["version"] = version
    if not (out["bin"] and out["ota"]):
        raise ValueError(f"Release {out['tag']} has no ltl-*.bin and ltl-*.bin.gz.signed")
    return out


def fetch_latest_release(repo: str = GITHUB_REPO) -> dict:
    """Latest release of the public repo; no login needed."""
    req = Request(f"https://api.github.com/repos/{repo}/releases/latest",
                  headers={"Accept": "application/vnd.github+json", "User-Agent": "ltl-programmer"})
    with urlopen(req, timeout=15) as resp:
        return pick_release_assets(json.load(resp))


def download_cached(asset: dict, cache_dir: Path = CACHE_DIR) -> Path:
    """Download a release asset once; asset names contain the version, so a cached file never goes stale."""
    cache_dir.mkdir(parents=True, exist_ok=True)
    dest = cache_dir / asset["name"]
    if dest.is_file() and dest.stat().st_size > 0:
        return dest
    part = dest.with_name(dest.name + ".part")
    with urlopen(Request(asset["url"], headers={"User-Agent": "ltl-programmer"}), timeout=60) as resp, \
            open(part, "wb") as f:
        shutil.copyfileobj(resp, f)
    part.replace(dest)
    return dest
```

Append to `.gitignore`:

```
tool/.cache/
```

- [ ] **Step 4: Run tests to verify they pass**

Run: `cd tool && pytest -v`
Expected: all PASS

- [ ] **Step 5: Check against the real API**

Run: `cd tool && python3 -c "from ltl_programmer import fetch_latest_release as f; print(f())"`
Expected before the first OTA release: `ValueError: Release v1.2.0 has no ltl-*.bin …` (the existing release has no firmware assets). After Task 8 published a release: a dict with `version` and both URLs.

- [ ] **Step 6: Commit**

```bash
git add tool/ltl_programmer.py tool/tests/test_utils.py tool/tests/test_net.py .gitignore
git commit -m "feat(tool): find and cache the latest signed release from GitHub"
```

---

### Task 4: Flash the release image with esptool

**Files:**
- Modify: `tool/arduino_config.py`, `tool/requirements.txt`, `tool/ltl_programmer.py` (`_upload` → `_flash_image`, remove `substitute_template`, `_compile_sketch`, `SETUP_SKETCH_DIR`, `SENSOR_SKETCH`)
- Test: `tool/tests/test_utils.py`

**Interfaces:**
- Consumes: `CACHE_DIR` (Task 3).
- Produces: `ESPTOOL_BAUD = 460800` and `EEPROM_SECTOR = 0x3FB000` in `arduino_config.py`; `blank_sector(cache_dir: Path = CACHE_DIR) -> Path`; `esptool_args(port: str, image: Path, blank: Path, baud: int = ESPTOOL_BAUD) -> list[str]`; app method `_flash_image(self, port: str, image: Path) -> bool`.

- [ ] **Step 1: Write the failing tests**

Delete `test_substitute_room` and `test_substitute_room_number_range` and remove `substitute_template` from the imports. Add:

```python
def test_esptool_args(tmp_path):
    blank = blank_sector(tmp_path)
    assert blank.read_bytes() == b"\xff" * 4096
    args = esptool_args("/dev/cu.usbserial-1", tmp_path / "ltl.bin", blank)
    assert args[1:3] == ["-m", "esptool"]
    assert args[args.index("--chip") + 1] == "esp8266"
    assert args[args.index("--after") + 1] == "no-reset"
    i = args.index("write-flash")
    assert args[i + 1:] == ["--flash-size", "4MB", "0x0", str(tmp_path / "ltl.bin"), "0x3fb000", str(blank)]
```

Add `esptool_args`, `blank_sector` to the imports.

- [ ] **Step 2: Run tests to verify they fail**

Run: `cd tool && pytest tests/test_utils.py -v -k esptool`
Expected: FAIL with `ImportError: cannot import name 'esptool_args'`

- [ ] **Step 3: Implement**

`tool/arduino_config.py` — replace the file with:

```python
# arduino_config.py — flashing configuration for ltl_programmer.py
BAUD_RATE = 115200        # serial monitor of the setup mode
ESPTOOL_BAUD = 460800     # upload speed; lower it to 115200 if a USB adapter fails
SERIAL_TIMEOUT_S = 30     # seconds to wait for WAITING_FOR_CONFIG / SETUP_DONE
BOOT_DELAY_S = 2
# EEPROM sector of the 4 MB release layout (esp8266:esp8266:generic:eesz=4M): config record + learned AP.
# Every cable flash writes it erased, so the sensor starts in setup mode. ltl_release.py checks this address.
EEPROM_SECTOR = 0x3FB000
```

`tool/requirements.txt` — add a line `esptool>=5.0`.

In `tool/ltl_programmer.py`, change the import to `from arduino_config import BAUD_RATE, BOOT_DELAY_S, EEPROM_SECTOR, ESPTOOL_BAUD, SERIAL_TIMEOUT_S`. Delete `SETUP_SKETCH_DIR`, `SENSOR_SKETCH`, `substitute_template`, `_compile_sketch`. Add:

```python
def blank_sector(cache_dir: Path = CACHE_DIR) -> Path:
    """4 KB of 0xFF: written over the EEPROM sector, it erases config + learned AP."""
    cache_dir.mkdir(parents=True, exist_ok=True)
    p = cache_dir / "blank-4k.bin"
    if not p.is_file() or p.stat().st_size != 4096:
        p.write_bytes(b"\xff" * 4096)
    return p


def esptool_args(port: str, image: Path, blank: Path, baud: int = ESPTOOL_BAUD) -> list[str]:
    """One esptool session: release image at 0x0, erased EEPROM sector. The user taps RESET afterwards."""
    return [sys.executable, "-m", "esptool", "--chip", "esp8266", "--port", port, "--baud", str(baud),
            "--after", "no-reset",
            "write-flash", "--flash-size", "4MB", "0x0", str(image), hex(EEPROM_SECTOR), str(blank)]
```

Replace the method `_upload` with:

```python
    def _flash_image(self, port: str, image: Path) -> bool:
        """Write the release image and an erased EEPROM sector. Success needs esptool's verified hash for
        both regions: an aborted upload must never look like success (seen on board V5 with arduino-cli)."""
        label = f"Writing {image.name}…"
        self._start_flash_progress(label)
        verified = 0
        proc = subprocess.Popen(esptool_args(port, image, blank_sector()),
                                stdout=subprocess.PIPE, stderr=subprocess.STDOUT, text=True)
        for line in proc.stdout:
            self._debug_line(line.rstrip())
            m = re.search(r"(\d+)(?:\.\d+)?\s*%", line)
            if m:
                self._show_progress(min(int(m.group(1)), 100), label)
            elif "Connecting" in line:
                self._show_progress(0, "Connecting to ESP…")
            elif "Hash of data verified" in line:
                verified += 1
        proc.wait()
        self._hide_progress()
        return proc.returncode == 0 and verified == 2
```

(`_run_workflow` still calls the deleted names; Task 5 rewrites it. Until then the app is not runnable, the tests are.)

- [ ] **Step 4: Run tests to verify they pass**

Run: `cd tool && pip install -r requirements.txt && pytest -v`
Expected: all PASS

- [ ] **Step 5: Confirm the esptool CLI on this machine**

Run: `python3 -m esptool version && python3 -m esptool write-flash --help | grep -E "flash-size|no-reset" ; python3 -m esptool --help | grep -A2 -- "--after"`
Expected: version ≥ 5.0, `--flash-size` listed under `write-flash`, `no-reset` listed as a choice of `--after`.

- [ ] **Step 6: Commit**

```bash
git add tool/arduino_config.py tool/requirements.txt tool/ltl_programmer.py tool/tests/test_utils.py
git commit -m "feat(tool): flash the release image with esptool, erase the config sector in the same session"
```

---

### Task 5: One-pass flash workflow (flash, self-test, send config)

**Files:**
- Modify: `tool/ltl_programmer.py` (`CSV_FIELDNAMES`, instruction strings `:376-403`, `RoomInputModal`, `RegistryEntryModal` room range, `LTLProgrammerApp.SUB_TITLE`, `on_mount` registry columns, `_refresh_registry`, `action_flash`, `_flash_worker`, `_run_workflow`, `_STEP_LABELS`)
- Modify: `README.md` (*Programmer Tool* sections), `CHANGELOG.md`
- Test: `tool/tests/test_utils.py`

**Interfaces:**
- Consumes: `read_network_from_credentials`, `read_ssid_from_credentials`, `read_password_from_credentials`, `upgrade_credentials_text` (Task 1); `parse_serial_output`, `sensor_ip`, `build_config_lines`, `MAX_ROOM` (Task 2); `fetch_latest_release`, `download_cached` (Task 3); `_flash_image` (Task 4).
- Produces: `CSV_FIELDNAMES` ends with `"firmware"`; `RoomInputModal(existing_rooms: set, default_room: int = 101, net_prefix: str | None = None)` dismisses with `(room, ip_text)` when `net_prefix` is given, else with `room`; `last_flashed_room(rows: list[dict]) -> int | None`.

- [ ] **Step 1: Write the failing tests**

```python
def test_last_flashed_room():
    rows = [{"room_number": "101", "timestamp": "2026-12-01T10:00:00"},
            {"room_number": "253", "timestamp": "2026-12-16T09:00:00"},
            {"room_number": "117", "timestamp": "2026-12-10T08:00:00"}]
    assert last_flashed_room(rows) == 253
    assert last_flashed_room([]) is None


def test_csv_has_firmware_column(tmp_path):
    p = tmp_path / "s.csv"
    upsert_csv_row(p, {"timestamp": "t", "room_number": "253", "mac_address": "m",
                       "sensor_serial": "s", "location": "school", "ssid": "x", "firmware": "5.1.0+ab12cd3"})
    assert read_csv_rows(p)[0]["firmware"] == "5.1.0+ab12cd3"
```

Add `last_flashed_room` to the imports.

- [ ] **Step 2: Run tests to verify they fail**

Run: `cd tool && pytest tests/test_utils.py -v -k "last_flashed or firmware_column"`
Expected: FAIL (`ImportError` / `ValueError: dict contains fields not in fieldnames: 'firmware'`)

- [ ] **Step 3: Implement the helpers**

```python
CSV_FIELDNAMES = [
    "timestamp", "room_number", "mac_address", "sensor_serial",
    "location", "ssid", "firmware",
]


def last_flashed_room(rows: list) -> int | None:
    """Room of the newest registry row (default canary for 'Update sensors')."""
    dated = [(r.get("timestamp", ""), _room_int(r.get("room_number", ""))) for r in rows]
    dated = [d for d in dated if d[1] is not None]
    return max(dated)[1] if dated else None
```

- [ ] **Step 4: Rework `RoomInputModal`**

Replace `__init__`, `compose` and `_try_submit`; keep the CSS and the other methods, but `on_button_pressed`/`on_input_submitted` dismiss `self._pending_result` instead of `self._pending_room`:

```python
    def __init__(self, existing_rooms: set, default_room: int = 101, net_prefix: str | None = None):
        """net_prefix given → also asks for the sensor IP and dismisses with (room, ip_text)."""
        super().__init__()
        self._existing_rooms = set(existing_rooms)
        self._default_room = default_room
        self._net_prefix = net_prefix
        self._pending_room: int | None = None
        self._pending_result = None

    def compose(self) -> ComposeResult:
        with Vertical(id="room-box"):
            yield Label(f"Enter Room Number (1–{MAX_ROOM})", id="room-title")
            yield Input(value=str(self._default_room), id="room-input", type="integer")
            if self._net_prefix is not None:
                yield Label(f"Sensor IP  (empty = {self._net_prefix}.<room>, or dhcp)")
                yield Input(id="room-ip", placeholder=f"{self._net_prefix}.<room>")
            yield Label("", id="room-error")
            yield Static("", id="room-warning")
            with Horizontal(id="room-confirm-buttons"):
                yield Button("Overwrite", variant="error", id="room-overwrite")
                yield Button("Cancel", id="room-cancel")
            yield Button("OK", variant="primary", id="room-ok")

    def _try_submit(self) -> None:
        error = self.query_one("#room-error", Label)
        try:
            room = int(self.query_one("#room-input", Input).value)
        except ValueError:
            error.update("Enter a valid number.")
            return
        if not (1 <= room <= MAX_ROOM):
            error.update(f"Must be between 1 and {MAX_ROOM}.")
            return
        result = room
        if self._net_prefix is not None:
            ip_text = self.query_one("#room-ip", Input).value
            try:
                sensor_ip({"net_prefix": self._net_prefix}, room, ip_text)
            except ValueError as exc:
                error.update(str(exc))
                return
            result = (room, ip_text)
        if room in self._existing_rooms:
            self._pending_room, self._pending_result = room, result
            self.query_one("#room-warning", Static).update(
                f"⚠  Room {room} already exists in the registry.\nOverwrite the existing entry?")
            self.query_one("#room-warning").display = True
            self.query_one("#room-confirm-buttons").display = True
            self.query_one("#room-ok").display = False
            return
        self.dismiss(result)
```

In `RegistryEntryModal`, replace `"Room number (1–254)"` with `f"Room number (1–{MAX_ROOM})"` and the check `1 <= room_num <= 254` with `1 <= room_num <= MAX_ROOM` (message accordingly).

- [ ] **Step 5: Replace the instruction texts and the workflow**

Replace `_FLASH_AND_RUN_INSTRUCTIONS`, `_RUN_AFTER_PRODUCTION` and `_STEP_LABELS` with:

```python
_START_SETUP = (
    "Tap  [bold]RESET[/bold]  now.\n\n"
    "The sensor starts in setup mode, tests SHT40 and WiFi\n"
    "and receives its room and network settings.\n\n"
    "[dim]Data is read and sent automatically.[/dim]"
)
_RUN_AFTER_SETUP = (
    "1.  Disconnect the  [bold]USB-serial adapter[/bold]\n\n"
    "The sensor has already sent its first measurement and switched itself off.\n"
    "From now on the timer wakes it every 5 minutes;\n"
    "tap  [bold]WAKE[/bold]  for an immediate measurement.\n\n"
    "The sensor is now ready to deploy."
)
_STEP_LABEL = "[#a6e3a1]◉ Flash release[/#a6e3a1]   [#a6e3a1]◉ Setup mode[/#a6e3a1]"
```

Set `SUB_TITLE = f"ESP8266 flash tool  v{__version__}"`. In `on_mount`, use `reg.add_columns("Room", "Location", "MAC", "SHT40", "FW", "Flashed at")` and add `row.get("firmware", ""),` before `ts_display` in `_refresh_registry`.

`action_flash`: drop `fqbn`; call `self._flash_worker(port_info["port"], location, cred_path, baud)`. `_flash_worker(self, port, location, cred_path, baud)` calls `self._run_workflow(port, location, cred_path, baud)`.

Add two helpers to the app (worker thread side) and replace `_run_workflow` completely:

```python
    def _show_notice(self, title: str, text: str) -> None:
        """Instructions without waiting for Continue (the worker keeps reading serial meanwhile)."""
        self.call_from_thread(self.query_one("#flash-overlay", FlashOverlay).show_instructions,
                              title, _STEP_LABEL, text, threading.Event(), "…", True)

    def _read_until(self, ser, lines: list, done, timeout_s: float) -> dict | None:
        """Read lines into `lines` until done(parsed) or timeout; returns the parsed dict or None."""
        deadline = time.time() + timeout_s
        while time.time() < deadline and not self._quit_event.is_set():
            raw = ser.readline().decode("utf-8", errors="replace").strip()
            if raw:
                lines.append(raw)
                self._debug_line(raw)
                parsed = parse_serial_output(lines)
                if done(parsed):
                    return parsed
        return None

    def _run_workflow(self, port: str, location: str, cred_path: Path, baud: int) -> None:
        self._log("[bold cyan]━━ Flash workflow started ━━[/bold cyan]")
        self._log(f"Port: [cyan]{port}[/cyan]   Location: [cyan]{location}[/cyan]")
        cred_path.write_text(upgrade_credentials_text(cred_path.read_text()))
        net = read_network_from_credentials(cred_path)
        ssid = read_ssid_from_credentials(cred_path)
        password = read_password_from_credentials(cred_path)
        if net is None or ssid is None or password is None:
            self._log(f"[red]✗ credentials_{location}.h is incomplete (SSID, password, network, bridge)[/red]")
            return

        # Room first: setup mode waits only 60 s for its config (spec 2b)
        answer = self._wait_modal(RoomInputModal(load_csv_rooms(self._csv_path), net_prefix=net["net_prefix"]))
        if answer is None:
            self._log("[red]Flash cancelled[/red]")
            return
        room, ip_text = answer
        try:
            cfg_lines = build_config_lines(net, ssid, password, room, sensor_ip(net, room, ip_text))
        except ValueError as exc:
            self._log(f"[red]✗ {exc}[/red]")
            return
        self._log(f"[green]✓ Room {room}, IP {cfg_lines[0][7:]}[/green]")

        try:
            release = fetch_latest_release()
            image = download_cached(release["bin"])
        except Exception as exc:  # network down, no release yet, GitHub rate limit
            self._log(f"[red]✗ Could not get the firmware release: {exc}[/red]")
            return
        self._log(f"[green]✓ Firmware {release['version']}  ({image.name})[/green]")

        self._show_flash_instructions("⚡  Enter Flash Mode", _STEP_LABEL, _FLASH_INSTRUCTIONS)
        if not self._flash_image(port, image):
            self._log("[red]✗ Upload failed — repeat: hold FLASH, tap WAKE, tap RESET, release FLASH[/red]")
            return
        self._log("[green]✓ Firmware written and verified[/green]")

        lines: list = []
        try:
            with serial.Serial(port, baud, timeout=1) as ser:
                self._show_notice("▶  Start Setup Mode", _START_SETUP)
                test = self._read_until(ser, lines, lambda p: p["waiting_config"], SERIAL_TIMEOUT_S)
                if test is None:
                    self._clear_step()
                    self._log(f"[red]✗ No WAITING_FOR_CONFIG within {SERIAL_TIMEOUT_S}s — tap WAKE, then "
                              f"RESET, and flash again (try 74880 baud if the output is garbled)[/red]")
                    return
                self._log(f"[green]✓ MAC: {test['mac']}   FW: {test['fw']}[/green]")
                if test["sht40_error"] or not test["sht40"]:
                    self._clear_step()
                    self._log("[red]✗ SHT40 not found — check the sensor island (U6, SDA GPIO12, SCL GPIO14)[/red]")
                    return
                reading = test["sht40_reading"]
                self._log(f"[green]✓ SHT40 #{test['sht40']}"
                          + (f": {reading[0]} °C, {reading[1]} %RH" if reading else "") + "[/green]")
                self._log(f"[green]✓ WiFi networks: {len(test['wifi_networks'])}[/green]")
                for line in cfg_lines:
                    ser.write((line + "\n").encode())
                    self._debug_line(f"→ {line[:9]}…" if line.startswith("CFG_PASS:") else f"→ {line}")
                    time.sleep(0.05)
                result = self._read_until(ser, lines, lambda p: p["done"], SERIAL_TIMEOUT_S)
        except serial.SerialException as exc:
            self._clear_step()
            self._log(f"[red]Serial error: {exc}[/red]")
            return
        if result is None or not result["config_saved"]:
            self._clear_step()
            self._log("[red]✗ The sensor did not confirm CONFIG_SAVED / SETUP_DONE — flash again[/red]")
            return
        self._log("[green]✓ Config saved on the sensor[/green]")
        if result["wifi_fail"]:
            self._log("[yellow]⚠ WiFi test failed here — fine if this sensor goes to another site, "
                      "otherwise check SSID and password[/yellow]")
        elif result["wifi_ok"]:
            self._log("[green]✓ WiFi connection OK[/green]")

        self._show_flash_instructions("✓  Done", _STEP_LABEL, _RUN_AFTER_SETUP, button_label="Finish →")
        upsert_csv_row(self._csv_path, {
            "timestamp": datetime.now().isoformat(timespec="seconds"),
            "room_number": f"{room:03d}",
            "mac_address": test["mac"] or "",
            "sensor_serial": test["sht40"] or "",
            "location": location,
            "ssid": ssid,
            "firmware": test["fw"] or release["version"],
        })
        self._clear_step()
        self._log(f"[bold green]━━ Sensor {room} programmed successfully! ━━[/bold green]")
        self.call_from_thread(self._refresh_registry)
        self.call_from_thread(self.notify, f"Room {room} ready to deploy!", severity="information")
```

Remove now unused imports (`tempfile`) and the `ready_event` compile-wait code path if nothing else uses it (`grep -n ready_event tool/ltl_programmer.py`; keep it if `_show_flash_instructions` callers still pass it).

- [ ] **Step 6: Run tests and a static check**

Run: `cd tool && pytest -v && python3 -m py_compile ltl_programmer.py && grep -nE "substitute_template|SETUP_SKETCH_DIR|_compile_sketch|arduino-cli upload|mqtt" ltl_programmer.py`
Expected: tests PASS, compile OK, grep prints only the `detect_ports` line with `arduino-cli board list` (optional FQBN column).

- [ ] **Step 7: Hardware test (needs firmware from plan 2 and a release from Task 8, or a locally built `dist/ltl-*.bin` copied into `tool/.cache/`)**

1. `cd tool && python3 ltl_programmer.py`, select port and location, press `F`.
2. Room `253`, IP empty → log `✓ Room 253, IP 192.168.120.253/24`.
3. FLASH + WAKE + RESET, Continue → log `✓ Firmware written and verified`.
4. Tap RESET → Serial Debug shows `MAC:`, `SHT40:`, `WIFI:`, `FW:`, `WAITING_FOR_CONFIG`, the `→ CFG_*` lines (password shortened), `CONFIG_SAVED`, `WIFI_OK`, `SETUP_DONE`.
5. Registry shows room 253 with the FW column filled.
6. Within 30 s the bridge log shows a datagram from room 253 ending in the same `fw`.

- [ ] **Step 8: Docs**

In `README.md`, replace the *Prerequisites*, *Board Configuration* and *Running the Tool* steps that mention `arduino-cli`, the setup sketch and two uploads with: Python 3.10+, `pip install -r tool/requirements.txt` (includes esptool), no Arduino tooling needed for flashing; one pass = room + IP, FLASH/WAKE/RESET, RESET for setup mode, done. Keep *Flash Mode (board V5)*. In *Credentials Setup*, describe `bridge_server` and `bridge_token`. Add to `CHANGELOG.md` under `[Unreleased]` → `### Changed`: "**`tool/ltl_programmer.py`** — flashes the signed release image with esptool and configures the sensor over serial in one pass; no compiler, no setup sketch."

- [ ] **Step 9: Commit**

```bash
git add tool/ltl_programmer.py tool/tests/test_utils.py README.md CHANGELOG.md
git commit -m "feat(tool): one-pass flash: release image, self-test and config over serial"
```

---

### Task 6: "Update sensors" and "Roll out to all"

**Files:**
- Modify: `tool/ltl_programmer.py` (bridge client helpers, `ConfirmModal`, `BINDINGS`, two actions + worker)
- Test: `tool/tests/test_net.py`

**Interfaces:**
- Consumes: `read_network_from_credentials` (`bridge_server`, `bridge_token`), `fetch_latest_release`, `download_cached`, `last_flashed_room`, `read_csv_rows`, `RoomInputModal`.
- Produces: `BRIDGE_HTTP_PORT = 8266`; `bridge_request(server: str, token: str, method: str, path: str, body: bytes, content_type: str, port: int = BRIDGE_HTTP_PORT, timeout: float = 30) -> tuple[int, str]` (status 0 = not reachable); `upload_release(server, token, version: str, image: Path, port=BRIDGE_HTTP_PORT) -> tuple[int, str]`; `set_rollout(server, token, rooms: list[int] | str, port=BRIDGE_HTTP_PORT) -> tuple[int, str]`; `ConfirmModal(message: str, yes_label: str = "Yes, delete")`.

- [ ] **Step 1: Write the failing tests**

Append to `tool/tests/test_net.py`:

```python
import json
from http.server import BaseHTTPRequestHandler
from ltl_programmer import upload_release, set_rollout


@pytest.fixture
def fake_bridge():
    seen = []

    class Handler(BaseHTTPRequestHandler):
        def do_PUT(self):
            body = self.rfile.read(int(self.headers["Content-Length"]))
            seen.append({"path": self.path, "auth": self.headers["Authorization"],
                         "type": self.headers["Content-Type"], "body": body})
            ok = self.headers["Authorization"] == "Bearer tok" and body != b"unsigned"
            self.send_response(200 if ok else 400)
            self.end_headers()
            self.wfile.write(b"ok" if ok else b"image is not signed with the project key")

        def log_message(self, *args):
            pass

    httpd = ThreadingHTTPServer(("127.0.0.1", 0), Handler)
    threading.Thread(target=httpd.serve_forever, daemon=True).start()
    yield seen, httpd.server_port
    httpd.shutdown()


def test_upload_release(fake_bridge, tmp_path):
    seen, port = fake_bridge
    img = tmp_path / "ltl-5.2.0-cd34ef5.bin.gz.signed"
    img.write_bytes(b"\x1f\x8bsigned")
    assert upload_release("127.0.0.1", "tok", "5.2.0+cd34ef5", img, port=port) == (200, "ok")
    assert seen[0]["path"] == "/admin/release?version=5.2.0%2Bcd34ef5"
    assert seen[0]["type"] == "application/octet-stream"
    assert seen[0]["body"] == b"\x1f\x8bsigned"


def test_upload_release_rejected(fake_bridge, tmp_path):
    _, port = fake_bridge
    img = tmp_path / "x"
    img.write_bytes(b"unsigned")
    assert upload_release("127.0.0.1", "tok", "5.2.0+cd34ef5", img, port=port) == (
        400, "image is not signed with the project key")


def test_set_rollout(fake_bridge):
    seen, port = fake_bridge
    assert set_rollout("127.0.0.1", "tok", [253], port=port)[0] == 200
    assert set_rollout("127.0.0.1", "tok", "all", port=port)[0] == 200
    assert [json.loads(s["body"]) for s in seen] == [{"rooms": [253]}, {"rooms": "all"}]
    assert seen[0]["type"] == "application/json"


def test_bridge_unreachable():
    assert set_rollout("127.0.0.1", "tok", "all", port=9)[0] == 0
```

- [ ] **Step 2: Run tests to verify they fail**

Run: `cd tool && pytest tests/test_net.py -v`
Expected: FAIL with `ImportError: cannot import name 'upload_release'`

- [ ] **Step 3: Implement the client**

Add `from urllib.error import HTTPError, URLError` and `from urllib.parse import quote` to the imports, then:

```python
BRIDGE_HTTP_PORT = 8266


def bridge_request(server: str, token: str, method: str, path: str, body: bytes, content_type: str,
                   port: int = BRIDGE_HTTP_PORT, timeout: float = 30) -> tuple[int, str]:
    """Admin call to the bridge. Returns (HTTP status, text); status 0 = bridge not reachable."""
    req = Request(f"http://{server}:{port}{path}", data=body, method=method,
                  headers={"Authorization": f"Bearer {token}", "Content-Type": content_type})
    try:
        with urlopen(req, timeout=timeout) as resp:
            return resp.status, resp.read().decode("utf-8", errors="replace")
    except HTTPError as exc:
        return exc.code, exc.read().decode("utf-8", errors="replace")
    except (URLError, OSError) as exc:
        return 0, str(getattr(exc, "reason", exc))


def upload_release(server: str, token: str, version: str, image: Path,
                   port: int = BRIDGE_HTTP_PORT) -> tuple[int, str]:
    """PUT /admin/release; the bridge verifies the signature and refuses foreign images."""
    return bridge_request(server, token, "PUT", f"/admin/release?version={quote(version, safe='')}",
                          image.read_bytes(), "application/octet-stream", port)


def set_rollout(server: str, token: str, rooms, port: int = BRIDGE_HTTP_PORT) -> tuple[int, str]:
    """PUT /admin/rollout with a canary list or "all"; also resumes a halted rollout."""
    return bridge_request(server, token, "PUT", "/admin/rollout",
                          json.dumps({"rooms": rooms}).encode(), "application/json", port)
```

- [ ] **Step 4: Run tests to verify they pass**

Run: `cd tool && pytest -v`
Expected: all PASS

- [ ] **Step 5: Add the two actions to the TUI**

`ConfirmModal`: add `yes_label: str = "Yes, delete"` to `__init__`, store it, and use `Button(self._yes_label, id="confirm-yes")` in `compose`.

Add to `BINDINGS` (before `q`):

```python
        Binding("u", "update_sensors", "U Update sensors"),
        Binding("a", "rollout_all", "A Roll out to all"),
```

Add to the app:

```python
    def _bridge_for_location(self) -> dict | None:
        """bridge_server/bridge_token of the selected credentials file, or None with a notification."""
        if not self._credentials:
            self.notify("No credentials file selected.", severity="error")
            return None
        location = self._credentials[self.query_one("#creds-list", CredsList).index or 0]
        cred_path = PROJECT_ROOT / f"credentials_{location}.h"
        cred_path.write_text(upgrade_credentials_text(cred_path.read_text()))
        net = read_network_from_credentials(cred_path)
        if net is None or not net["bridge_token"]:
            self.notify(f"credentials_{location}.h needs bridge_server and bridge_token (E to edit).",
                        severity="error")
            return None
        return net

    def action_update_sensors(self) -> None:
        net = self._bridge_for_location()
        if net and not self._flashing:
            self._flashing = True
            self._update_worker(net)

    @work(thread=True, exclusive=True)
    def _update_worker(self, net: dict) -> None:
        try:
            try:
                release = fetch_latest_release()
                image = download_cached(release["ota"])
            except Exception as exc:
                self._log(f"[red]✗ Could not get the firmware release: {exc}[/red]")
                return
            notes = release["notes"].strip()[:600] or "(no release notes)"
            if not self._wait_modal(ConfirmModal(
                    f"Firmware {release['version']}\n\n{notes}\n\nUpload to the bridge?", "Upload")):
                return
            status, text = upload_release(net["bridge_server"], net["bridge_token"], release["version"], image)
            if status != 200:
                self._log(f"[red]✗ Bridge refused the release ({status or 'not reachable'}): {text}[/red]")
                return
            self._log(f"[green]✓ Bridge has firmware {release['version']}[/green]")
            canary = self._wait_modal(RoomInputModal(
                set(), default_room=last_flashed_room(read_csv_rows(self._csv_path)) or 101))
            if canary is None:
                self._log("[yellow]Release uploaded, no rollout started[/yellow]")
                return
            status, text = set_rollout(net["bridge_server"], net["bridge_token"], [canary])
            if status != 200:
                self._log(f"[red]✗ Rollout not started ({status or 'not reachable'}): {text}[/red]")
                return
            self._log(f"[bold green]━━ Canary room {canary} gets {release['version']} on its next wake "
                      f"(within 5 min). Check Grafana, then press A. ━━[/bold green]")
        finally:
            self._flashing = False

    def action_rollout_all(self) -> None:
        net = self._bridge_for_location()
        if not net:
            return

        def _go(confirmed: bool) -> None:
            if not confirmed:
                return
            status, text = set_rollout(net["bridge_server"], net["bridge_token"], "all")
            if status == 200:
                self.query_one("#log", RichLog).write(
                    "[bold green]━━ Rollout to all sensors started (or resumed) ━━[/bold green]")
            else:
                self.query_one("#log", RichLog).write(
                    f"[red]✗ Rollout refused ({status or 'bridge not reachable'}): {text}[/red]")

        self.push_screen(ConfirmModal(
            "Roll out the current release to all sensors?\n\n"
            "This also resumes a halted rollout.", "Roll out"), _go)
```

(`set_rollout` blocks the UI for at most its 30 s timeout on an unreachable bridge; acceptable for a single confirmed action.)

- [ ] **Step 6: Run tests and a static check**

Run: `cd tool && pytest -v && python3 -m py_compile ltl_programmer.py`
Expected: PASS, no output from py_compile.

- [ ] **Step 7: Manual check against the Go bridge (plan 1) on raspi-053**

1. Put the bridge's admin token into `bridge_token` of `credentials_home.h` (via `E`).
2. Press `U` → release notes dialog → Upload → `✓ Bridge has firmware …` → canary room `253`.
3. `curl -s http://192.168.2.53:8266/fw/ltl.bin | head -c 2 | xxd` → `1f8b` (gzip).
4. Within 5 min Grafana shows `offered`/`started`/`succeeded` for room 253 (Task 7), and room 253 reports the new `fw`.
5. Press `A` → Roll out → log `Rollout to all sensors started`.
6. With a wrong token: `U` → log `✗ Bridge refused the release (401…)`.

- [ ] **Step 8: Commit**

```bash
git add tool/ltl_programmer.py tool/tests/test_net.py
git commit -m "feat(tool): 'Update sensors' and 'Roll out to all' via the bridge admin API"
```

---

### Task 7: Grafana dashboard "LTL Firmware" and alerts

**Files:**
- Create: `tool/ltl_grafana.py`, `tool/tests/test_grafana.py`
- Modify: `README.md` (new section *Firmware Monitoring*), `CHANGELOG.md`

**Interfaces:**
- Consumes: InfluxDB data written by the Go bridge (plan 1): `ltl` with text field `fw`, numeric `volt`, `rssi`, tag `room` zero-padded `%03d` (`007`, `253`, `1253`); `ltl_ota` with tag `room` (absent on site-wide events), fields `event`, `version`, `attempt`.
- Produces: `queries(bucket: str) -> dict[str, str]` (keys `target`, `versions`, `rooms`, `timeline`, `silent`, `attempts`, `halted`); `build_dashboard(bucket: str, ds_uid: str) -> dict`; `build_rule_group(bucket: str, ds_uid: str, folder_uid: str) -> dict`; CLI `python3 tool/ltl_grafana.py --host URL --token-file PATH --datasource-uid UID --bucket NAME [--check-only]`.

- [ ] **Step 1: Write the failing tests**

`tool/tests/test_grafana.py`:

```python
import sys
from pathlib import Path
sys.path.insert(0, str(Path(__file__).parent.parent))
from ltl_grafana import queries, build_dashboard, build_rule_group


def test_queries_use_bucket_and_measurements():
    q = queries("ltl")
    assert set(q) == {"target", "versions", "rooms", "timeline", "silent", "attempts", "halted"}
    for flux in q.values():
        assert 'from(bucket: "ltl")' in flux
    assert 'r._measurement == "ltl_ota"' in q["halted"]
    assert '"halted"' in q["halted"] and "not exists r.room" in q["halted"]
    assert '"0"' not in q["attempts"] and "exists r.room" in q["attempts"]
    assert "int(v: r.room)" in q["rooms"]   # room tags are zero-padded (%03d): sort numerically


def test_dashboard_panels():
    d = build_dashboard("iobroker/autogen", "fg6cjergxq8sgc")
    assert d["uid"] == "ltl-firmware" and d["title"] == "LTL Firmware"
    assert [p["type"] for p in d["panels"]] == ["stat", "barchart", "table", "state-timeline"]
    for p in d["panels"]:
        assert p["datasource"]["uid"] == "fg6cjergxq8sgc"
        assert 'from(bucket: "iobroker/autogen")' in p["targets"][0]["query"]


def test_rule_group():
    g = build_rule_group("ltl", "ds1", "ltl")
    assert g["title"] == "ltl-firmware" and g["folderUid"] == "ltl"
    assert [r["uid"] for r in g["rules"]] == ["ltl-silent-after-upd", "ltl-attempts-used", "ltl-rollout-halted"]
    for r in g["rules"]:
        assert r["condition"] == "C"
        assert [d["refId"] for d in r["data"]] == ["A", "B", "C"]
        assert r["data"][0]["datasourceUid"] == "ds1"
        assert r["data"][2]["model"]["conditions"][0]["evaluator"] == {"type": "gt", "params": [0]}
```

- [ ] **Step 2: Run tests to verify they fail**

Run: `cd tool && pytest tests/test_grafana.py -v`
Expected: FAIL with `ModuleNotFoundError: No module named 'ltl_grafana'`

- [ ] **Step 3: Implement `tool/ltl_grafana.py`**

```python
#!/usr/bin/env python3
"""Publish the 'LTL Firmware' Grafana dashboard and three alert rules (spec section 6), then run every query once.

python3 tool/ltl_grafana.py --host http://192.168.2.53:3000 --token-file ~/.config/raspi-053/grafana-token \
    --datasource-uid fg6cjergxq8sgc --bucket iobroker/autogen
Site values are arguments, so nothing site-specific is committed.
"""
import argparse
import json
from pathlib import Path
from urllib.error import HTTPError
from urllib.request import Request, urlopen

FOLDER_UID, GROUP = "ltl", "ltl-firmware"


def queries(bucket: str) -> dict:
    src = f'from(bucket: "{bucket}")'
    last_fw = (f'{src}\n  |> range(start: -1d)\n'
               '  |> filter(fn: (r) => r._measurement == "ltl" and r._field == "fw")\n'
               '  |> group(columns: ["room"])\n  |> last()')
    return {
        # newest ltl_ota version = target; stat "X / N on target version"
        "target": f'''target = {src}
  |> range(start: -30d)
  |> filter(fn: (r) => r._measurement == "ltl_ota" and r._field == "version")
  |> group()
  |> last()
  |> findColumn(fn: (key) => true, column: "_value")
t = if length(arr: target) > 0 then target[0] else ""
{last_fw}
  |> group()
  |> reduce(identity: {{on: 0, total: 0}},
            fn: (r, accumulator) => ({{on: accumulator.on + (if r._value == t then 1 else 0), total: accumulator.total + 1}}))
  |> map(fn: (r) => ({{_value: if t == "" then "no rollout" else string(v: r.on) + " / " + string(v: r.total) + " on " + t}}))''',
        "versions": f'''{last_fw}
  |> group(columns: ["_value"])
  |> count(column: "room")
  |> group()
  |> map(fn: (r) => ({{version: r._value, sensors: r.room}}))''',
        "rooms": f'''base = {src}
  |> range(start: -1d)
  |> filter(fn: (r) => r._measurement == "ltl" and (r._field == "fw" or r._field == "volt" or r._field == "rssi"))
  |> group(columns: ["room", "_field"])
  |> last()
seen = base
  |> filter(fn: (r) => r._field == "fw")
  |> map(fn: (r) => ({{r with _field: "last seen", _value: string(v: r._time)}}))
attempts = {src}
  |> range(start: -30d)
  |> filter(fn: (r) => r._measurement == "ltl_ota" and r._field == "attempt" and exists r.room)
  |> group(columns: ["room"])
  |> max()
  |> map(fn: (r) => ({{r with _field: "attempts", _value: string(v: r._value)}}))
union(tables: [base |> map(fn: (r) => ({{r with _value: string(v: r._value)}})), seen, attempts])
  |> keep(columns: ["room", "_field", "_value"])
  |> group()
  |> pivot(rowKey: ["room"], columnKey: ["_field"], valueColumn: "_value")
  |> map(fn: (r) => ({{r with room_n: int(v: r.room)}}))
  |> sort(columns: ["room_n"])
  |> drop(columns: ["room_n"])
  |> rename(columns: {{fw: "version", volt: "battery (ADC)"}})''',
        "timeline": f'''{src}
  |> range(start: v.timeRangeStart, stop: v.timeRangeStop)
  |> filter(fn: (r) => r._measurement == "ltl" and r._field == "fw")
  |> aggregateWindow(every: 1h, fn: last, createEmpty: false)
  |> keep(columns: ["_time", "_value", "room"])''',
        # alert: UPD (event "offered") older than 15 min and no datagram since
        "silent": f'''import "join"
offered = {src}
  |> range(start: -2h)
  |> filter(fn: (r) => r._measurement == "ltl_ota" and r._field == "event" and r._value == "offered")
  |> group(columns: ["room"])
  |> last()
  |> map(fn: (r) => ({{room: r.room, offered: r._time}}))
seen = {src}
  |> range(start: -2h)
  |> filter(fn: (r) => r._measurement == "ltl" and r._field == "fw")
  |> group(columns: ["room"])
  |> last()
  |> map(fn: (r) => ({{room: r.room, seen: r._time}}))
join.left(left: offered, right: seen, on: (l, r) => l.room == r.room,
  as: (l, r) => ({{room: l.room,
    _value: if exists r.seen and r.seen > l.offered then 0
            else if uint(v: now()) - uint(v: l.offered) > uint(v: 15m) then 1 else 0}}))''',
        # alert: newest record of a room is "failed" with attempt 3
        "attempts": f'''{src}
  |> range(start: -1d)
  |> filter(fn: (r) => r._measurement == "ltl_ota" and exists r.room and (r._field == "event" or r._field == "attempt"))
  |> pivot(rowKey: ["_time"], columnKey: ["_field"], valueColumn: "_value")
  |> group(columns: ["room"])
  |> sort(columns: ["_time"])
  |> last(column: "_time")
  |> map(fn: (r) => ({{room: r.room, _value: if r.event == "failed" and r.attempt >= 3 then 1 else 0}}))''',
        # alert: newest site-wide event is "halted"
        "halted": f'''{src}
  |> range(start: -1d)
  |> filter(fn: (r) => r._measurement == "ltl_ota" and not exists r.room and r._field == "event")
  |> group()
  |> last()
  |> map(fn: (r) => ({{_value: if r._value == "halted" then 1 else 0}}))''',
    }


def _panel(pid: int, kind: str, title: str, flux: str, ds: dict, grid: dict, **extra) -> dict:
    return {"id": pid, "type": kind, "title": title, "datasource": ds, "gridPos": grid,
            "targets": [{"refId": "A", "datasource": ds, "query": flux}], **extra}


def build_dashboard(bucket: str, ds_uid: str) -> dict:
    ds = {"type": "influxdb", "uid": ds_uid}
    q = queries(bucket)
    return {
        "uid": "ltl-firmware", "title": "LTL Firmware", "tags": ["ltl", "ota"], "schemaVersion": 42,
        "time": {"from": "now-7d", "to": "now"}, "refresh": "1m",
        "panels": [
            _panel(1, "stat", "On target version", q["target"], ds, {"h": 5, "w": 8, "x": 0, "y": 0},
                   options={"textMode": "value", "colorMode": "none", "reduceOptions": {"calcs": ["lastNotNull"], "fields": "/.*/"}}),
            _panel(2, "barchart", "Sensors per version", q["versions"], ds, {"h": 5, "w": 16, "x": 8, "y": 0},
                   options={"xField": "version", "orientation": "horizontal", "showValue": "always"}),
            _panel(3, "table", "Rooms", q["rooms"], ds, {"h": 12, "w": 24, "x": 0, "y": 5},
                   options={"showHeader": True, "sortBy": [{"displayName": "room", "desc": False}]}),
            _panel(4, "state-timeline", "Version per room", q["timeline"], ds, {"h": 10, "w": 24, "x": 0, "y": 17},
                   fieldConfig={"defaults": {"displayName": "${__field.labels.room}"}, "overrides": []},
                   options={"showValue": "auto", "mergeValues": True}),
        ],
    }


def _rule(uid: str, title: str, flux: str, ds_uid: str, folder_uid: str, summary: str) -> dict:
    return {
        "uid": uid, "title": title, "folderUID": folder_uid, "ruleGroup": GROUP, "condition": "C",
        "for": "0m", "noDataState": "OK", "execErrState": "Error",
        "annotations": {"summary": summary}, "labels": {"project": "ltl"},
        "data": [
            {"refId": "A", "datasourceUid": ds_uid, "relativeTimeRange": {"from": 7200, "to": 0},
             "model": {"refId": "A", "query": flux}},
            {"refId": "B", "datasourceUid": "__expr__", "relativeTimeRange": {"from": 0, "to": 0},
             "model": {"refId": "B", "type": "reduce", "expression": "A", "reducer": "last",
                       "datasource": {"type": "__expr__", "uid": "__expr__"}}},
            {"refId": "C", "datasourceUid": "__expr__", "relativeTimeRange": {"from": 0, "to": 0},
             "model": {"refId": "C", "type": "threshold", "expression": "B",
                       "conditions": [{"evaluator": {"type": "gt", "params": [0]}}],
                       "datasource": {"type": "__expr__", "uid": "__expr__"}}},
        ],
    }


def build_rule_group(bucket: str, ds_uid: str, folder_uid: str = FOLDER_UID) -> dict:
    q = queries(bucket)
    return {"title": GROUP, "folderUid": folder_uid, "interval": 60, "rules": [
        _rule("ltl-silent-after-upd", "LTL: sensor silent after update", q["silent"], ds_uid, folder_uid,
              "Room {{ $labels.room }} got UPD more than 15 min ago and has not reported since."),
        _rule("ltl-attempts-used", "LTL: update attempts used up", q["attempts"], ds_uid, folder_uid,
              "Room {{ $labels.room }} failed its 3rd update attempt and is skipped."),
        _rule("ltl-rollout-halted", "LTL: rollout halted", q["halted"], ds_uid, folder_uid,
              "The bridge halted the rollout after two failures. Resume with 'Roll out to all'."),
    ]}


def main() -> None:
    ap = argparse.ArgumentParser(description=__doc__, formatter_class=argparse.RawDescriptionHelpFormatter)
    ap.add_argument("--host", required=True)
    ap.add_argument("--token-file", required=True, type=Path)
    ap.add_argument("--datasource-uid", required=True)
    ap.add_argument("--bucket", required=True)
    ap.add_argument("--check-only", action="store_true", help="run the queries, publish nothing")
    args = ap.parse_args()
    token = args.token_file.expanduser().read_text().strip()

    def api(method: str, path: str, data=None, extra: dict | None = None):
        req = Request(args.host.rstrip("/") + path, method=method,
                      data=json.dumps(data).encode() if data is not None else None,
                      headers={"Authorization": f"Bearer {token}", "Content-Type": "application/json", **(extra or {})})
        with urlopen(req, timeout=30) as resp:
            body = resp.read()
            return json.loads(body) if body else {}

    if not args.check_only:
        try:
            api("POST", "/api/folders", {"uid": FOLDER_UID, "title": "LTL"})
        except HTTPError as exc:
            if exc.code not in (409, 412):   # folder exists
                raise
        dash = api("POST", "/api/dashboards/db", {"dashboard": build_dashboard(args.bucket, args.datasource_uid),
                                                   "folderUid": FOLDER_UID, "overwrite": True,
                                                   "message": "LTL Firmware dashboard"})
        print("dashboard", dash.get("status"), args.host.rstrip("/") + dash.get("url", ""))
        api("PUT", f"/api/v1/provisioning/folder/{FOLDER_UID}/rule-groups/{GROUP}",
            build_rule_group(args.bucket, args.datasource_uid), {"X-Disable-Provenance": "true"})
        print("alert rules: 3 in group", GROUP)

    failed = 0
    for name, flux in queries(args.bucket).items():
        body = {"queries": [{"refId": "A", "datasource": {"type": "influxdb", "uid": args.datasource_uid},
                             "query": flux.replace("v.timeRangeStart", "-7d").replace("v.timeRangeStop", "now()")}],
                "from": "now-7d", "to": "now"}
        try:
            res = api("POST", "/api/ds/query", body)["results"]["A"]
        except HTTPError as exc:
            res = {"error": exc.read().decode(errors="replace")}
        if res.get("error"):
            failed += 1
            print(f"query {name}: ERROR {res['error'][:300]}")
        else:
            rows = sum(len(f["data"]["values"][0]) if f["data"]["values"] else 0 for f in res.get("frames", []))
            print(f"query {name}: ok, {rows} rows")
    raise SystemExit(1 if failed else 0)


if __name__ == "__main__":
    main()
```

- [ ] **Step 4: Run tests to verify they pass**

Run: `cd tool && pytest -v`
Expected: all PASS

- [ ] **Step 5: Check every query against the real InfluxDB (raspi-053), publishing nothing**

Run: `python3 tool/ltl_grafana.py --host http://192.168.2.53:3000 --token-file ~/.config/raspi-053/grafana-token --datasource-uid fg6cjergxq8sgc --bucket iobroker/autogen --check-only`
Expected: seven lines `query <name>: ok, <n> rows`, exit code 0. Before the Go bridge writes `fw`/`ltl_ota`, the row counts are 0 or the `target` query returns `no rollout`. Any `ERROR` line is a Flux syntax or type error: fix the query and rerun before publishing.

- [ ] **Step 6: Publish and verify through the API**

Run the same command without `--check-only`.
Expected: `dashboard success http://192.168.2.53:3000/d/ltl-firmware/ltl-firmware`, `alert rules: 3 in group ltl-firmware`, seven `ok` lines.

Then:

```bash
T=$(cat ~/.config/raspi-053/grafana-token)
curl -s -H "Authorization: Bearer $T" http://192.168.2.53:3000/api/dashboards/uid/ltl-firmware | python3 -c 'import json,sys; d=json.load(sys.stdin)["dashboard"]; print([p["type"] for p in d["panels"]])'
curl -s -H "Authorization: Bearer $T" http://192.168.2.53:3000/api/v1/provisioning/folder/ltl/rule-groups/ltl-firmware | python3 -c 'import json,sys; print([r["title"] for r in json.load(sys.stdin)["rules"]])'
```

Expected: `['stat', 'barchart', 'table', 'state-timeline']` and the three rule titles. If the rule-group endpoint answers 404 on this Grafana version, stop and report it instead of switching APIs silently (spec section 6 still needs the alerts).

- [ ] **Step 7: Docs**

Add a *Firmware Monitoring* section to `README.md`: what the dashboard shows, the three alerts, and the command from Step 6 with placeholders `<grafana-url>`, `<token-file>`, `<datasource-uid>`, `<bucket>`. Add a `CHANGELOG.md` entry under `[Unreleased]` → `### Added`: "**`tool/ltl_grafana.py`** — 'LTL Firmware' dashboard and three alerts (silent after update, attempts used up, rollout halted)".

- [ ] **Step 8: Commit**

```bash
git add tool/ltl_grafana.py tool/tests/test_grafana.py README.md CHANGELOG.md
git commit -m "feat(grafana): LTL Firmware dashboard and OTA alerts"
```

---

### Task 8: Maintainer release script `tool/ltl_release.py`

**Files:**
- Create: `tool/ltl_release.py`, `tool/tests/test_release.py`
- Modify: `.gitignore`, `README.md` (new section *Releases (maintainer)*), `CHANGELOG.md`

**Interfaces:**
- Consumes: `EEPROM_SECTOR` from `tool/arduino_config.py` (Task 4); the firmware's `#include "fw_version.h"` and the core's automatic signing (plan 2); `code/LTL_sensor/public.key` committed by plan 2.
- Produces: `fw_version(version_text: str, short_hash: str) -> str`; `asset_names(fw: str) -> tuple[str, str]` (names parsed by `asset_version()` of Task 3); `changelog_section(text: str, version: str) -> str`; CLI `python3 tool/ltl_release.py [--no-publish]` writing `dist/ltl-<v>-<hash>.bin` and `dist/ltl-<v>-<hash>.bin.gz.signed`.

- [ ] **Step 1: Write the failing tests**

`tool/tests/test_release.py`:

```python
import sys
from pathlib import Path
sys.path.insert(0, str(Path(__file__).parent.parent))
import pytest
from ltl_release import fw_version, asset_names, changelog_section
from ltl_programmer import asset_version


def test_fw_version():
    assert fw_version("5.1.0\n", "ab12cd3") == "5.1.0+ab12cd3"
    with pytest.raises(ValueError):
        fw_version("5.1", "ab12cd3")
    with pytest.raises(ValueError):
        fw_version("123.456.789", "ab12cd3ef")   # 21 characters > 20


def test_asset_names_roundtrip():
    bin_name, ota_name = asset_names("5.1.0+ab12cd3")
    assert (bin_name, ota_name) == ("ltl-5.1.0-ab12cd3.bin", "ltl-5.1.0-ab12cd3.bin.gz.signed")
    assert asset_version(bin_name) == asset_version(ota_name) == "5.1.0+ab12cd3"


def test_changelog_section():
    text = "# Changelog\n\n## [Unreleased]\n\n- wip\n\n## [5.1.0] — 2027-01-10 — OTA\n\n### Added\n\n- OTA\n\n## [5.0.0] — old\n\n- x\n"
    assert changelog_section(text, "5.1.0") == "### Added\n\n- OTA"
    with pytest.raises(ValueError):
        changelog_section(text, "5.2.0")
```

- [ ] **Step 2: Run tests to verify they fail**

Run: `cd tool && pytest tests/test_release.py -v`
Expected: FAIL with `ModuleNotFoundError: No module named 'ltl_release'`

- [ ] **Step 3: Implement `tool/ltl_release.py`**

```python
#!/usr/bin/env python3
"""Maintainer only: build, sign and publish a firmware release (spec section 3).

Needs code/LTL_sensor/private.key (never committed), arduino-cli with the ESP8266 core, gh (logged in).
python3 tool/ltl_release.py --no-publish   # build + sign into dist/ only
python3 tool/ltl_release.py                # … and create the GitHub release v<VERSION>
"""
import argparse
import gzip
import re
import shutil
import subprocess
import sys
import tempfile
from pathlib import Path

ROOT = Path(__file__).resolve().parent.parent
SKETCH = ROOT / "code" / "LTL_sensor"
FQBN = "esp8266:esp8266:generic:eesz=4M"     # 4 MB, no file system → largest OTA space
FLASH_BASE = 0x40200000                       # flash is mapped here on the ESP8266
sys.path.insert(0, str(Path(__file__).parent))
from arduino_config import EEPROM_SECTOR      # noqa: E402


def fw_version(version_text: str, short_hash: str) -> str:
    version = version_text.strip()
    if not re.fullmatch(r"\d+\.\d+\.\d+", version):
        raise ValueError(f"VERSION must look like 5.1.0, got {version!r}")
    fw = f"{version}+{short_hash}"
    if len(fw) > 20:
        raise ValueError(f"FW_VERSION {fw} is longer than 20 characters")
    return fw


def asset_names(fw: str) -> tuple[str, str]:
    base = "ltl-" + fw.replace("+", "-")     # '+' is not safe in release asset names
    return base + ".bin", base + ".bin.gz.signed"


def changelog_section(text: str, version: str) -> str:
    m = re.search(rf"^## \[{re.escape(version)}\][^\n]*\n(.*?)(?=^## \[|\Z)", text, re.M | re.S)
    if not m or not m.group(1).strip():
        raise ValueError(f"CHANGELOG.md has no section ## [{version}]")
    return m.group(1).strip()


def _core_file(pattern: str) -> Path:
    found = sorted(Path.home().glob(pattern))
    if not found:
        raise SystemExit(f"Not found: ~/{pattern} (ESP8266 core installed with arduino-cli?)")
    return found[-1]


def _run(cmd: list, **kw) -> subprocess.CompletedProcess:
    return subprocess.run(cmd, cwd=ROOT, capture_output=True, text=True, **kw)


def main() -> None:
    ap = argparse.ArgumentParser(description=__doc__, formatter_class=argparse.RawDescriptionHelpFormatter)
    ap.add_argument("--no-publish", action="store_true", help="build and sign into dist/, no GitHub release")
    args = ap.parse_args()

    key = SKETCH / "private.key"
    if not key.is_file():
        sys.exit("code/LTL_sensor/private.key missing: releases are signed on the maintainer's Mac only")
    if not (SKETCH / "public.key").is_file():
        sys.exit("code/LTL_sensor/public.key missing")
    if _run(["git", "status", "--porcelain", "--", "code/LTL_sensor", "VERSION"]).stdout.strip():
        sys.exit("Uncommitted changes in code/LTL_sensor or VERSION: commit first, the version names the commit")
    sha = _run(["git", "rev-parse", "HEAD"], check=True).stdout.strip()
    version = (ROOT / "VERSION").read_text().strip()
    fw = fw_version(version, sha[:7])
    notes = changelog_section((ROOT / "CHANGELOG.md").read_text(), version)
    bin_name, ota_name = asset_names(fw)
    dist = ROOT / "dist"
    dist.mkdir(exist_ok=True)

    with tempfile.TemporaryDirectory() as tmp:
        sketch = Path(tmp) / "LTL_sensor"
        shutil.copytree(SKETCH, sketch)                       # sketch + both keys → automatic signing
        (sketch / "fw_version.h").write_text(f'#define FW_VERSION "{fw}"\n')
        out = Path(tmp) / "out"
        r = _run(["arduino-cli", "compile", "--fqbn", FQBN, "--output-dir", str(out), str(sketch)])
        if r.returncode:
            sys.exit(r.stdout + r.stderr)
        image, elf, signed = (out / "LTL_sensor.ino.bin", out / "LTL_sensor.ino.elf",
                              out / "LTL_sensor.ino.bin.signed")
        # Without the signing recipe the firmware has no public key and would accept ANY update
        if not signed.is_file():
            sys.exit("arduino-cli did not sign the build (no LTL_sensor.ino.bin.signed). The firmware would "
                     "accept unsigned updates: do not release. See spec, open point 'Automatic signing'.")
        if fw.encode() not in image.read_bytes():
            sys.exit(f"FW_VERSION {fw} is not in the image: does LTL_sensor.ino include fw_version.h?")
        nm = _core_file("Library/Arduino15/packages/esp8266/tools/xtensa-lx106-elf-gcc/*/bin/xtensa-lx106-elf-nm")
        syms = subprocess.run([str(nm), str(elf)], capture_output=True, text=True, check=True).stdout
        m = re.search(r"^([0-9a-f]+) \w _EEPROM_start$", syms, re.M)
        if not m or int(m.group(1), 16) - FLASH_BASE != EEPROM_SECTOR:
            got = hex(int(m.group(1), 16) - FLASH_BASE) if m else "missing"
            sys.exit(f"EEPROM sector is {got}, tool expects {hex(EEPROM_SECTOR)}: "
                     "update EEPROM_SECTOR in tool/arduino_config.py")

        shutil.copy(signed, dist / bin_name)
        gz = dist / (bin_name + ".gz")
        gz.write_bytes(gzip.compress(image.read_bytes(), compresslevel=9, mtime=0))
        signing = _core_file("Library/Arduino15/packages/esp8266/hardware/esp8266/*/tools/signing.py")
        subprocess.run([sys.executable, str(signing), "--mode", "sign", "--privatekey", str(key),
                        "--bin", str(gz), "--out", str(dist / ota_name)], check=True)
        gz.unlink()
    print(f"built {fw}:\n  dist/{bin_name}\n  dist/{ota_name}")

    if args.no_publish:
        return
    r = subprocess.run(["gh", "release", "create", f"v{version}", str(dist / bin_name), str(dist / ota_name),
                        "--title", f"LTL firmware {fw}", "--target", sha, "--notes-file", "-"],
                       cwd=ROOT, input=f"Firmware `{fw}`\n\n{notes}\n", text=True)
    if r.returncode:
        sys.exit("gh release create failed (tag already exists? not logged in?)")


if __name__ == "__main__":
    main()
```

Append to `.gitignore`:

```
dist/
code/LTL_sensor/private.key
```

- [ ] **Step 4: Run tests to verify they pass**

Run: `cd tool && pytest -v`
Expected: all PASS

- [ ] **Step 5: Dry run on the maintainer's Mac (needs plan 2 merged and the key pair from plan 2)**

Run: `git check-ignore code/LTL_sensor/private.key && python3 tool/ltl_release.py --no-publish`
Expected: `code/LTL_sensor/private.key` printed (ignored), then `built 5.1.0+<hash>` with both files. Then:

```bash
SIGNING=$(ls ~/Library/Arduino15/packages/esp8266/hardware/esp8266/*/tools/signing.py | tail -1)
gzip -dc dist/ltl-*.bin.gz.signed 2>/dev/null | head -c 1 | xxd   # e9 = ESP8266 image magic
ls -l dist/
```

Expected: `e9` (gzip ignores the trailing signature), the `.bin` about 300–400 KB, the `.gz.signed` smaller. Flash `dist/ltl-*.bin` to one board with the tool (copy it into `tool/.cache/` under the same name) to confirm it boots into setup mode.

- [ ] **Step 6: Publish the first release**

Bump `VERSION` and add a `## [5.1.0] — <date> — OTA` section to `CHANGELOG.md`, commit, then run `python3 tool/ltl_release.py`.
Expected: `gh` prints the release URL. Then `cd tool && python3 -c "from ltl_programmer import fetch_latest_release as f; print(f()['version'])"` prints `5.1.0+<hash>`.

- [ ] **Step 7: Docs**

Add *Releases (maintainer)* to `README.md`: create the key pair once (`openssl genrsa -out code/LTL_sensor/private.key 2048`, `openssl rsa -in code/LTL_sensor/private.key -outform PEM -pubout -out code/LTL_sensor/public.key`), commit only `public.key`, back up `private.key` in a password manager, lost or stolen key = new pair + every sensor re-flashed by cable once; then `python3 tool/ltl_release.py`. Add a `CHANGELOG.md` entry: "**`tool/ltl_release.py`** — maintainer release: build, sign, publish (refuses to run without the private key and refuses unsigned builds)".

- [ ] **Step 8: Commit**

```bash
git add tool/ltl_release.py tool/tests/test_release.py .gitignore README.md CHANGELOG.md
git commit -m "feat(release): one-command signed firmware release for the maintainer"
```

---

## Self-Review

**Spec coverage**

| Spec item | Task |
|---|---|
| 3. Refuse without `private.key`, temp sketch dir with both keys, `FW_VERSION`, 4 MB, two assets, `gzip -9` then sign, `gh release create v<version>` with CHANGELOG notes | 8 |
| 5. Download latest release asset (public, no login, cached) | 3 |
| 5. Flash with esptool, verified-hash check, FLASH + WAKE + RESET | 4, 5 |
| 5. Self-test via `parse_serial_output()`, room, `CFG_*` lines, `CONFIG:<room>`, wait for `CONFIG_SAVED`/`WIFI_OK`/`SETUP_DONE`, update `sensors_<location>.csv` | 2, 5 |
| 5. `substitute_template()`, `SETUP_SKETCH_DIR`, compile phase removed, no `arduino-cli` for flashing | 4, 5 |
| 5. "Update sensors" (version + notes, `PUT /admin/release`, canary default = last room flashed, `rooms: [canary]`) | 6 |
| 5. "Roll out to all" (`"all"`, resumes after confirmation) | 6 |
| 5. `mqtt_server` → `bridge_server`, `mqtt_port` dropped, `bridge_token` | 1 |
| 2b. Re-test / re-assign by erasing the config by cable | 5 (every flash writes the erased sector, Decision 8) |
| 6. Dashboard: stat X/N, bar chart, table (room, version, last seen, battery, RSSI, attempts), state timeline | 7 |
| 6. Alerts: silent 15 min after `UPD`, 3 attempts used, rollout halted | 7 |
| Migration 3: one cable flash per sensor with the tool | 5 |

Not in this plan: firmware setup mode and signing keys, `code/LTL_setup/` removal (plan 2), Go bridge and its `ltl_ota` writes (plan 1), stopping Mosquitto and the ioBroker logging.

**Placeholder scan:** no TBD/TODO; every code step has code; hardware checks name exact expected output.

**Type consistency:** `read_network_from_credentials` keys (`bridge_server`, `bridge_token`) are used unchanged in Tasks 2, 5, 6. `asset_version` (Task 3) parses the names of `asset_names` (Task 8), covered by `test_asset_names_roundtrip`. `RoomInputModal` returns `(room, ip_text)` with `net_prefix` (Task 5) and `room` without (Task 6). `EEPROM_SECTOR` is defined in Task 4 and checked in Task 8.
