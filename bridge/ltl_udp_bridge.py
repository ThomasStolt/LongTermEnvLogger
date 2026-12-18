#!/usr/bin/env python3
"""UDP -> MQTT bridge for LongTermEnvLogger sensors.

Sensors send one datagram per wake instead of opening a TCP/MQTT session:
    room;temp;hum;adc;awake_ms;pinned;rssi;bssid;channel;fw   e.g.  101;21.43;45.2;712;380;1;-67;F09FC2A1B2C3;6;261218-1405
temp/hum are empty if the sensor read failed; older firmware leaves out fw, bssid;channel (and rssi).
pinned: 1 = quick reconnect to the learned AP, 0 = full connect, 2 = quick reconnect was weak, rescanned.
+10 (10, 11, 12): the static IP was missing after connecting and had to be set again.
+20: no OK within 1.5 s; the reply came only after the sensor announced its address (gratuitous ARP).
The bridge publishes
    sensor/temp/101  sensor/hum/101  sensor/volt/101  sensor/awake/101  sensor/pinned/101  sensor/rssi/101
    sensor/bssid/101 (as F0:9F:C2:A1:B2:C3)  sensor/channel/101  sensor/fw/101
and answers "OK" so the sensor can cut its power.

Updates over the air: put a signed image and its version into the fw directory (tool/ota_publish.py does this),
    fw/all.bin  fw/all.version      the site image, for every room (the room number is in the sensor's flash)
    fw/101.bin  fw/101.version      optional, only for room 101 and ahead of all.bin (test a new firmware first)
and the bridge answers "OK;UPDATE" as long as the version a sensor reports differs. The sensor then fetches
http://<bridge>:8266/fw/101.bin, which the bridge serves only to the room's own address (192.168.x.101): the image
holds the WiFi password. The sensor installs only images signed with the key in code/LTL_sensor/public.key.

With --influx-url it also writes every datagram to InfluxDB 2 as one point (token in $INFLUX_TOKEN):
    ltl,room=101 temp=21.43,hum=45.2,volt=712i,awake=380i,pinned=1i,rssi=-67i,bssid="F0:9F:C2:A1:B2:C3",channel=6i

Run on the MQTT broker host (the sensors send to mqtt_server from credentials.h):
    pip install paho-mqtt
    python3 ltl_udp_bridge.py [--broker localhost] [--mqtt-port 1883] [--udp-port 1885]
                              [--influx-url http://localhost:8086 --influx-org ORG --influx-bucket ltl]
                              [--fw-dir DIR (default: fw next to this script)] [--ota-port 8266]
"""
from __future__ import annotations  # "list | None" on Python 3.9 (Raspberry Pi OS bullseye)

import argparse
import os
import re
import socket
import threading
import time
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
from pathlib import Path
import urllib.parse
import urllib.request

UDP_PORT = 1885  # must match udp_port in LTL_sensor.ino
OTA_PORT = 8266  # must match ota_port in LTL_sensor.ino


def log(msg: str) -> None:
    """One line in the log (stdout), with UTC time like the InfluxDB data."""
    print(time.strftime("%Y-%m-%d %H:%M:%SZ", time.gmtime()), msg, flush=True)


def parse_datagram(data: bytes) -> list | None:
    """Return [(topic, payload), ...] or None if the datagram is malformed."""
    try:
        fields = data.decode("ascii").strip().split(";")
        if len(fields) in (6, 7, 9):  # firmware before RSSI / access point reporting / OTA
            fields += [""] * (10 - len(fields))
        room, temp, hum, adc, awake, pinned, rssi, bssid, channel, fw = fields
        if fw and not re.fullmatch(r"[\w.-]{1,20}", fw):
            return None
        room_i = int(room)
        if not 1 <= room_i <= 254 or not 0 <= int(adc) <= 1023 or pinned not in {str(a + b) for a in (0, 10, 20, 30) for b in (0, 1, 2)}:
            return None
        if rssi and not -120 <= int(rssi) <= 0:
            return None
        if bssid or channel:
            if len(bssid) != 12 or not 1 <= int(channel) <= 14:
                return None
            bssid = ":".join(bssid[i:i + 2] for i in range(0, 12, 2)).upper()
            int(bssid.replace(":", ""), 16)
        int(awake)
        for v in (temp, hum):
            if v:
                float(v)
    except ValueError:  # also covers wrong field count and non-ASCII bytes
        return None
    values = {"temp": temp, "hum": hum, "volt": adc, "awake": awake, "pinned": pinned, "rssi": rssi,
              "bssid": bssid, "channel": channel, "fw": fw}
    return [(f"sensor/{k}/{room_i:03d}", v) for k, v in values.items() if v]


def line_protocol(messages: list) -> str:
    """InfluxDB line for the messages of one datagram; temp and hum are floats, bssid a string, the rest integers."""
    room = messages[0][0].rsplit("/", 1)[1]
    fields = ((topic.split("/")[1], value) for topic, value in messages)
    fmt = {"temp": "{}", "hum": "{}", "bssid": '"{}"', "fw": '"{}"'}
    return f"ltl,room={room} " + ",".join(f"{k}=" + fmt.get(k, "{}i").format(v) for k, v in fields)


def write_influx(url: str, org: str, bucket: str, token: str, line: str) -> None:
    query = urllib.parse.urlencode({"org": org, "bucket": bucket, "precision": "s"})
    req = urllib.request.Request(f"{url}/api/v2/write?{query}", data=line.encode(),
                                 headers={"Authorization": f"Token {token}"})
    try:
        urllib.request.urlopen(req, timeout=2).close()
    except OSError as exc:  # URLError and HTTPError included; the measurement still went out via MQTT
        log(f"InfluxDB write failed: {exc}")


def image_for(room: int, fw_dir: Path) -> tuple:
    """(image, version) for a room: its own fw/<room>.* if present, else the site image fw/all.*; (None, None)."""
    for name in (str(room), "all"):
        try:
            version = (fw_dir / f"{name}.version").read_text().strip()
        except OSError:
            continue
        if (fw_dir / f"{name}.bin").is_file():
            return fw_dir / f"{name}.bin", version
    return None, None


def reply(messages: list, fw_dir: Path) -> bytes:
    """OK;UPDATE when an image for this room waits and the sensor reports a different version, else OK.
    Firmware without a version field never gets the update: it could not install it."""
    values = {topic.split("/")[1]: v for topic, v in messages}
    image, want = image_for(int(messages[0][0].rsplit("/", 1)[1]), fw_dir)
    return b"OK;UPDATE" if image and "fw" in values and values["fw"] != want else b"OK"


def serve_images(fw_dir: Path, port: int) -> None:
    """Serve /fw/<room>.bin (the room's image, see image_for) over HTTP, only to the address ending in that room."""
    class Handler(BaseHTTPRequestHandler):
        def do_GET(self):
            m = re.fullmatch(r"/fw/(\d{1,3})\.bin", self.path)
            path = image_for(int(m[1]), fw_dir)[0] if m else None
            if not path or self.client_address[0].rsplit(".", 1)[1] != str(int(m[1])):
                self.send_error(404)
                return
            data = path.read_bytes()
            self.send_response(200)
            self.send_header("Content-Type", "application/octet-stream")
            self.send_header("Content-Length", str(len(data)))
            self.end_headers()
            self.wfile.write(data)
            log(f"update image {path.name} sent to {self.client_address[0]}")

        def log_message(self, *args):  # only the line above, not every request
            pass

    server = ThreadingHTTPServer(("0.0.0.0", port), Handler)
    threading.Thread(target=server.serve_forever, daemon=True).start()


def main() -> None:
    import paho.mqtt.client as mqtt

    ap = argparse.ArgumentParser(description=__doc__.splitlines()[0])
    ap.add_argument("--broker", default="localhost")
    ap.add_argument("--mqtt-port", type=int, default=1883)
    ap.add_argument("--udp-port", type=int, default=UDP_PORT)
    ap.add_argument("--influx-url", help="e.g. http://localhost:8086; token from $INFLUX_TOKEN")
    ap.add_argument("--influx-org", default="")
    ap.add_argument("--influx-bucket", default="ltl")
    ap.add_argument("--fw-dir", type=Path, default=Path(__file__).resolve().parent / "fw")
    ap.add_argument("--ota-port", type=int, default=OTA_PORT)
    args = ap.parse_args()
    serve_images(args.fw_dir, args.ota_port)

    try:                  # paho-mqtt 2.x
        from paho.mqtt.enums import CallbackAPIVersion
        client = mqtt.Client(CallbackAPIVersion.VERSION2, client_id="ltl_udp_bridge")
    except ImportError:   # paho-mqtt 1.x (Debian bullseye)
        client = mqtt.Client(client_id="ltl_udp_bridge")
    client.connect_async(args.broker, args.mqtt_port)  # don't die if the broker starts later
    client.loop_start()  # background network thread, (re)connects automatically

    sock = socket.socket(socket.AF_INET, socket.SOCK_DGRAM)
    sock.bind(("0.0.0.0", args.udp_port))
    log(f"listening on UDP {args.udp_port}, publishing to {args.broker}:{args.mqtt_port}")
    while True:
        data, addr = sock.recvfrom(256)
        messages = parse_datagram(data)
        if messages is None:
            log(f"ignored malformed datagram from {addr[0]}: {data[:64]!r}")
            continue
        results = [client.publish(topic, payload) for topic, payload in messages]
        if all(r.rc == mqtt.MQTT_ERR_SUCCESS for r in results):
            sock.sendto(reply(messages, args.fw_dir), addr)  # no OK -> the sensor sends once more
        else:
            log(f"broker not reachable, no MQTT for data from {addr[0]}")
        if args.influx_url:   # after the OK, so a slow database never keeps a sensor awake
            write_influx(args.influx_url, args.influx_org, args.influx_bucket, os.environ.get("INFLUX_TOKEN", ""),
                         line_protocol(messages))


if __name__ == "__main__":
    main()
