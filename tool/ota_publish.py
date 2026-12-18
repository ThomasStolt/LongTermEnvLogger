#!/usr/bin/env python3
"""Build signed sensor firmware and release it to an ltl-bridge for an over-the-air update.

    # build the site image, upload it, update the canary room(s) first:
    python3 tool/ota_publish.py --credentials credentials_<site>.h --bridge http://bridge-host:8266 \\
        --admin-token-file ~/.config/ltl/<site>-admin.token --rooms 247
    # once the canary reports the new version: every room, in two waves
    python3 tool/ota_publish.py --bridge http://bridge-host:8266 --admin-token-file ~/.config/ltl/<site>-admin.token \\
        --rollout all
    # cable build with UART output (room compiled in, for a board without a room in flash):
    python3 tool/ota_publish.py --credentials credentials_<site>.h --room 247 --debug --build-only out/

The image is the site image (room 0: every sensor uses the room in its flash), versioned with the UTC build
time and signed with the keys in code/LTL_sensor/. The bridge verifies the signature, stores the release and
offers it (reply OK;UPDATE) to the rooms of the rollout. The admin token is LTL_ADMIN_TOKEN from the bridge's
env file, kept in a file outside the repository (mode 600); it is never printed.
Test a new firmware on one sensor before rolling it out: an image that cannot connect can only be replaced
with the programming cable.
"""
import argparse
import json
import shutil
import subprocess
import sys
import tempfile
import urllib.error
import urllib.parse
import urllib.request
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


def admin(bridge: str, token: str, path: str, body: bytes) -> str:
    """PUT body to the bridge's admin API; return its answer, exit with it on an error (never with the token)."""
    req = urllib.request.Request(bridge.rstrip("/") + path, data=body, method="PUT",
                                 headers={"Authorization": f"Bearer {token}"})
    try:
        with urllib.request.urlopen(req, timeout=60) as resp:
            return resp.read().decode()
    except urllib.error.HTTPError as e:
        sys.exit(f"{path.split('?')[0]}: HTTP {e.code}: {e.read().decode().strip()}")
    except urllib.error.URLError as e:
        sys.exit(f"bridge not reachable: {e.reason}")


def release(bridge: str, token: str, version: str, image: bytes) -> str:
    """Upload a signed image; no sensor gets it before a rollout names its room."""
    return admin(bridge, token, "/admin/release?version=" + urllib.parse.quote(version, safe=""), image)


def rollout(bridge: str, token: str, rooms) -> str:
    """rooms: a list of canary rooms, or "all" (also resumes a halted rollout)."""
    return admin(bridge, token, "/admin/rollout", json.dumps({"rooms": rooms}).encode())


def main() -> None:
    ap = argparse.ArgumentParser(description=__doc__.splitlines()[0])
    ap.add_argument("--credentials", type=Path, help="e.g. credentials_home.h (needed to build)")
    ap.add_argument("--bridge", help="the bridge's HTTP address, e.g. http://bridge-host:8266")
    ap.add_argument("--admin-token-file", type=Path, help="file holding the bridge's LTL_ADMIN_TOKEN")
    ap.add_argument("--rooms", type=int, nargs="+", help="build, release, and update these rooms first")
    ap.add_argument("--rollout", choices=["all"], help="update every room with the current release (no build)")
    ap.add_argument("--build-only", type=Path, help="write the image to this directory instead of releasing it")
    ap.add_argument("--room", type=int, default=0, help="with --build-only: compile this room in (cable flash)")
    ap.add_argument("--debug", action="store_true", help="UART debug output (cable builds only)")
    args = ap.parse_args()
    credentials = None
    if args.credentials:
        credentials = args.credentials if args.credentials.is_file() else PROJECT_ROOT / args.credentials
    version = firmware_version()

    if args.build_only:
        if not credentials:
            sys.exit("--credentials is needed to build")
        image = build(args.room, credentials, version, args.build_only, str(args.room or "ltl"), args.debug)
        print(f"{image} ({image.stat().st_size} bytes), version {version}")
        return
    if bool(args.rooms) == bool(args.rollout):
        sys.exit("give --rooms N [N ...] (new release for these rooms) or --rollout all")
    if not (args.bridge and args.admin_token_file):
        sys.exit("--bridge and --admin-token-file are needed")
    token = args.admin_token_file.expanduser().read_text().strip()
    if args.rollout:
        print(rollout(args.bridge, token, "all"), end="")
        return
    if not credentials:
        sys.exit("--credentials is needed to build")
    with tempfile.TemporaryDirectory() as tmp:
        image = build(0, credentials, version, Path(tmp), "ltl")
        print(f"built {image.name} ({image.stat().st_size} bytes), version {version}")
        print(release(args.bridge, token, version, image.read_bytes()), end="")
    print(rollout(args.bridge, token, args.rooms), end="")


if __name__ == "__main__":
    main()
