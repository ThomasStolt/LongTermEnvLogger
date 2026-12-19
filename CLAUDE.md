# CLAUDE.md

This file provides guidance to Claude Code (claude.ai/code) when working with code in this repository.

## Project Overview

LongTermEnvLogger is a battery-powered WiFi environmental sensor system for long-term temperature monitoring in buildings. It consists of:
- **ESP8266 firmware** (Arduino/C++) — two sketches: setup discovery and production measurement
- **Python TUI programmer** (`tool/ltl_programmer.py`) — flashes and configures sensors via Textual
- **Bridge** (`bridge/go`, `ltl-bridge`) — runs on the InfluxDB host, writes the sensors' datagrams to InfluxDB and serves firmware updates; `bridge/ltl_udp_bridge.py` (UDP → MQTT) is kept for a rollback
- **KiCad PCB** — hardware schematic and layout

## Development Commands

### Python Tool

```bash
# Install dependencies
pip install -r tool/requirements.txt

# Run the programmer TUI
cd tool && python3 ltl_programmer.py

# Run all tests
cd tool && pytest

# Run a single test file
cd tool && pytest tests/test_utils.py -v
```

### Arduino / ESP8266 Firmware

The programmer tool handles compilation internally. For manual operations:

```bash
# Install ESP8266 core (one-time)
arduino-cli core install esp8266:esp8266

# Compile manually
arduino-cli compile --fqbn esp8266:esp8266:generic code/LTL_setup
arduino-cli compile --fqbn esp8266:esp8266:generic code/LTL_sensor

# Upload manually
arduino-cli upload --fqbn esp8266:esp8266:generic --port /dev/ttyUSB0 code/LTL_setup
```

Board FQBN is set in `tool/arduino_config.py`. Common values: `esp8266:esp8266:generic`, `esp8266:esp8266:nodemcuv2`, `esp8266:esp8266:d1_mini`.

## Architecture

### Two-Sketch Workflow

Programming a sensor is always a two-phase process:

1. **LTL_setup.ino** — runs once; reads the MAC address, checks the SHT40 (serial number + one reading), scans nearby WiFi networks, and tests credentials. Outputs a structured serial protocol (`MAC:`, `SHT40:<serial>|<°C>|<%RH>` or `SHT40:NOT_FOUND`, `WIFI:`, `WIFI_OK/FAIL`, `SETUP_DONE`).
2. **LTL_sensor.ino** — production firmware; pre-configured with all addresses and credentials at compile time. No runtime discovery.

This separation enables firmware optimization: all bus scanning, network scanning, and dynamic configuration is eliminated from the production sketch.

### Production Firmware Cycle

Every ~5 minutes (triggered by external hardware timer):
1. Check battery ADC — power off if below threshold to prevent LiIon deep discharge
2. Start an SHT40 high-precision measurement (I2C command 0xFD, max 8.3 ms)
3. Connect WiFi: learned AP (BSSID + channel from flash, 2 s timeout; a pinned connect takes about 1.1 s), else a normal connect, whose AP is then stored (flash written only on change). A pinned connect below −75 dBm triggers one normal connect to look for a better AP; the memo's `weak` flag stops that from repeating on every wake
4. Read temperature + humidity (CRC-checked), send one UDP datagram `room;temp;hum;adc;awake_ms;pinned;rssi;bssid;channel;fw` to the bridge (port 1885) at a fixed 12 Mbps, resend every 100 ms until the bridge's `OK` arrives (up to 1.5 s). No reply: reconnect, normal rate control, ARP lookup, second round (`pinned` + 20)
5. Reply `OK;UPDATE`: fetch `/fw/<room>.bin` from the bridge (port 8266), verify the signature (`public.key`), install, restart
6. Disconnect from the AP, GPIO15 HIGH → external latch circuit cuts power completely

Key pins: GPIO12/GPIO14 (I2C SDA/SCL to the SHT40 at 0x44), GPIO13 (scope timing marker), GPIO15 (DONE/power-cut), A0 (battery ADC).

Static IP: network prefix from `credentials.h` + `.<room_number>`. The room number (1–254) is stored in flash by the first cable flash (OTA site images carry room 0) and also serves as the MQTT topic identifier. OTA: `tool/ota_publish.py` releases to the Go bridge's admin API (canary rooms, then all); `code/LTL_sensor/private.key` is gitignored and must never be committed.

### Programmer Tool (`tool/ltl_programmer.py`)

Textual TUI (Catppuccin Mocha theme) with background worker threads:

- **Utility functions** (pure, unit-tested): `parse_serial_output`, `substitute_template`, `find_credentials_files`, `load_csv_rooms`, `read_csv_rows`, `upsert_csv_row`, `detect_ports`
- **Parallel compilation**: Compiles firmware in background while user prepares hardware for flashing
- **Sensor registry**: `tool/sensors.csv` (gitignored) — upserted by room number after each successful flash
- **Credential files**: `credentials_*.h` pattern (gitignored); `credentials.example.h` is the template in-repo

### Template Substitution

`substitute_template()` injects the room number into `LTL_sensor.ino` via regex substitution; WiFi and network settings come from the copied `credentials.h`. The firmware source contains placeholder values that are replaced per-sensor at flash time.

### Testing

Tests cover all pure utility functions in `tool/tests/test_utils.py`. Tests use `pytest` with `tmp_path` fixtures for file-system operations. No mocking of Arduino/serial calls — those are integration concerns handled by the TUI workflow.
