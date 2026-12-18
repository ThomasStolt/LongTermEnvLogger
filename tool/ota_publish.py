#!/usr/bin/env python3
"""Build signed sensor firmware and hand it to a bridge for an over-the-air update.

    # the site image, for every sensor of that bridge (they keep their room number in flash):
    python3 tool/ota_publish.py --credentials credentials_<site>.h --host user@bridge-host --remote-dir ltl/fw
    # an image for single rooms only (test a new firmware on one sensor first; ahead of the site image):
    python3 tool/ota_publish.py ... --room 101

The image gets a new version (UTC build time) and is signed with the keys in code/LTL_sensor/; it is copied as
all.bin + all.version (or <room>.bin + <room>.version) into the bridge's fw directory. The bridge answers each
sensor's next datagram with "OK;UPDATE"; the sensor fetches and installs the image. Publishing the site image removes
the single-room images, so every sensor follows it again.
A room image has the room compiled in: a sensor that has no room in flash yet (firmware before 2026-12-18) stores it.
Test a new firmware on one sensor (home) before publishing it to a whole building: an image that cannot connect
can only be replaced with the programming cable.

--build-only DIR writes the image(s) to DIR instead (for a cable flash: --room N --debug adds UART output).
"""
import argparse
import shutil
import subprocess
import sys
import tempfile
from pathlib import Path

sys.path.insert(0, str(Path(__file__).resolve().parent))
from arduino_config import BOARD_FQBN  # noqa: E402
from ltl_programmer import PROJECT_ROOT, SENSOR_SKETCH, copy_signing_keys, firmware_version, substitute_template  # noqa: E402


def build(room: int, credentials: Path, version: str, out: Path, name: str, debug: bool = False) -> Path:
    """Compile the sensor sketch (room 0 = site image, room from flash); return the signed image out/<name>.bin."""
    with tempfile.TemporaryDirectory() as tmp:
        sketch = Path(tmp) / "LTL_sensor"
        build_dir = Path(tmp) / "build"
        sketch.mkdir()
        (sketch / "LTL_sensor.ino").write_text(substitute_template(SENSOR_SKETCH.read_text(), room, version))
        shutil.copy(credentials, sketch / "credentials.h")
        copy_signing_keys(sketch)
        cmd = ["arduino-cli", "compile", "--fqbn", BOARD_FQBN, "--build-path", str(build_dir), str(sketch)]
        if debug:
            cmd[2:2] = ["--build-property", "compiler.cpp.extra_flags=-DLTL_DEBUG=1"]
        res = subprocess.run(cmd, capture_output=True, text=True)
        if res.returncode != 0:
            sys.exit(f"{name}: compile failed\n{res.stdout}\n{res.stderr}")
        signed = build_dir / "LTL_sensor.ino.bin.signed"
        if not signed.is_file():
            sys.exit(f"{name}: no signed image; are private.key and public.key in {SENSOR_SKETCH.parent}?")
        out.mkdir(parents=True, exist_ok=True)
        image = out / f"{name}.bin"
        shutil.copy(signed, image)
        (out / f"{name}.version").write_text(version + "\n")
        return image


def main() -> None:
    ap = argparse.ArgumentParser(description=__doc__.splitlines()[0])
    ap.add_argument("--credentials", type=Path, required=True, help="e.g. credentials_home.h")
    ap.add_argument("--room", type=int, action="append", default=[], help="image for this room only (repeatable)")
    ap.add_argument("--host", help="ssh target of the bridge host, e.g. user@bridge-host")
    ap.add_argument("--remote-dir", default="ltl/fw", help="the bridge's fw directory on that host")
    ap.add_argument("--build-only", type=Path, help="write the image(s) here instead of publishing")
    ap.add_argument("--debug", action="store_true", help="UART debug output (cable builds only)")
    args = ap.parse_args()
    credentials = args.credentials if args.credentials.is_file() else PROJECT_ROOT / args.credentials
    version = firmware_version()
    with tempfile.TemporaryDirectory() as tmp:
        out = args.build_only or Path(tmp)
        images = [build(r, credentials, version, out, str(r), args.debug) for r in args.room] or \
                 [build(0, credentials, version, out, "all", args.debug)]
        for image in images:
            print(f"{image} ({image.stat().st_size} bytes), version {version}")
        if args.build_only:
            return
        if not args.host:
            sys.exit("--host is needed to publish (or use --build-only)")
        d = args.remote_dir
        subprocess.run(["ssh", args.host, f"mkdir -p {d}"], check=True)
        # images first, versions last: the bridge offers an update only once both are there
        subprocess.run(["scp", "-q", *images, f"{args.host}:{d}/"], check=True)
        subprocess.run(["scp", "-q", *[i.with_suffix(".version") for i in images], f"{args.host}:{d}/"], check=True)
        if not args.room:  # the site image replaces any single-room images
            subprocess.run(["ssh", args.host, f"rm -f {d}/[0-9]*.version {d}/[0-9]*.bin"], check=True)
        print(f"published to {args.host}:{d}; each sensor updates on its next wake")


if __name__ == "__main__":
    main()
