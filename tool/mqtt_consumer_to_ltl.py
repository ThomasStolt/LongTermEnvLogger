#!/usr/bin/env python3
"""Convert telegraf's mqtt_consumer points (a Flux CSV export) into ltl line protocol, once, for a bridge switch.

    python3 tool/mqtt_consumer_to_ltl.py export.csv.gz > history.lp

Input: the CSV of a Flux query (annotated or not) with the columns _time, _value and topic
(sensor/<field>/<room>). Telegraf stores every field of a datagram as its own point with its own receive time;
the points of one room within 2 s form one ltl point at the earliest of those times (wakes are minutes apart).
"""
import csv
import gzip
import sys
from datetime import datetime

INT_FIELDS = {"volt", "awake", "pinned", "rssi", "channel"}
FLOAT_FIELDS = {"temp", "hum"}
WINDOW_NS = 2_000_000_000


def parse_time(s: str) -> int:
    """RFC 3339 UTC time with 0-9 fractional digits -> ns since the epoch."""
    whole, _, frac = s.rstrip("Z").partition(".")
    seconds = int(datetime.fromisoformat(whole + "+00:00").timestamp())
    return seconds * 1_000_000_000 + int((frac + "000000000")[:9])


def read_points(lines):
    """(ns, room, field, value) per sensor/<field>/<room> row of a known field; annotation rows, blank lines
    and the header rows repeated per table are skipped."""
    header = None
    for row in csv.reader(line for line in lines if line.strip() and not line.startswith("#")):
        if "_time" in row:
            header = {name: i for i, name in enumerate(row)}
            continue
        topic = row[header["topic"]].split("/")
        if len(topic) == 3 and topic[0] == "sensor" and topic[1] in INT_FIELDS | FLOAT_FIELDS:
            yield parse_time(row[header["_time"]]), int(topic[2]), topic[1], row[header["_value"]]


def _value(field: str, raw: str) -> str:
    return f"{int(float(raw))}i" if field in INT_FIELDS else str(float(raw))


def to_ltl(points) -> list:
    """One ltl line per room and wake, sorted by room and time. The room tag is zero-padded to three digits,
    as the Go bridge writes it (bridge/go/datagram.go), so history and live points share one series."""
    lines, start, room, fields = [], None, None, {}

    def emit():
        if fields:
            body = ",".join(f"{k}={_value(k, v)}" for k, v in sorted(fields.items()))
            lines.append(f"ltl,room={room:03d} {body} {start}")

    for ns, r, field, raw in sorted(points, key=lambda p: (p[1], p[0])):
        if r != room or ns - start > WINDOW_NS or field in fields:
            emit()
            start, room, fields = ns, r, {}
        fields[field] = raw
    emit()
    return lines


def main() -> None:
    path = sys.argv[1]
    opener = gzip.open if path.endswith(".gz") else open
    with opener(path, "rt", newline="") as f:
        for line in to_ltl(read_points(f)):
            print(line)


if __name__ == "__main__":
    main()
