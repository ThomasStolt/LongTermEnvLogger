#!/usr/bin/env python3
"""UDP -> MQTT bridge for LongTermEnvLogger sensors.

Sensors send one datagram per wake instead of opening a TCP/MQTT session:
    room;temp;hum;adc;awake_ms;pinned;rssi      e.g.  101;21.43;45.2;712;380;1;-67
temp/hum are empty if the sensor read failed; rssi is missing from older firmware. The bridge publishes
    sensor/temp/101  sensor/hum/101  sensor/volt/101  sensor/awake/101  sensor/pinned/101  sensor/rssi/101
and answers "OK" so the sensor can cut its power.

Run on the MQTT broker host (the sensors send to mqtt_server from credentials.h):
    pip install paho-mqtt
    python3 ltl_udp_bridge.py [--broker localhost] [--mqtt-port 1883] [--udp-port 1885]
"""
import argparse
import socket

UDP_PORT = 1885  # must match udp_port in LTL_sensor.ino


def parse_datagram(data: bytes) -> list | None:
    """Return [(topic, payload), ...] or None if the datagram is malformed."""
    try:
        fields = data.decode("ascii").strip().split(";")
        if len(fields) == 6:      # firmware before RSSI reporting
            fields.append("")
        room, temp, hum, adc, awake, pinned, rssi = fields
        room_i = int(room)
        if not 1 <= room_i <= 254 or not 0 <= int(adc) <= 1023 or pinned not in ("0", "1"):
            return None
        if rssi and not -120 <= int(rssi) <= 0:
            return None
        int(awake)
        for v in (temp, hum):
            if v:
                float(v)
    except ValueError:  # also covers wrong field count and non-ASCII bytes
        return None
    values = {"temp": temp, "hum": hum, "volt": adc, "awake": awake, "pinned": pinned, "rssi": rssi}
    return [(f"sensor/{k}/{room_i:03d}", v) for k, v in values.items() if v]


def main() -> None:
    import paho.mqtt.client as mqtt
    from paho.mqtt.enums import CallbackAPIVersion

    ap = argparse.ArgumentParser(description=__doc__.splitlines()[0])
    ap.add_argument("--broker", default="localhost")
    ap.add_argument("--mqtt-port", type=int, default=1883)
    ap.add_argument("--udp-port", type=int, default=UDP_PORT)
    args = ap.parse_args()

    client = mqtt.Client(CallbackAPIVersion.VERSION2, client_id="ltl_udp_bridge")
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
            print(f"broker not reachable, dropped data from {addr[0]}", flush=True)


if __name__ == "__main__":
    main()
