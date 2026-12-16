# Long Term Environment Logger

The aim of this project is to measure, store, display and evaluate the temperature in the rooms of a large building over an extended time period. This project has 2 main components:

A. The hardware of the sensor.

B. The server infrastructure to receive, store and display the measurements.

## The Hardware

1. An ultra-low power timer circuit that uses nano-Amps only when asleep and wakes up the entire circuit every approx. 5 minutes for measurement.

2. An LDO voltage regulator that regulates the incoming battery voltage from a LiIon battery to 3.3V

3. A battery voltage sensor that sends the battery voltage to the ESP8266 ADC pin with a voltage divider so that the battery voltage can be monitored.

4. The ESP8266 with an SHT40 temperature and humidity sensor, on a small board island that is milled free so the board's heat doesn't reach it.

5. A small solar cell with a charging circuit, to keep the battery charged for as long as possible.

... and some additional mechanical and electronic components.

The ESP8266 was chosen as the microcontroller. It is versatile, very affordable, has more than enough functionality and information is easy to find.

If you think about it in detail, this project is not quite as trivial as it first appears. Some of the things to consider are:

* Runtime - How long does a single battery last?

  * As the battery-operated temperature sensors are to be distributed throughout a very large building, you want the individual sensors to run for as long as possible, so that you don't have to run around the building changing or charging batteries all the time. One option is the energy-saving mode ("DeepSleep") of the microcontroller. This would reduce the current draw during deep sleep to about 14µA. However, we want to achieve sleep current of less than 100nA! So, the normal Deep-Sleep will not do it.

* Update OTA(?)
	* It might be worth considering adding this capability. This would probably affect the runtime as well, because if we check for updates every time the circuit wakes up, it will cost runtime and energy. So, the question here is, how much runtime this would cost and is this really necessary?

* WiFi Connection Time
	* When the ESP8266 wakes up and has WiFi switched on, it draws about 70mA, which is a lot. So, all efforts need to be taken to reduce the connection time to be a short as possible.

* Power supply / battery
	* Li-Ion batteries are a good energy source for this type of project, especially the 18650 type. They are relatively inexpensive for their capacity. However, as these batteries are very sensitive to mishandling, it is important to take appropriate precautions.
		* How can you ensure that the LiIon battery will not be deep discharged?
		* How can I ensure that the LiIon battery cannot be overcharged?
		* How can I monitor the voltage of the power supply (of the LiIo battery) in order to replace or charge the battery in good time?
		* All batteries must be checked regularly for their capacity and possible health issues.

## Overview

<a href="https://raw.githubusercontent.com/ThomasStolt/LongTermEnvLogger/master/images/architecture.svg"><img src="images/architecture.svg" width="100%" alt="School deployment: sensors send one UDP datagram over WiFi to the LTL bridge, which answers OK and writes to InfluxDB; Grafana shows the data"></a>

Click the picture to open it on its own at full size (1200 × 898 px), where it can be zoomed.

This is the planned deployment at the school. Every sensor wakes about every 5 minutes, measures and sends one
UDP datagram (port 1885) to the bridge. The bridge answers `OK` at once, so the sensor cuts its own power after
about 1.3 s, and writes the measurement to InfluxDB, where Grafana shows it. There is no MQTT broker in this
setup. The bridge is the Go binary `ltl-bridge` (see [Bridge](#bridge-ltl-bridge)); it already runs at home. The
school still uses `bridge/ltl_udp_bridge.py`, which needs an MQTT broker before it sends the `OK`, until it migrates.

Below the system, one wake of a sensor is drawn to scale: about 300 s asleep and about 1.3 s awake. Detail A
enlarges the awake phase with its parallel steps (ESP8266, SHT40, WiFi). `images/architecture_wake.py` regenerates
that part of the drawing.

---

## Hardware V5 (`kicad_5.0/`)

![Board V5](<images/LTL Revision 5.0.png>)

| Top | Bottom (ground plane) |
|---|---|
| ![Top](<images/LTL Revision 5.0 - top.png>) | ![Bottom](<images/LTL Revision 5.0 - bottom.png>) |

- **Power:** 18650 cell in a Keystone 1042 holder with reverse-polarity protection (Q1) and a fuse. The TPL5111
  timer wakes the board about every 5 minutes; while asleep the board draws about 35 nA. The ESP's DONE signal
  switches everything off again.
- **Solar charging:** TI BQ25504 boost charger. It charges the cell up to 4.11 V and tracks the panel's best
  operating point (MPPT, 79 % of the open-circuit voltage). **Use a 2 V panel** (for example 2 V / 100 mA,
  50 × 50 mm) that stays below about 2.8 V with no load. A 5.5 V panel would never charge and would likely destroy
  the charger. The panel plugs into J3 (JST-PH 2.0): pin 1 (right) = +, pin 2 = GND.
- **Sensor:** SHT40 (temperature + humidity) on a small island that is milled free from the rest of the board,
  so heat from the battery and the ESP doesn't reach it. I2C on GPIO12 (SDA) / GPIO14 (SCL).
- **Battery monitor:** the voltage divider is only switched on while the ESP is awake (Q2/Q3). The firmware
  switches the board off below about 3.3 V.
- **Buttons** FLASH, WAKE and RESET on the top edge; UART header J4 for flashing.
- **Board:** 95 × 70 mm, 4 × M3 holes (85 × 60 mm), two layers with an unbroken ground plane on the bottom.
  All assembled parts are SMD, 0603 or larger.

### Ordering at JLCPCB

Everything is in `kicad_5.0/production/`:

| File | Use |
|---|---|
| `LTL_V5_Gerbers_JLCPCB.zip` | PCB order: 2 layers, 1.6 mm, ENIG surface finish |
| `BOM_JLCPCB.csv` | PCB Assembly, top side, "Economic": 27 lines, 50 parts, all with LCSC numbers |
| `CPL_JLCPCB.csv` | Placement. Rotations and positions are already converted to JLCPCB's footprints (U1, U2, U3 and Q1–Q3 differ from KiCad) |

Check pin 1 of the ICs and transistors in JLCPCB's placement preview before ordering. You solder two parts
yourself: the battery holder BT1 (Keystone 1042) and the UART socket J4.

---

## Hardware V6 and V6.S (`kicad_6.0/`, `kicad_6.S/`)

Same circuit and firmware as V5, same outline and mounting holes. What changed:

- **Sensor position (both boards):** the SHT40 island is still on the top edge, but no longer between the
  buttons: it sits right of the solar charger, and the three buttons form a group to its right, 4 mm away and
  9.5 mm apart. The board is meant to be mounted turned by 180°, so this edge points down: room air reaches the
  sensor from below, and the little heat of the electronics rises away from it.
- **UART socket J4 (both boards):** moved from the top edge to the left edge, upright and 7.5 mm in from the
  border, so it is easier to reach inside the housing. The pin names are printed next to it.
- **Silkscreen:** the frames around the circuit sections are gone.
- **V6.S, the student version:** the parts that are easy to solder by hand are through-hole, so a class can
  assemble them. Everything else is still fitted by JLCPCB.

| V6 (all SMD) | V6.S (student version) |
|---|---|
| ![Board V6](<images/LTL Revision 6.0.png>) | ![Board V6.S](<images/LTL Revision 6.S.png>) |

### V6.S: parts the students solder

| Part | Count | Position on the board | Notes |
|---|---|---|---|
| Resistor 10 kΩ, 0.25 W | 8 | resistor field, printed `10K` | R4, R5, R6, R8, R9, R10, R11, R18 |
| Resistor 1 kΩ, 0.25 W | 2 | resistor field, printed `1K` | R14, R15 |
| Push button 6 × 6 mm, 4 pins | 3 | top edge: Flash, Wake, Reset | any standard height |
| Capacitor 100 µF, 10 V or more, radial, 2.5 mm pitch, max. 6.3 mm diameter | 1 | below the resistor field | polarity: long leg into the hole marked `+` |
| JST-PH socket, 2 pins, straight (B2B-PH-K) | 1 | bottom right, `Solar` | pin 1 (right) = +, as on V5 |
| Socket strip 1 × 6, 2.54 mm | 1 | left edge (UART) | |

That is 42 solder joints per board. The battery holder BT1 needs a lot of heat and is better done by an adult.

- Holes are 1.0 mm with 2.2 mm pads for resistors and capacitor (0.9 mm for the solar socket, 1.1 mm for the
  buttons). Tracks of other signals keep extra distance from these pads.
- There is no copper pour on the top side around the student parts, and ground pins connect to the bottom plane
  through thin spokes, so a small iron gets them hot.
- **Protect the sensor:** put a strip of tape over the SHT40 on the top edge while soldering. Flux fumes shift
  its humidity reading. Do not clean the board with alcohol near it.
- Suggested order: resistors, solar socket, buttons, UART socket, capacitor (lowest parts first).
- Testing: program the board as usual. A bad joint normally shows as a board that will not start or flash. One
  exception: with a bad joint at R5 or R6 (power-off line) the board never switches off and sends measurements
  continuously instead of every 5 minutes.

### Ordering V6 / V6.S at JLCPCB

| Board | Folder | Gerbers | Assembly by JLCPCB |
|---|---|---|---|
| V6 | `kicad_6.0/production/` | `LTL_V6_Gerbers_JLCPCB.zip` | 27 lines, 50 parts (as V5) |
| V6.S | `kicad_6.S/production/` | `LTL_V6S_Gerbers_JLCPCB.zip` | 21 lines, 35 parts; the student parts are not in the list |

Same order settings as V5. Neither board has been manufactured yet.

**Housing:** the V5 housing in `case/` does not fit V6 or V6.S (sensor, buttons and UART socket are in new
places). A new housing will be designed around these boards.

**LoRa:** `kicad_6.L/` holds a draft of a LoRaWAN version (V6.L, RAK3172 module). It is on hold until V6 and V6.S
have been tested.

---

## Housing (`case/`)

![Housing exploded](<images/LTL V5 Case - exploded.png>)

![Housing parts](<images/LTL V5 Case - parts.png>)

Three printed parts, all printed flat without supports (PETG recommended; PLA softens in window sun):

| File | Part |
|---|---|
| `ltl_v5_base.stl` | Housing. Two ribs go through the board's island slots and wall off a separate sensor chamber with its own vents (in at the bottom, out through the lid) |
| `ltl_v5_lid.stl` | Lid with a window for the 50 × 50 mm solar panel and a pin hole to press WAKE |
| `ltl_v5_plate.stl` | Wall plate. The housing hangs on four studs; the wall screws are hidden behind it |

Hardware: 4 × M3×35 countersunk (lid → board → base, they also clamp the board), 1 × M3×12 (locks the housing
on the plate from below), 2 × 4 mm countersunk wood screws (e.g. 4 × 30) with 6 mm wall plugs for the plate
(holes 40 mm apart).

Assembly: screw the plate to the wall, put the board into the base, glue the panel into the lid and plug it into
J3, fit the lid with the four M3×35, hang the housing on the plate and slide it down 6 mm, then fit the M3×12.

The model is parametric: open `case/ltl_v5_case.scad` in OpenSCAD and set `panel_t` to your panel's thickness
(default 2.8 mm), then export, e.g. `openscad -D 'PART="lid"' -o ltl_v5_lid.stl ltl_v5_case.scad`.

---

## Programmer Tool

An interactive TUI (terminal user interface) that programs each sensor in two steps. Built with [Textual](https://textual.textualize.io/) for a comfortable dark-mode interface.

### Features

- Auto-detects USB serial ports (OTA/network ports filtered out) and pre-selects the right one
- Live hotplug detection — plug in the adapter and it appears immediately
- Parallel background compilation while you prepare the hardware
- Tests the WiFi credentials before flashing (the sensor learns its access point itself in the room)
- Two-column credentials panel — file list on the left, network config on the right; press `E` to edit
- Per-location sensor registry (`sensors_home.csv`, `sensors_school.csv`, …) — switches automatically with the selected credentials file
- Always-visible Serial Debug panel showing raw ESP output during setup-sketch read
- Adjustable baud rate selector and automatic retry loop on serial read timeout
- Full keyboard navigation — no mouse required
- Clean two-step workflow with progress feedback

### Prerequisites

- [arduino-cli](https://arduino.github.io/arduino-cli/) with the ESP8266 core installed:
  ```bash
  arduino-cli core install esp8266:esp8266
  ```
- Python 3.10+
  ```bash
  pip install -r tool/requirements.txt
  ```

### Credentials Setup

```bash
cp credentials.example.h credentials_Home.h
# Edit credentials_Home.h and fill in your SSID and password
```

You can have multiple credential files for different locations:
- `credentials_Home.h`
- `credentials_School.h`

These files are gitignored — never commit real credentials.

### Board Configuration

Edit `tool/arduino_config.py` if needed:
```python
BOARD_FQBN = "esp8266:esp8266:generic"  # change for your ESP8266 variant
```

Common FQBNs:
- `esp8266:esp8266:generic` — bare ESP-01/ESP-12 modules
- `esp8266:esp8266:nodemcuv2` — NodeMCU v2 / Lolin
- `esp8266:esp8266:d1_mini` — Wemos D1 Mini

### Running the Tool

Connect the ESP8266 via USB-TTL adapter, then:

```bash
cd tool && python3 ltl_programmer.py
```

**Keyboard shortcuts:**

| Key | Action |
|-----|--------|
| `F` | Start flash workflow |
| `R` | Refresh port list |
| `E` | Edit network config for selected credentials |
| `Q` | Quit |
| `Enter` | Confirm / Continue |

**Workflow:**

1. Select your USB-TTL adapter port (pre-selected automatically)
2. Select the credentials location (Home, School, …)
3. Press `F` to start — the tool guides you through:
   - Enter flash mode (FLASH + WAKE + RESET button sequence)
   - Setup sketch uploads and reads MAC address, SHT40 serial number + first reading, and nearby WiFi
   - WiFi credentials are tested (the sensor learns its access point itself on its first wake in the room)
   - Enter a room number (1–254)
   - Production firmware compiles and uploads with all values baked in
4. Sensor is recorded in `tool/sensors_<location>.csv` (one file per credentials location)

### Flash Mode (board V5)

The ESP8266 is only powered while the TPL5111 timer has the 3.3 V regulator switched on, so flash
mode needs the **WAKE** button (TPL5111 manual power-on). The three buttons sit in this order on the
board edge:

1. Press and hold **FLASH**
2. Tap **WAKE** (switches the power on; ignored if the ESP is already on)
3. Tap **RESET** (enters the bootloader in either case)
4. Release **FLASH**

The ROM bootloader and the setup sketch never assert DONE, so the power stays on for up to ~5 minutes
(the timer interval) — enough for uploading and reading the setup data. After uploading, tap **RESET**
to start the new firmware. In operation, **WAKE** triggers an immediate measurement.

The tool will prompt you at the right moment.

### Manual Flash Fallback

If arduino-cli is not available, you can flash manually using the Arduino IDE:

1. Flash `code/LTL_setup/LTL_setup.ino` and open Serial Monitor at 115200 baud
2. Note the MAC address and check the `SHT40:` line (serial number, °C, %RH)
3. Edit `code/LTL_sensor/LTL_sensor.ino` — replace the room number placeholder
4. Copy your `credentials_<location>.h` to `credentials.h` in the same folder
5. Flash `code/LTL_sensor/LTL_sensor.ino`

### Sensor Registry

`tool/sensors_<location>.csv` tracks all programmed sensors per location (gitignored). For example, `sensors_home.csv` and `sensors_school.csv` are created automatically when you first flash a sensor using that credentials file.

| Field | Description |
|---|---|
| timestamp | When the sensor was programmed |
| room_number | Room number (also last IP octet) |
| mac_address | ESP8266 MAC address |
| sensor_serial | SHT40 serial number (registries from older boards: their DS18B20 address, migrated automatically) |
| location | Credentials location used |
| ssid | WiFi network name |

### Battery Life Optimization

The production firmware (`code/LTL_sensor/LTL_sensor.ino`) keeps the ESP8266 awake as briefly as possible,
compared to the original firmware:

| Optimization | Saving |
|---|---|
| SHT40 measurement (8.3 ms) overlapped with WiFi connect | ~750ms |
| Fixed I2C sensor address (no bus scan) | ~10–30ms |
| Learned access point: after its first normal connect the sensor stores BSSID + channel in flash and connects to it directly (no channel scan); if that fails within 2 s it falls back to a normal connect and re-learns | ~2.7 s (measured on board V5: about 1.3 s awake instead of 4.0 s) |
| One UDP datagram to the bridge instead of a TCP + MQTT session and the 200 ms flush delay | ~0.2–0.4 s (estimate) |

The estimates are not measured yet. Every sensor reports its real awake time, see below.

### Bridge (`ltl-bridge`)

Sensors send one UDP datagram (port 1885) per wake:

```
room;temp;hum;adc;awake_ms;pinned;rssi;bssid;channel;fw
253;21.04;40.5;845;1290;1;-51;788A20D17751;1;5.1.0+ab12cd3
```

`ltl-bridge` (Go, `bridge/go/`) answers every valid datagram at once with `OK`, or `UPD` when the sensor should
update its firmware. It writes the measurement to InfluxDB 2 as
`ltl,room=253 temp=…,hum=…,volt=…i,awake=…i,pinned=…i,rssi=…i,bssid="…",channel=…i,fw="…"`.
Measurements wait in an on-disk spool (`/var/lib/ltl/spool`) until InfluxDB accepts them, so a slow or missing
database never keeps a sensor awake. There is no MQTT output.

Port 8266 serves the signed firmware (`/fw/ltl.bin`) and the admin API for the programmer tool
(`PUT /admin/release`, `PUT /admin/rollout`, token in `LTL_ADMIN_TOKEN`). Update events go to the measurement
`ltl_ota`. Rollout rules: see `docs/superpowers/specs/2026-12-16-ota-updates-design.md`.

Build and test on the Mac:

```bash
cd bridge/go && go test -race ./...
GOOS=linux GOARCH=arm64 CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o ltl-bridge-arm64 .   # 64-bit Pi OS
GOOS=linux GOARCH=arm GOARM=7 CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o ltl-bridge-armv7 .  # 32-bit
```

Install on the bridge host (once; `HOST` = e.g. `pi@raspi-053`):

```bash
scp bridge/go/ltl-bridge-arm64 HOST:/tmp/ltl-bridge
scp bridge/go/ltl-bridge.service HOST:/tmp/
ssh HOST 'id ltl >/dev/null 2>&1 || sudo useradd --system --no-create-home --shell /usr/sbin/nologin ltl
  sudo install -d -o ltl -g ltl /opt/ltl/fw /var/lib/ltl
  sudo install -m 755 /tmp/ltl-bridge /opt/ltl/ltl-bridge
  sudo install -m 644 /tmp/ltl-bridge.service /etc/systemd/system/ltl-bridge.service
  sudo systemctl daemon-reload'
```

Create `/etc/ltl/bridge.env` on the host (placeholders below; use the real values, never commit them).
`INFLUX_ORG` is required, the unit passes it to `-influx-org`:

```bash
sudo install -d /etc/ltl
sudo install -m 600 -o root -g root /dev/null /etc/ltl/bridge.env
sudo tee /etc/ltl/bridge.env >/dev/null <<'EOT'
INFLUX_TOKEN=<influxdb write token>
INFLUX_ORG=<influxdb org>
INFLUX_BUCKET=ltl
LTL_ADMIN_TOKEN=<output of: openssl rand -hex 24>
EOT
```

Copy `code/LTL_sensor/public.key` to `/opt/ltl/fw/public.key` to enable updates (it only has to be readable by
`ltl`, e.g. mode 644); without it the bridge only forwards data.

Cut-over from the Python bridge: `ltl-udp-bridge.service` holds UDP 1885 and keeps running until the cut-over. The
sensors must already run the 10-field firmware first, because the Go bridge rejects the old 9-field datagrams. Then:

```bash
sudo systemctl disable --now ltl-udp-bridge
sudo systemctl enable --now ltl-bridge
```

Rollback to the Python bridge:

```bash
sudo systemctl disable --now ltl-bridge
sudo systemctl enable --now ltl-udp-bridge
```

The Python bridge rejects the 10-field datagrams, so a rollback also needs every sensor on the 10-field firmware
(at least canary 253) reflashed with the old 9-field firmware; until then those sensors get no reply and their data is lost.

### Measuring the Wake Time

- **Software, all sensors, always:** the InfluxDB field `awake` (measurement `ltl`, tag `room`). It starts at the
  ESP's boot, so the ROM boot before it (tens of ms) is not included. `pinned` = 0 means the access point changed.
  Sensors send to the bridge host's IP (`mqtt_server` in `credentials.h`), UDP port 1885.
- **Oscilloscope, one board, everything:** no test points needed.
  - Channel 1 on the **+** pad of C8 (1206, top edge of the ESP area): the 3.3 V rail is on exactly as long as the sensor is awake.
  - Channel 2 on the ESP-12F's **pad 7 (GPIO13)** at the module edge: HIGH from "WiFi connected" until the bridge's OK.
  - Ground on any mounting-hole ring (H1–H6 are GND).
- Avoid serial prints for timing; at 115200 baud they add milliseconds themselves.
