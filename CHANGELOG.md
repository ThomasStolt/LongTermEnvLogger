# Changelog

## [Unreleased]

### Added

- **`tool/mqtt_consumer_to_ltl.py`** — one-time copy of telegraf's `mqtt_consumer` history into `ltl`
- **Over-the-air updates** (`code/LTL_sensor/LTL_sensor.ino`, `bridge/ltl_udp_bridge.py`, `tool/ota_publish.py`):
  the datagram carries the firmware version (`sensor/fw/<room>`); the bridge serves signed images over HTTP
  (port 8266, only to the IP of that room) and answers `OK;UPDATE` when the version differs; the sensor fetches,
  verifies (RSA signature, `code/LTL_sensor/public.key`) and installs it. `tool/ota_publish.py` builds a site image
  (`all.bin`) or single-room images and copies them to the bridge. The private key is gitignored
- **Room number in flash** — a cable flash stores the room once, so one site image fits all sensors of a site;
  the bridge's MAC address is kept in flash as well and entered into the ARP table directly
- **`tool/ltl_programmer.py`** — stamps the firmware version (UTC build time) and copies the signing keys
- **`case/ltl_v6_case.scad`** — panel channel set to the measured 2.65 mm, with a slit for the solder joints in the
  middle of the panel's leading edge
- **`kicad_6.0/`** — board V6: V5 rearranged for mounting with the top edge pointing down. The SHT40 island sits
  right of the solar charger instead of between the buttons, the buttons form an evenly spaced group next to it,
  the UART socket moved to the left edge, the section frames on the silkscreen are gone. Routed fresh (26 signal
  vias, as V5), JLCPCB files in `production/`
- **`kicad_6.S/`** — board V6.S, student version of V6: ten resistors (8 × 10 kΩ, 2 × 1 kΩ), the three buttons,
  the 100 µF capacitor and the solar socket are through-hole with enlarged holes and pads; JLCPCB files without
  those parts
- **`kicad_6.L/`** — draft of a LoRaWAN version (RAK3172), on hold
- **`case/ltl_v6_case.scad`** + STLs — housing V6 for boards V6 and V6.S (V6.L with `BOARD = "V6.L"`): sensor
  chamber, buttons and lock screw moved for the new boards; M3 heat-set inserts in the base for the lid screws
  and the lock screw; the solar panel slides into a channel in the lid that the base wall closes, so it is held on
  all four edges without glue; sensor vents as rectangular and round holes instead of long slits. Not test
  printed yet
- **`README.md`** — V6 / V6.S section with the students' parts list and assembly notes
- **`code/LTL_sensor/LTL_sensor.ino`**, **`bridge/ltl_udp_bridge.py`** — WiFi signal strength per room:
  RSSI (dBm) appended to the datagram and published as `sensor/rssi/<room>`; costs no extra radio
  traffic. The bridge still accepts datagrams from firmware without it
- **`code/LTL_sensor/LTL_sensor.ino`**, **`bridge/ltl_udp_bridge.py`** — access point per room: BSSID and
  channel appended to the datagram, published as `sensor/bssid/<room>` and `sensor/channel/<room>`, written to
  InfluxDB as `bssid` (text) and `channel`. Older datagrams are still accepted
- **`code/LTL_sensor/LTL_sensor.ino`** — a quick reconnect below −75 dBm triggers one normal connect to find a
  better access point (`pinned` = 2). A learned AP that is weak anyway is flagged in the flash memo and not
  rescanned again, so the flash is written at most once per normal connect. The memo layout changed
  (`AP_MAGIC` 0xA6): the first wake after flashing relearns the access point
- **`bridge/ltl_udp_bridge.py`** — optional InfluxDB 2 output (`--influx-url`, `--influx-org`,
  `--influx-bucket`, token in `INFLUX_TOKEN`): one point per datagram in the measurement `ltl`, written after
  the `OK` so a slow database never keeps a sensor awake

### Fixed

- **`code/LTL_sensor/LTL_sensor.ino`** — on one enterprise WiFi most measurements were lost: the access point
  saw association and handshake but no data frame. If the first send round gets no reply, the sensor now
  reconnects and sends a second round (`pinned` + 20); data goes at a fixed 12 Mbps (that network has the 802.11b
  rates switched off), the second round uses the normal rate control. First evening on the affected sensor: about
  three quarters of the wakes arrived instead of about a third; the cause is not found yet. The sensor also
  disconnects cleanly before switching off
- **`bridge/ltl_udp_bridge.py`** — starts on Raspberry Pi OS bullseye (Python 3.9, paho-mqtt 1.6)
- **`tool/ltl_programmer.py`** — an aborted upload was reported as success (arduino-cli exits with 0 when
  esptool fails), leaving a board with damaged firmware that crash-loops with the blue LED on. The tool now
  requires esptool's verified hash
- **`code/LTL_sensor/LTL_sensor.ino`** — the connect to the learned access point never succeeded: it takes about
  1.1 s on real hardware and timed out after 1.0 s, so every wake fell back to the normal connect (5 s awake).
  Timeout raised to 2 s; measured on the first V5 board: about 1.3 s awake
- **`code/LTL_sensor/LTL_sensor.ino`** — lost measurements after a fast connect: on some wakes the access point
  forwards nothing for up to 0.8 s after associating, and the sensor switched off after two 100 ms attempts.
  It now resends every 100 ms until the bridge's `OK` arrives (limit 1.5 s)

### Changed

- **`bridge/go`** — answers `OK;UPDATE` and serves `/fw/<room>.bin` (only to the room's own IP), the protocol of
  the deployed firmware, and accepts `pinned` 20–32 (second send round); runs at the school instead of the Python
  bridge. New `ltl_ota` events: `queued` for each room a rollout covers that is not on the release yet, and
  `deferred-signal` / `deferred-battery` once per release when a covered room's signal or battery is too weak
  for an update. A pending update fails after 30 min without a datagram (was 15); a later datagram with the new
  version still records `succeeded` and no longer counts as a failure of the wave
- **`tool/ota_publish.py`** — releases through the bridge's admin API (`--rooms` canary, then `--rollout all`)
  instead of copying image files
- **`bridge/ltl_udp_bridge.py`** — every log line starts with the UTC time
- **`code/LTL_sensor/LTL_sensor.ino`** — `awake_ms` is the time of the attempt that reached the bridge, so
  `sensor/awake/<room>` shows per room how close a site's WiFi comes to the two timeouts (2 s connect, 1.5 s
  acknowledge). Compiled, not yet flashed to a board

### Added

- **`bridge/ltl_udp_bridge.py`** — UDP → MQTT bridge for the broker host (paho-mqtt 2.x); validates each
  datagram, publishes `sensor/temp|hum|volt|awake|pinned/<room>`, answers `OK`
- **`code/LTL_sensor/LTL_sensor.ino`** — GPIO13 timing marker for the oscilloscope (HIGH from WiFi
  connected until the bridge's OK); awake time and pinning result reported with every measurement
- **`kicad_5.0/`** — 3D model for the SHT40 (EasyEDA C2909890; KiCad's referenced model doesn't ship),
  footprint copied into `LTL_V5.pretty`
- **`kicad_5.0/`** — Board fully routed (bottom layer kept as ground plane with a few short hops, 135 GND
  stitching vias); battery-divider switch moved next to the LDO, series/pull-up resistors moved to their ESP pins
- **`kicad_5.0/production/`** — JLCPCB files: Gerber ZIP, BOM and CPL (rotations/positions converted to
  JLCPCB's footprints by pad matching: U1, U2, U3, Q1–Q3 differ from KiCad)
- **`case/`** — 3D-printable housing (OpenSCAD source + STL): base with separate sensor chamber, lid with
  solar panel window and WAKE pin hole, wall plate with hidden screws
- **`README.md`** — Hardware V5, JLCPCB ordering and housing sections with renders in `images/`

### Changed

- **`code/LTL_sensor/LTL_sensor.ino`** — learns its access point: after a normal connect it stores BSSID +
  channel in flash (only when they change) and connects to it directly next time; falls back to a normal
  connect after 1 s
- **`code/LTL_sensor/LTL_sensor.ino`** — one UDP datagram to the bridge instead of a TCP/MQTT session
  (PubSubClient no longer needed); the 200 ms flush delay is gone
- **`case/`** — wall plate V2: screw holes for 4 mm countersunk screws (Ø 4.5 mm, 8.6 mm countersink,
  was Ø 5.5 / 11.2 mm); the housing hangs on four studs instead of two (base has four keyholes). Plate and
  base STLs re-exported, lid unchanged

### Removed

- **`tool/ltl_programmer.py`** — BSSID/channel pinning at flash time (`format_bssid_c_array`, `USE_BSSID`
  substitution) and the `bssid`/`channel` registry columns (dropped from existing CSV files on read):
  sensors are flashed at a desk, so the AP strongest there is often not the one in the room

## [5.0.0] — 2026-11-26 — Hardware V5: solar charging, SMD, WAKE button

Version numbers now follow the hardware revision (tool v5.x = board V5).

### Added

- **`kicad_5.0/`** — Hardware revision 5.0 (schematic + PCB; sensor island, ESP supply, solar block and long signal runs routed)
  - Solar charging with TI BQ25504 (JLCPCB C157471): charges the 18650 to 4.11 V, MPPT at ~79 % of Voc, 65 °C charge cut-off
  - Solar input J3: vertical PH2.0 (JST-PH compatible) SMD header, LCSC C722761, below the battery (plug from the top, lower than the 18650)
  - Reverse-polarity protection for the 18650 (Q1, AO3401A)
  - Battery minus wired directly to GND (J1 switch/charge header removed: no manual charging at 70+ rooms)
  - Battery voltage sensor: R12 (+3V3→GND load) removed, C14 100 nF filter at the ESP ADC pin added; R13 10k → 100k (Q3 gate pull-up: 42 µA instead of 0.42 mA while awake)
  - C4 (TPL5111 DONE filter) 10 µF → 100 nF: power-off ~2 ms instead of ~0.22 s after DONE (≈1.2 mAh/day saved)
  - "Always on" jumper JP1 replaced by a WAKE push button (Wake1, TPL5111 manual power-on)
  - FLASH / WAKE / RESET buttons in one row on the top edge (left to right); flashing guide on the
    silkscreen and on the schematic: hold FLASH, tap WAKE, tap RESET, release FLASH, upload
  - All assembled parts SMD (0603 minimum) with LCSC part numbers; JLCPCB BOM in `kicad_5.0/production/`
  - Battery holder BT1 (Keystone 1042) hand-soldered, not in the JLCPCB BOM (saves ~$4.86 + $3 per order)
  - SHT40 temperature + humidity sensor (U6, LCSC C2909890) replaces the DS18B20: on a sensor island milled
    free with 1 mm slots (3.2 mm bridge) between WAKE and RESET, I2C on GPIO12 (SDA) / GPIO14 (SCL) with
    10k pull-ups, no copper pour on the island; the I2C header J2 is gone
  - ESP-12F, AO3400A/AO3401A battery-divider switch, MLCCs instead of electrolytics
  - Board size and mounting holes unchanged from v4; corners rounded to 3 mm; copper-to-edge 0.5 mm;
    the long battery slot is now a 20 x 8 mm finger hole; test points TP1–TP8 removed
  - ESP moved 5.6 mm up (antenna ~7.5 mm from the H3 screw and from the battery); C10 directly at VCC,
    GND vias at the module; bottom layer kept as an unbroken ground plane (one 2 mm SOLAR_IN hop)
  - BQ25504 block re-placed per TI layout guidance: C3/C2 at VSTOR–VSS, then C1 at VIN_DC, then L1;
    MΩ dividers and C13 on short traces in a no-pour area
  - DELAY and +4V2 to the WAKE button run along the top edge; DONE runs under the battery holder
  - Schematic on a single A3 page with direct wiring (power symbols only for GND / +3V3 / +4V2)
  - 3D models for all components (KiCad library, EasyEDA/LCSC STEP files in `libraries/3dmodels/`)

### Changed

- **`code/LTL_sensor/LTL_sensor.ino`** — Battery cut-off raised from ~2.7 V (ADC 560) to ~3.3 V (ADC 690)
- **`code/LTL_sensor/LTL_sensor.ino`** — SHT40 instead of DS18B20: measurement overlapped with the WiFi
  connect, CRC-checked, temperature with 0.01 °C resolution; new topic `sensor/hum/<room>` (%RH);
  the BSSID guard delay drops from 100 ms to 10 ms; no OneWire/DallasTemperature libraries needed
- **`code/LTL_setup/LTL_setup.ino`** — Reports `SHT40:<serial>|<°C>|<%RH>` (or `SHT40:NOT_FOUND`)
  instead of the DS18B20 address
- **`tool/ltl_programmer.py`** — Flash instructions for board V5 (FLASH + WAKE + RESET sequence, ~5 min
  power window); version 5.0.0
- **`tool/ltl_programmer.py`** — SHT40 check in the setup step (serial number + first reading in the log);
  no sensor address is baked into the firmware any more (`format_ds18b20_c_array` removed); registry
  column `ds18b20_address` renamed to `sensor_serial`, existing `sensors_*.csv` files are migrated on read
- **`README.md`** — Flash mode section rewritten for board V5

## [1.2.0] — 2026-03-29 — Credentials UX, Debug Panel & Code Quality

### Added

- **`tool/ltl_programmer.py`** — Per-location sensor registry
  - Separate `sensors_<location>.csv` per credentials file (e.g. `sensors_home.csv`, `sensors_school.csv`)
  - Auto-creates the CSV when switching credentials if none exists yet
  - Switching credentials in the panel immediately reloads the matching registry

- **`tool/ltl_programmer.py`** — Always-visible Serial Debug panel
  - Dedicated `RichLog` strip at the bottom showing every raw line received from the ESP during setup-sketch read
  - Non-focusable (excluded from Tab order and active-panel highlighting)

- **`tool/ltl_programmer.py`** — Baud rate selector and serial retry loop
  - `Select` widget in the flash overlay lets the user pick 9600 / 74880 / 115200 / 230400 / 460800 baud before flashing
  - On serial read timeout, the overlay re-appears with a "Retry →" button; user can change baud and retry without reflashing

- **`tool/ltl_programmer.py`** — Two-column credentials panel
  - Left column: scrollable file list with `>` indicator and bright-green highlight on selected file; blue "Location / File" sub-header
  - Right column: network info (IP, Network, Gateway, DNS, MQTT Broker) with blue "Contents" sub-header
  - `CredsList` custom widget renders with Rich `Text` (no-wrap, ellipsis overflow)

### Changed

- **`tool/ltl_programmer.py`** — Panel title styling
  - All panel titles always shown with inverted colours (blue background, dark text)
  - Active panel title highlighted in neon yellow (`#ffff00`) matching the active frame border
  - "Status" panel renamed to "System Log"

- **`tool/ltl_programmer.py`** — OTA port filtering
  - `detect_ports()` skips ports where `arduino-cli board list` reports `protocol == "network"`, eliminating OTA device noise from the Serial Ports panel

- **`tool/ltl_programmer.py`** — All UI strings now English
  - Modals (`NewCredentialsModal`, `ConfirmModal`, `RegistryEntryModal`) previously used German labels, buttons, and error messages — all translated
  - Inline comments in `write_credentials_file` translated

### Fixed

- **`tool/ltl_programmer.py`** — Thread safety: `baud_rate` is now read via `_get_baud_rate()` which schedules a `call_from_thread` read, eliminating the DOM race condition in the serial retry worker
- **`tool/ltl_programmer.py`** — `TemporaryDirectory` for production firmware now uses a `with` block — guaranteed cleanup even if compilation or upload raises
- **`tool/ltl_programmer.py`** — `credentials.h` copy in setup sketch directory is now always removed via `try/finally`, even on early-exit compile/upload failures
- **`tool/ltl_programmer.py`** — `write_network_to_credentials` and `write_credentials_file` raise `ValueError` on malformed IP segment counts instead of `IndexError`
- **`tool/ltl_programmer.py`** — `NewCredentialsModal` rejects SSID/password containing `"` to prevent C-string injection in generated `.h` files
- **`tool/ltl_programmer.py`** — Compile error log now shows `stdout` when `stderr` is empty (`arduino-cli` writes error detail to `stdout` in some failure modes)
- **`tool/ltl_programmer.py`** — `detect_ports` now catches all exceptions (not just `FileNotFoundError` and `TimeoutExpired`)
- **`tool/ltl_programmer.py`** — `load_csv_rooms` uses `_room_int` helper — no `ValueError` crash on manually-edited CSVs with non-integer room numbers
- **`tool/ltl_programmer.py`** — `parse_serial_output` guards `int()` conversion on WIFI `channel`/`rssi` fields — malformed ESP lines are silently skipped

### Refactored

- **`tool/ltl_programmer.py`** — `_compile` promoted to module-level `_compile_sketch()` — independently unit-testable, no class dependency
- **`tool/ltl_programmer.py`** — `FlashOverlay` exposes `trigger_continue()` public method; `LTLProgrammerApp.on_key` no longer accesses private `_continue_event` directly
- **`tool/ltl_programmer.py`** — `_PANEL_IDS` no longer includes the debug panel; active-panel CSS for debug removed
- **`tool/ltl_programmer.py`** — Dead attribute `self._button_label` removed from `FlashOverlay.show_instructions`

## [1.1.0] — 2026-03-23 — TUI Panel Highlight & Network Config

### Changed

- **`tool/ltl_programmer.py`** — Visual improvements to panel selection
  - All four panels unified to the same blue (`#89b4fa`) border and title colour
  - Active panel highlighted with a heavy neon-yellow (`#ffff00`) border and filled blue title
  - Initial active panel correctly set to Serial Ports (matching Textual's default focus)
  - Fixed: programmatic `move_cursor()` calls no longer steal the active highlight from the focused panel
  - `_set_active_panel` short-circuits when the panel hasn't changed (eliminates 5 redundant DOM queries per focus event)
  - Panel ID mapping extracted to a class-level constant `_PANEL_IDS`
  - App header styled with a double blue frame and increased height

- **`tool/ltl_programmer.py`** — Network config write-back
  - `write_network_to_credentials()` — writes gateway, DNS, MQTT, and subnet back to `credentials_*.h`
  - Network edit dialog (`NetworkConfigScreen`) for editing config in-TUI

- **`credentials.example.h`** — Gateway and DNS now explicit fields instead of derived from `net_prefix.1`

- **`code/LTL_sensor/LTL_sensor.ino`** — Uses explicit `gw_*` / `dns_*` constants from credentials

## [1.0.0] — 2026-03-23 — Battery Optimization & Programmer Tool

### Added

- **`tool/ltl_programmer.py`** — Interactive TUI programmer tool (Textual, Catppuccin Mocha dark theme)
  - Two-step ESP8266 flash workflow (setup sketch → production firmware)
  - Auto-detection of USB serial ports with live hotplug refresh every 2 s
  - Pre-selection of `usbserial` port and matching credentials SSID
  - Auto-selection of strongest WiFi signal matching the credentials SSID (BSSID pinning)
  - Parallel background compilation while user prepares hardware
  - Continue button disabled until compiler finishes (visual feedback)
  - Combined flash-mode + run-mode instruction screen (single screen per step)
  - Sensor registry panel (newest entry first, timestamp display)
  - CSV upsert — each room appears only once, newest flash overwrites
  - Room number overwrite warning with Enter-to-confirm support
  - Full keyboard navigation: F Flash, R Refresh, Q Quit, Enter Confirm
  - Clean shutdown on Q without hanging background threads

- **`code/LTL_setup/LTL_setup.ino`** — Setup/discovery sketch for ESP8266
  - Reads DS18B20 OneWire address, MAC address, and nearby WiFi networks
  - Outputs structured lines (`MAC:`, `DS18B20:`, `WIFI:`, `SETUP_DONE`) at 115200 baud

- **`code/LTL_sensor/LTL_sensor.ino`** — Optimized production firmware
  - 9-bit DS18B20 resolution (±0.5°C) with async conversion overlapped with WiFi connect
  - Hardcoded DS18B20 address (no bus scan on each wake)
  - Optional BSSID + channel pinning for faster WiFi reconnection (~200–400 ms saved)
  - Low-battery cutoff (ADC threshold, prevents LiIon deep discharge)
  - Publishes temperature and voltage via MQTT
  - Hardware power-off via GPIO15 DONE signal

- **`tool/arduino_config.py`** — Board FQBN and timing constants
- **`tool/requirements.txt`** — Python dependencies (`textual`, `pyserial`, `rich`, `pytest`)
- **`tool/tests/test_utils.py`** — Unit tests for all pure utility functions
- **`credentials.example.h`** — Template for WiFi credentials (never commit real credentials)

### Changed

- README updated: TUI tool documentation, keyboard shortcuts, updated prerequisites (Python 3.10+, `pip install -r tool/requirements.txt`)

---

## [0.2.0] — 2024-03-08 — Hardware Prototyping

- KiCad schematic and PCB layout for sensor hardware
- LiIon battery circuit with protection and solar charging

## [0.1.0] — 2024-03-06 — Initial Firmware

- First working ESP8266 sketch with DS18B20 and MQTT
- WiFi credentials moved to separate `credentials.h` (gitignored)
