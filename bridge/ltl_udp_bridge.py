#!/usr/bin/env python3
"""UDP -> MQTT bridge for LongTermEnvLogger sensors.

Sensors send one datagram per wake instead of opening a TCP/MQTT session:
    room;temp;hum;adc;awake_ms;pinned;rssi;bssid;channel   e.g.  101;21.43;45.2;712;380;1;-67;F09FC2A1B2C3;6
temp/hum are empty if the sensor read failed; older firmware leaves out bssid;channel (and rssi).
pinned: 1 = quick reconnect to the learned AP, 0 = full connect, 2 = quick reconnect was weak, rescanned.
+10 (10, 11, 12): the static IP was missing after connecting and had to be set again.
The bridge publishes
    sensor/temp/101  sensor/hum/101  sensor/volt/101  sensor/awake/101  sensor/pinned/101  sensor/rssi/101
    sensor/bssid/101 (as F0:9F:C2:A1:B2:C3)  sensor/channel/101
and answers "OK" so the sensor can cut its power.

With --influx-url it also writes every datagram to InfluxDB 2 as one point (token in $INFLUX_TOKEN):
    ltl,room=101 temp=21.43,hum=45.2,volt=712i,awake=380i,pinned=1i,rssi=-67i,bssid="F0:9F:C2:A1:B2:C3",channel=6i

Run on the MQTT broker host (the sensors send to mqtt_server from credentials.h):
    pip install paho-mqtt
    python3 ltl_udp_bridge.py [--broker localhost] [--mqtt-port 1883] [--udp-port 1885]
                              [--influx-url http://localhost:8086 --influx-org ORG --influx-bucket ltl]
"""
from __future__ import annotations  # "list | None" on Python 3.9 (Raspberry Pi OS bullseye)

import argparse
import os
import socket
import urllib.parse
import urllib.request

UDP_PORT = 1885  # must match udp_port in LTL_sensor.ino


def parse_datagram(data: bytes) -> list | None:
    """Return [(topic, payload), ...] or None if the datagram is malformed."""
    try:
        fields = data.decode("ascii").strip().split(";")
        if len(fields) in (6, 7):  # firmware before RSSI / access point reporting
            fields += [""] * (9 - len(fields))
        room, temp, hum, adc, awake, pinned, rssi, bssid, channel = fields
        room_i = int(room)
        if not 1 <= room_i <= 254 or not 0 <= int(adc) <= 1023 or pinned not in ("0", "1", "2", "10", "11", "12"):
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
              "bssid": bssid, "channel": channel}
    return [(f"sensor/{k}/{room_i:03d}", v) for k, v in values.items() if v]


def line_protocol(messages: list) -> str:
    """InfluxDB line for the messages of one datagram; temp and hum are floats, bssid a string, the rest integers."""
    room = messages[0][0].rsplit("/", 1)[1]
    fields = ((topic.split("/")[1], value) for topic, value in messages)
    fmt = {"temp": "{}", "hum": "{}", "bssid": '"{}"'}
    return f"ltl,room={room} " + ",".join(f"{k}=" + fmt.get(k, "{}i").format(v) for k, v in fields)


def write_influx(url: str, org: str, bucket: str, token: str, line: str) -> None:
    query = urllib.parse.urlencode({"org": org, "bucket": bucket, "precision": "s"})
    req = urllib.request.Request(f"{url}/api/v2/write?{query}", data=line.encode(),
                                 headers={"Authorization": f"Token {token}"})
    try:
        urllib.request.urlopen(req, timeout=2).close()
    except OSError as exc:  # URLError and HTTPError included; the measurement still went out via MQTT
        print(f"InfluxDB write failed: {exc}", flush=True)


def main() -> None:
    import paho.mqtt.client as mqtt

    ap = argparse.ArgumentParser(description=__doc__.splitlines()[0])
    ap.add_argument("--broker", default="localhost")
    ap.add_argument("--mqtt-port", type=int, default=1883)
    ap.add_argument("--udp-port", type=int, default=UDP_PORT)
    ap.add_argument("--influx-url", help="e.g. http://localhost:8086; token from $INFLUX_TOKEN")
    ap.add_argument("--influx-org", default="")
    ap.add_argument("--influx-bucket", default="ltl")
    args = ap.parse_args()

    try:                  # paho-mqtt 2.x
        from paho.mqtt.enums import CallbackAPIVersion
        client = mqtt.Client(CallbackAPIVersion.VERSION2, client_id="ltl_udp_bridge")
    except ImportError:   # paho-mqtt 1.x (Debian bullseye)
        client = mqtt.Client(client_id="ltl_udp_bridge")
    client.connect_async(args.broker, args.mqtt_port)  # don't die if the broker starts later
    client.loop_start()  # background network thread, (re)connects automatically

    sock = socket.socket(socket.AF_INET, socket.SOCK_DGRAM)
    sock.bind(("0.0.0.0", args.udp_port))
    print(f"listening on UDP {args.udp_port}, publishing to {args.broker}:{args.mqtt_port}", flush=True)
    while True:
        data, addr = sock.recvfrom(256)
        messages = parse_datagram(data)
        if messages is None:
            print(f"ignored malformed datagram from {addr[0]}: {data[:64]!r}", flush=True)
            continue
        results = [client.publish(topic, payload) for topic, payload in messages]
        if all(r.rc == mqtt.MQTT_ERR_SUCCESS for r in results):
            sock.sendto(b"OK", addr)  # no OK -> the sensor sends once more
        else:
            print(f"broker not reachable, no MQTT for data from {addr[0]}", flush=True)
        if args.influx_url:   # after the OK, so a slow database never keeps a sensor awake
            write_influx(args.influx_url, args.influx_org, args.influx_bucket, os.environ.get("INFLUX_TOKEN", ""),
                         line_protocol(messages))


if __name__ == "__main__":
    main()
