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

First a short diagram for an overview:

![alt text](<https://github.com/ThomasStolt/LongTermEnvLogger/blob/master/images/PrincipleArchitecture.png>)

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
| Learned access point: after its first normal connect the sensor stores BSSID + channel in flash and connects to it directly (no channel scan); if that fails within 1 s it falls back to a normal connect and re-learns | ~0.5–1.5 s (estimate) |
| One UDP datagram to the bridge instead of a TCP + MQTT session and the 200 ms flush delay | ~0.2–0.4 s (estimate) |

The estimates are not measured yet. Every sensor reports its real awake time, see below.

### UDP → MQTT Bridge

Sensors don't talk MQTT any more. They send one UDP datagram (port 1885) to the host named in
`mqtt_server` in `credentials.h`, and `bridge/ltl_udp_bridge.py` on that host publishes it:

| Topic | Payload |
|---|---|
| `sensor/temp/<room>` | °C, 2 decimals (missing if the SHT40 read failed) |
| `sensor/hum/<room>` | %RH, 1 decimal (missing if the SHT40 read failed) |
| `sensor/volt/<room>` | battery ADC value (0–1023) |
| `sensor/awake/<room>` | ms from boot until the datagram was sent |
| `sensor/pinned/<room>` | 1 = learned AP worked, 0 = fell back to a normal connect |
| `sensor/rssi/<room>` | WiFi signal strength in dBm (e.g. −67); below about −80 the link gets unreliable |

The bridge answers `OK`; without it the sensor sends once more and then switches off anyway.

```bash
pip install paho-mqtt
python3 bridge/ltl_udp_bridge.py            # --broker localhost --mqtt-port 1883 --udp-port 1885
cd bridge && pytest                         # parser tests
```

To run it permanently, e.g. as a systemd service:

```ini
[Service]
ExecStart=/usr/bin/python3 /opt/ltl/ltl_udp_bridge.py
Restart=always
[Install]
WantedBy=multi-user.target
```

### Measuring the Wake Time

- **Software, all sensors, always:** `sensor/awake/<room>`. It starts at the ESP's boot, so the ROM boot
  before it (tens of ms) is not included. `sensor/pinned/<room>` = 0 means the access point changed.
- **Oscilloscope, one board, everything:** no test points needed.
  - Channel 1 on the **+** pad of C8 (1206, top edge of the ESP area): the 3.3 V rail is on exactly as long as the sensor is awake.
  - Channel 2 on the ESP-12F's **pad 7 (GPIO13)** at the module edge: HIGH from "WiFi connected" until the bridge's OK.
  - Ground on any mounting-hole ring (H1–H6 are GND).
- Avoid serial prints for timing; at 115200 baud they add milliseconds themselves.
