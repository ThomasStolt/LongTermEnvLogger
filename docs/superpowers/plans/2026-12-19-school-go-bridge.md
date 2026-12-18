# School on the Go Bridge Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** The school runs `ltl-bridge` (Go) like home: it speaks the deployed firmware's update protocol, writes
`ltl` into InfluxDB, and the school dashboards read `ltl`.

**Architecture:** Two small changes in `bridge/go` (reply `OK;UPDATE`, image at `/fw/<room>.bin` for the room's
own IP), `tool/ota_publish.py` switched from scp to the bridge's admin API, a one-time converter for the school's
`mqtt_consumer` history, then an operational cut-over (install, switch, history, dashboards, first update).

**Tech Stack:** Go (stdlib only), Python 3 (stdlib only for new code; pytest), arduino-cli, InfluxDB 2 HTTP API,
Grafana 13, systemd.

**Spec:** `docs/superpowers/specs/2026-12-19-school-go-bridge-design.md`

## Global Constraints

- No school details in any committed file: no school IPs or host names, InfluxDB org or bucket names,
  Grafana dashboard or datasource ids, SSID, access point vendor. School values live only in the gitignored
  `grafana/` folder and in Claude's memory. Run before every commit:
  `git diff --cached | grep '^+' | grep -i -E -f ~/.config/ltl/school-patterns.txt`
  must print nothing. That pattern file (school IPs, names, ids; one regex per line) lives outside the repo.
- Never print, log or commit a token. Claude never creates tokens and never types them anywhere; the user
  creates them and edits `/etc/ltl/bridge.env`. Shell commands read tokens from files (`$(cat file)`).
- All `sudo` commands are run by the user (Claude has no sudo on the school server). Claude prepares them.
- `$SCHOOL` below = the ssh target of the school server (`sensor@…`, from the school-server memory). `<org>` and
  `<bucket>` = the school's InfluxDB org and bucket (same source). Never write their values into the repo.
- The sensors' firmware is not changed, except by the first release through Go in Task 8, which needs the
  user's go-ahead at that moment.
- Go code: stdlib only (`bridge/go/go.mod` has no requirements). Run Go tests with `cd bridge/go && go test ./...`.
- Python tests: `cd tool && /opt/homebrew/bin/pytest -q`.
- Git: `git -c core.fileMode=false add <files>` (the working tree has mode-only changes that must not be
  committed). Commit locally after each task; push only when the user asks.
- No data is deleted by this plan. The history copy writes new `ltl` points and leaves `mqtt_consumer` as is.

## File Structure

| File | Change | Responsibility |
|---|---|---|
| `bridge/go/ota.go` | modify | `replyUpdate = "OK;UPDATE"` instead of `"UPD"` |
| `bridge/go/http.go` | modify | `/fw/<room>.bin`, only to the room's last IP; `/fw/ltl.bin` removed |
| `bridge/go/{ota,http,e2e}_test.go` | modify | new reply, new path |
| `bridge/go/datagram.go`, `code/LTL_sensor/LTL_sensor.ino` | modify | comments only |
| `tool/ota_publish.py` | rewrite | build site image, `PUT /admin/release`, `PUT /admin/rollout` |
| `tool/tests/test_ota_publish.py` | create | fake admin endpoint |
| `tool/mqtt_consumer_to_ltl.py` | create | one-time history converter (Flux CSV → `ltl` line protocol) |
| `tool/tests/test_mqtt_consumer_to_ltl.py` | create | converter tests |
| `README.md`, `CHANGELOG.md`, `CLAUDE.md` | modify | protocol, publishing, which bridge runs where |
| `grafana/home-dashboards.py` (gitignored) | modify | site-aware (home/school); never committed |

---

### Task 1: Go bridge answers `OK;UPDATE`

**Files:**
- Modify: `bridge/go/ota.go` (`Decide`, comments)
- Modify: `bridge/go/datagram.go:1` (package comment)
- Test: `bridge/go/e2e_test.go`, `bridge/go/ota_test.go`, `bridge/go/http_test.go`

**Interfaces:**
- Produces: `const replyUpdate = "OK;UPDATE"` in package `main`; `(*OTA).Decide` returns `"OK"` or `replyUpdate`.

- [ ] **Step 1: Pin the wire format in the end-to-end test**

In `bridge/go/e2e_test.go` replace

```go
	if got, err := send("253;21.04;40.5;845;1290;1;-51;788A20D17751;1;" + oldFW); got != "UPD" {
```

with

```go
	// the exact reply the deployed firmware installs on (anything else counts as a plain OK)
	if got, err := send("253;21.04;40.5;845;1290;1;-51;788A20D17751;1;" + oldFW); got != "OK;UPDATE" {
```

- [ ] **Step 2: Run it to see it fail**

Run: `cd bridge/go && go test -run TestBridgeEndToEnd ./...`
Expected: FAIL, `canary: UPD <nil>`

- [ ] **Step 3: Implement**

In `bridge/go/ota.go`, below the rollout constants, add:

```go
// replyUpdate tells the sensor to fetch /fw/<room>.bin. The firmware installs only on exactly this reply;
// any other reply is a plain acknowledgement to it.
const replyUpdate = "OK;UPDATE"
```

In `Decide`, replace both `return "UPD"` with `return replyUpdate` (the resend branch keeps its comment:
`// resend of the datagram that got the offer`). Change the doc comments that say `UPD`:
`// Decide returns "OK" or replyUpdate for a valid reading that came from ip.`,
`// OTA decides OK or replyUpdate per datagram. …`, `Pending bool // got replyUpdate, outcome not known yet`,
`silentLimit … // no datagram this long after an offer = failed`.

In `bridge/go/datagram.go` line 1: `// Command ltl-bridge receives LongTermEnvLogger datagrams over UDP, answers OK or OK;UPDATE at once,`

In the unit tests, use the constant: `sed -i '' 's/"UPD"/replyUpdate/g' bridge/go/ota_test.go bridge/go/http_test.go`
(run from the repo root; the e2e test keeps its literal from Step 1).

- [ ] **Step 4: Run all Go tests**

Run: `cd bridge/go && go vet ./... && go test -race ./...`
Expected: `ok  ltl-bridge`

- [ ] **Step 5: Commit**

```bash
git -c core.fileMode=false add bridge/go/ota.go bridge/go/datagram.go bridge/go/e2e_test.go bridge/go/ota_test.go bridge/go/http_test.go
git commit -m "feat(bridge/go): answer OK;UPDATE, the reply the deployed firmware installs on"
```

---

### Task 2: Go bridge serves `/fw/<room>.bin` to the room's own IP

**Files:**
- Modify: `bridge/go/http.go` (`Handler`, `serveFirmware`)
- Modify: `code/LTL_sensor/LTL_sensor.ino` (bridge comment near `udp_port`), `README.md` ("Bridges")
- Test: `bridge/go/http_test.go`

**Interfaces:**
- Consumes: `RoomState.IP` (set by `Decide` from the datagram's source address), `o.m.File`, `o.event`.
- Produces: `GET /fw/<room>.bin` (room = 1–3 digits) → the released image if the requester's IP equals that
  room's last IP and a release exists; 404 otherwise; 405 for methods other than GET/HEAD.

- [ ] **Step 1: Write the failing tests**

In `bridge/go/http_test.go`, `TestAdminReleaseRolloutAndDownload`: change `http.Get(srv.URL + "/fw/ltl.bin")`
to `http.Get(srv.URL + "/fw/253.bin")`.

Replace `TestDownloadBeforeAnyRelease` with:

```go
func TestDownloadBeforeAnyRelease(t *testing.T) {
	o := LoadOTA(t.TempDir(), nil, 772, nil)
	srv := httptest.NewServer(o.Handler(""))
	defer srv.Close()
	o.Decide(reading(253, "AA", oldFW), "127.0.0.1", time.Now()) // the room is known, but nothing is released
	resp, _ := http.Get(srv.URL + "/fw/253.bin")
	if resp.StatusCode != http.StatusNotFound {
		t.Fatal(resp.Status)
	}
	if code, _ := put(t, srv.URL+"/admin/rollout", "", []byte(`{"rooms":"all"}`)); code != http.StatusUnauthorized {
		t.Fatal("empty token must disable the admin API")
	}
}

func TestDownloadOnlyToTheRoomsOwnIP(t *testing.T) {
	o, _ := newTestOTA(t)
	srv := httptest.NewServer(o.Handler(""))
	defer srv.Close()
	get := func(path string) int {
		t.Helper()
		resp, err := http.Get(srv.URL + path)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		return resp.StatusCode
	}
	if got := get("/fw/253.bin"); got != http.StatusNotFound {
		t.Fatal("a room that never reported must get 404, got", got)
	}
	o.Decide(reading(253, "AA", oldFW), "127.0.0.1", t0) // the test client's address
	o.Decide(reading(101, "BB", oldFW), "10.0.0.101", t0)
	for path, want := range map[string]int{
		"/fw/253.bin":   http.StatusOK,       // own IP; a sensor may fetch without being in the rollout
		"/fw/101.bin":   http.StatusNotFound, // another room's IP
		"/fw/0253.bin":  http.StatusNotFound, // 4 digits
		"/fw/253.bin.x": http.StatusNotFound,
		"/fw/abc.bin":   http.StatusNotFound,
		"/fw/ltl.bin":   http.StatusNotFound, // the old path is gone
	} {
		if got := get(path); got != want {
			t.Errorf("%s: got %d, want %d", path, got, want)
		}
	}
}
```

- [ ] **Step 2: Run them to see them fail**

Run: `cd bridge/go && go test -run 'Download' ./...`
Expected: FAIL (`/fw/253.bin` is 404 everywhere and `/fw/ltl.bin` still 200 in the release test)

- [ ] **Step 3: Implement**

In `bridge/go/http.go`: register `mux.HandleFunc("/fw/", o.serveFirmware)` instead of `"/fw/ltl.bin"`, add
`"regexp"` and `"strconv"` to the imports, and replace `serveFirmware` with:

```go
var fwPath = regexp.MustCompile(`^/fw/([0-9]{1,3})\.bin$`)

// serveFirmware sends the released image as /fw/<room>.bin, the path the firmware fetches after OK;UPDATE,
// and only to the IP that room last reported from (so no other device can fetch it as that room).
func (o *OTA) serveFirmware(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		http.Error(w, "use GET", http.StatusMethodNotAllowed)
		return
	}
	ip, _, _ := net.SplitHostPort(r.RemoteAddr)
	file := ""
	o.mu.Lock()
	if m := fwPath.FindStringSubmatch(r.URL.Path); m != nil {
		room, _ := strconv.Atoi(m[1])
		if rs := o.st.Rooms[room]; rs != nil && rs.IP == ip {
			file = o.m.File
			if rs.Pending && file != "" {
				o.event(room, "started", o.m.Version, rs.Attempts, time.Now())
			}
		}
	}
	o.mu.Unlock()
	if file == "" {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Content-Type", "application/octet-stream")
	http.ServeFile(w, r, filepath.Join(o.Dir, file))
}
```

Change the `-http` flag help in `bridge/go/main.go` to `"HTTP address for /fw/<room>.bin and /admin/*"`.

- [ ] **Step 4: Run all Go tests**

Run: `cd bridge/go && go vet ./... && go test -race ./...`
Expected: `ok  ltl-bridge`

- [ ] **Step 5: Docs**

`code/LTL_sensor/LTL_sensor.ino`, the comment above `udp_port`, becomes:

```cpp
// Readings go as one UDP datagram to the bridge on the host named mqtt_server (bridge/go, or the older
// bridge/ltl_udp_bridge.py), which answers "OK" or "OK;UPDATE". No TCP/MQTT handshakes on the sensor.
```

`README.md`, section "Bridges":
- Replace the paragraph starting "`fw` is the firmware version (UTC build time). There are two bridges." with:
  "`fw` is the firmware version (UTC build time). Both bridges speak the same protocol: they answer `OK`, or
  `OK;UPDATE` when the sensor should fetch `/fw/<room>.bin` from port 8266. `ltl-bridge` (Go) is the bridge
  in use; `bridge/ltl_udp_bridge.py` stays for a rollback."
- In "Go bridge": "answers every valid datagram at once with `OK`, or `UPD` when the sensor should update its
  firmware" → "… with `OK`, or `OK;UPDATE` when the sensor should update its firmware"; "Port 8266 serves the
  signed firmware (`/fw/ltl.bin`)" → "Port 8266 serves the signed firmware (`/fw/<room>.bin`, only to the IP
  that room last reported from)".

- [ ] **Step 6: Commit**

```bash
git -c core.fileMode=false add bridge/go/http.go bridge/go/http_test.go bridge/go/main.go code/LTL_sensor/LTL_sensor.ino README.md
git commit -m "feat(bridge/go): serve the image as /fw/<room>.bin to the room's own IP"
```

---

### Task 3: `ota_publish.py` releases through the admin API

**Files:**
- Rewrite: `tool/ota_publish.py`
- Create: `tool/tests/test_ota_publish.py`
- Modify: `README.md` ("Over-the-air updates"), `CLAUDE.md` ("Static IP" paragraph: the OTA sentence)

**Interfaces:**
- Consumes: `build(room, credentials, version, out, name, debug) -> Path` (kept as is), `firmware_version()`,
  the bridge's `PUT /admin/release?version=<v>` (body = signed image) and `PUT /admin/rollout`
  (body `{"rooms": [..]}` or `{"rooms": "all"}`), both with `Authorization: Bearer <token>`.
- Produces: `admin(bridge: str, token: str, path: str, body: bytes) -> str`,
  `release(bridge: str, token: str, version: str, image: bytes) -> str`,
  `rollout(bridge: str, token: str, rooms: list[int] | str) -> str`. They return the bridge's answer and exit
  (`SystemExit`) with the bridge's message on an HTTP error, never with the token.

- [ ] **Step 1: Write the failing tests**

`tool/tests/test_ota_publish.py`:

```python
import sys
import threading
from http.server import BaseHTTPRequestHandler, HTTPServer
from pathlib import Path

import pytest

sys.path.insert(0, str(Path(__file__).parent.parent))
import ota_publish  # noqa: E402


@pytest.fixture
def bridge():
    """A fake admin API: records (path, Authorization, body); paths containing 'fail' get HTTP 400."""
    seen = []

    class Handler(BaseHTTPRequestHandler):
        def do_PUT(self):
            body = self.rfile.read(int(self.headers["Content-Length"]))
            seen.append((self.path, self.headers["Authorization"], body))
            self.send_response(400 if "fail" in self.path else 200)
            self.end_headers()
            self.wfile.write(b"answer\n")

        def log_message(self, *args):
            pass

    srv = HTTPServer(("127.0.0.1", 0), Handler)
    threading.Thread(target=srv.serve_forever, daemon=True).start()
    yield f"http://127.0.0.1:{srv.server_port}", seen
    srv.shutdown()


def test_release_then_canary_rollout(bridge):
    url, seen = bridge
    assert ota_publish.release(url, "s3cret", "261219-1200", b"img") == "answer\n"
    assert ota_publish.rollout(url, "s3cret", [247]) == "answer\n"
    assert seen == [("/admin/release?version=261219-1200", "Bearer s3cret", b"img"),
                    ("/admin/rollout", "Bearer s3cret", b'{"rooms": [247]}')]


def test_rollout_all_and_trailing_slash(bridge):
    url, seen = bridge
    ota_publish.rollout(url + "/", "t", "all")
    assert seen == [("/admin/rollout", "Bearer t", b'{"rooms": "all"}')]


def test_refusal_exits_with_the_answer_but_never_the_token(bridge):
    url, _ = bridge
    with pytest.raises(SystemExit) as e:
        ota_publish.release(url, "s3cret", "fail", b"img")
    assert "HTTP 400" in str(e.value) and "answer" in str(e.value) and "s3cret" not in str(e.value)


def test_unreachable_bridge_exits():
    with pytest.raises(SystemExit, match="not reachable"):
        ota_publish.rollout("http://127.0.0.1:9", "t", "all")
```

- [ ] **Step 2: Run them to see them fail**

Run: `cd tool && /opt/homebrew/bin/pytest -q tests/test_ota_publish.py`
Expected: FAIL, `AttributeError: module 'ota_publish' has no attribute 'release'`

- [ ] **Step 3: Implement**

Replace `tool/ota_publish.py` with (`build` is the current function, unchanged):

```python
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
```

- [ ] **Step 4: Run the tool tests**

Run: `cd tool && /opt/homebrew/bin/pytest -q`
Expected: all pass (the 30 existing plus 4 new)

Run: `python3 tool/ota_publish.py --rollout all` → exits with "--bridge and --admin-token-file are needed".
Run: `python3 tool/ota_publish.py --bridge http://x` → exits with "give --rooms N [N ...] … or --rollout all".

- [ ] **Step 5: Docs**

`README.md`: replace the section "### Over-the-air updates" up to (not including) "### Lost measurements on
enterprise WiFi" with:

````markdown
### Over-the-air updates

Sensors are updated over WiFi, the housing stays closed. `ltl-bridge` holds one release (signed image and
version) and a rollout: a list of canary rooms, or `all` (two waves: a random 10 %, then the rest). When a room
of the rollout reports another version, an RSSI better than −75 dBm and a battery ADC of at least 772
(`-update-min-adc`), the bridge answers `OK;UPDATE` (at most 5 sensors at once, 1 per access point). The sensor
fetches `/fw/<room>.bin`, checks the signature, installs it and restarts; the next datagram shows the new
version. After 3 attempts a room gets no more offers, and two failures within one wave halt the rollout
(`--rollout all` resumes it). Every step is logged in the InfluxDB measurement `ltl_ota`.

Images are signed: `code/LTL_sensor/public.key` is compiled into the firmware, and the sensor accepts only images
signed with the matching `code/LTL_sensor/private.key`. The private key is gitignored and must never be committed;
keep a backup outside the repository. Without it, sensors can only be updated with the programming cable. The
bridge checks the signature too, with its copy of `public.key`.

The room number is kept in the sensor's flash: the first cable flash stores it, so one site image fits every
sensor of a site. Build and release with (the admin token is `LTL_ADMIN_TOKEN` from the bridge's env file, kept
in a file with mode 600 outside the repository):

```bash
python3 tool/ota_publish.py --credentials credentials_<site>.h --bridge http://bridge-host:8266 \
    --admin-token-file ~/.config/ltl/<site>-admin.token --rooms 247        # build, release, canary room 247
python3 tool/ota_publish.py --bridge http://bridge-host:8266 \
    --admin-token-file ~/.config/ltl/<site>-admin.token --rollout all      # then every room
python3 tool/ota_publish.py --credentials credentials_<site>.h --room 247 --debug --build-only out/  # cable build with UART output
```

Test a new firmware on one sensor before rolling it out to a whole building: an image that cannot connect can
only be replaced with the programming cable. (The Python bridge, kept for a rollback, serves `fw/all.bin` or
`fw/<room>.bin` from its `--fw-dir` instead.)
````

`CLAUDE.md`, in the "Static IP" paragraph: `OTA: \`tool/ota_publish.py\`` becomes
`OTA: \`tool/ota_publish.py\` releases to the Go bridge's admin API (canary rooms, then all)`.

- [ ] **Step 6: Commit**

```bash
git -c core.fileMode=false add tool/ota_publish.py tool/tests/test_ota_publish.py README.md CLAUDE.md
git commit -m "feat(tool): ota_publish releases through the bridge's admin API (canary, then all)"
```

---

### Task 4: History converter `mqtt_consumer` → `ltl`

**Files:**
- Create: `tool/mqtt_consumer_to_ltl.py`
- Create: `tool/tests/test_mqtt_consumer_to_ltl.py`

**Interfaces:**
- Produces: `read_points(lines) -> Iterator[tuple[int, int, str, str]]` (ns, room, field, raw value),
  `to_ltl(points) -> list[str]` (line protocol, ns precision), CLI
  `python3 tool/mqtt_consumer_to_ltl.py export.csv[.gz] > history.lp`.

- [ ] **Step 1: Write the failing tests**

`tool/tests/test_mqtt_consumer_to_ltl.py`:

```python
import sys
from pathlib import Path

sys.path.insert(0, str(Path(__file__).parent.parent))
from mqtt_consumer_to_ltl import read_points, to_ltl  # noqa: E402

# Flux CSV as InfluxDB's /api/v2/query returns it: annotations, one header per table, blank line between tables.
EXPORT = """\
#group,false,false,true,true,false,false,true,true,true,true
#datatype,string,long,dateTime:RFC3339,dateTime:RFC3339,dateTime:RFC3339,double,string,string,string,string
#default,_result,,,,,,,,,
,result,table,_start,_stop,_time,_value,_field,_measurement,host,topic
,,0,1970-01-01T00:00:00Z,2026-12-19T00:00:00Z,2026-12-18T20:07:01.123456789Z,21.04,value,mqtt_consumer,srv,sensor/temp/247
,,0,1970-01-01T00:00:00Z,2026-12-19T00:00:00Z,2026-12-18T20:12:01Z,21.1,value,mqtt_consumer,srv,sensor/temp/247

#group,false,false,true,true,false,false,true,true,true,true
#datatype,string,long,dateTime:RFC3339,dateTime:RFC3339,dateTime:RFC3339,double,string,string,string,string
#default,_result,,,,,,,,,
,result,table,_start,_stop,_time,_value,_field,_measurement,host,topic
,,1,1970-01-01T00:00:00Z,2026-12-19T00:00:00Z,2026-12-18T20:07:01.2Z,845,value,mqtt_consumer,srv,sensor/volt/247
,,2,1970-01-01T00:00:00Z,2026-12-19T00:00:00Z,2026-12-18T20:07:05Z,-61,value,mqtt_consumer,srv,sensor/rssi/101
,,3,1970-01-01T00:00:00Z,2026-12-19T00:00:00Z,2026-12-18T20:07:05Z,1,value,mqtt_consumer,srv,other/thing/1
"""


def test_read_points_skips_annotations_headers_and_foreign_topics():
    assert list(read_points(EXPORT.splitlines())) == [
        (1797624421123456789, 247, "temp", "21.04"),
        (1797624721000000000, 247, "temp", "21.1"),
        (1797624421200000000, 247, "volt", "845"),
        (1797624425000000000, 101, "rssi", "-61"),
    ]


def test_fields_of_one_wake_become_one_point_at_the_earliest_time():
    assert to_ltl(read_points(EXPORT.splitlines())) == [
        "ltl,room=101 rssi=-61i 1797624425000000000",
        "ltl,room=247 temp=21.04,volt=845i 1797624421123456789",
        "ltl,room=247 temp=21.1 1797624721000000000",
    ]


def test_same_field_twice_starts_a_new_point():
    pts = [(1_000_000_000, 101, "temp", "20.0"), (1_500_000_000, 101, "temp", "20.5")]
    assert to_ltl(pts) == ["ltl,room=101 temp=20.0 1000000000", "ltl,room=101 temp=20.5 1500000000"]
```

- [ ] **Step 2: Run them to see them fail**

Run: `cd tool && /opt/homebrew/bin/pytest -q tests/test_mqtt_consumer_to_ltl.py`
Expected: FAIL, `ModuleNotFoundError: No module named 'mqtt_consumer_to_ltl'`

- [ ] **Step 3: Implement**

`tool/mqtt_consumer_to_ltl.py`:

```python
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
    """One ltl line per room and wake, sorted by room and time."""
    lines, start, room, fields = [], None, None, {}

    def emit():
        if fields:
            body = ",".join(f"{k}={_value(k, v)}" for k, v in sorted(fields.items()))
            lines.append(f"ltl,room={room} {body} {start}")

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
```

- [ ] **Step 4: Run the tool tests**

Run: `cd tool && /opt/homebrew/bin/pytest -q`
Expected: all pass

- [ ] **Step 5: Commit**

```bash
git -c core.fileMode=false add tool/mqtt_consumer_to_ltl.py tool/tests/test_mqtt_consumer_to_ltl.py
git commit -m "feat(tool): one-time converter from telegraf mqtt_consumer history to ltl"
```

---

### Task 5: Dry run on the Mac with the real binary and a real signed image

No code changes. Proves the bridge, the signing keys, `ota_publish.py` and the firmware's protocol fit together
before anything touches the school.

- [ ] **Step 1: Start the bridge in a scratch directory**

```bash
D=$(mktemp -d) && mkdir -p "$D/fw" && cp code/LTL_sensor/public.key "$D/fw/"
(umask 077; openssl rand -hex 16 > "$D/admin.token")
(cd bridge/go && go build -o "$D/ltl-bridge" .)
INFLUX_TOKEN=dry LTL_ADMIN_TOKEN="$(cat "$D/admin.token")" "$D/ltl-bridge" -udp 127.0.0.1:1885 -http 127.0.0.1:8266 \
  -fw-dir "$D/fw" -spool "$D/spool" -influx-url http://127.0.0.1:9 -influx-org dry -influx-bucket dry > "$D/bridge.log" 2>&1 &
echo "$D"
```

(run it in the background with the Bash tool's `run_in_background`; InfluxDB errors in the log are expected,
the points stay in the spool.)

- [ ] **Step 2: A fake sensor reports once, so the bridge knows room 1's IP**

```bash
python3 -c "
import socket; s = socket.socket(socket.AF_INET, socket.SOCK_DGRAM); s.settimeout(1)
s.sendto(b'1;21.00;40.0;845;1200;1;-50;AABBCCDDEEFF;1;260101-0000', ('127.0.0.1', 1885)); print(s.recvfrom(64)[0])"
```

Expected: `b'OK'` (no release yet)

- [ ] **Step 3: Release with the real tool, canary room 1**

```bash
python3 tool/ota_publish.py --credentials credentials_home.h --bridge http://127.0.0.1:8266 \
  --admin-token-file "$D/admin.token" --rooms 1
```

Expected: `built ltl.bin (…), version YYMMDD-HHMM`, `release … stored; …`, `rollout running for rooms [1]`

- [ ] **Step 4: Fake sensor gets OK;UPDATE, downloads, and the signature verifies**

```bash
python3 - "$D" <<'EOF'
import socket, sys, urllib.request, urllib.error
d = sys.argv[1]
s = socket.socket(socket.AF_INET, socket.SOCK_DGRAM); s.settimeout(1)
s.sendto(b"1;21.00;40.0;845;1200;1;-50;AABBCCDDEEFF;1;260101-0000", ("127.0.0.1", 1885))
print("reply:", s.recvfrom(64)[0])                                          # b'OK;UPDATE'
img = urllib.request.urlopen("http://127.0.0.1:8266/fw/1.bin").read()
open(f"{d}/body", "wb").write(img[:-260]); open(f"{d}/sig", "wb").write(img[-260:-4])
try:
    urllib.request.urlopen("http://127.0.0.1:8266/fw/2.bin")
except urllib.error.HTTPError as e:
    print("other room:", e.code)                                            # 404
EOF
openssl dgst -sha256 -verify code/LTL_sensor/public.key -signature "$D/sig" "$D/body"
```

Expected: `reply: b'OK;UPDATE'`, `other room: 404`, `Verified OK`

- [ ] **Step 5: The "updated" sensor reports the new version; stop the bridge**

Send the datagram of Step 2 again with the released version (`ls "$D/fw"` shows `ltl-<version>.bin.gz.signed`)
in the last field. Expected reply `b'OK'`; `$D/spool` contains `ltl_ota,room=1 event="succeeded"`. Then stop
the background bridge (TaskStop) and `rm -rf "$D"`.

---

### Task 6: Install `ltl-bridge` on the school server (user runs the sudo steps)

- [ ] **Step 1: Build for the school server (x86_64) and copy the files**

```bash
cd bridge/go && GOOS=linux GOARCH=amd64 CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o ltl-bridge-amd64 . && cd ../..
scp bridge/go/ltl-bridge-amd64 bridge/go/ltl-bridge.service code/LTL_sensor/public.key $SCHOOL:/tmp/
```

(`bridge/go/ltl-bridge-*` is gitignored.)

- [ ] **Step 2: The user creates the InfluxDB write token**

The user, in the school's InfluxDB UI (port 8086, via Tailscale): Load Data → API Tokens → Generate API Token
→ Custom API Token → Write access to the school's bucket only, description `ltl-bridge (write)`. Copy it for
Step 4; it is shown only once. Claude does not see or handle it.

- [ ] **Step 3: The user creates the admin token on the Mac**

```bash
mkdir -p ~/.config/ltl && (umask 077; openssl rand -hex 24 > ~/.config/ltl/school-admin.token)
```

- [ ] **Step 4: The user installs (Claude hands over these commands)**

```bash
ssh -t $SCHOOL
sudo useradd --system --no-create-home --shell /usr/sbin/nologin ltl
sudo install -d -o ltl -g ltl /opt/ltl/fw /var/lib/ltl
sudo install -m 755 /tmp/ltl-bridge-amd64 /opt/ltl/ltl-bridge
sudo install -m 644 -o ltl -g ltl /tmp/public.key /opt/ltl/fw/public.key
sudo install -m 644 /tmp/ltl-bridge.service /etc/systemd/system/ltl-bridge.service
sudo install -d /etc/ltl && sudo install -m 600 /dev/null /etc/ltl/bridge.env
sudoedit /etc/ltl/bridge.env
sudo systemctl daemon-reload
```

Content of `/etc/ltl/bridge.env` (the user pastes the values; `pbcopy < ~/.config/ltl/school-admin.token` on
the Mac puts the admin token on the clipboard):

```
INFLUX_TOKEN=<write token from Step 2>
INFLUX_ORG=<org>
INFLUX_BUCKET=<bucket>
LTL_ADMIN_TOKEN=<content of ~/.config/ltl/school-admin.token>
```

Do NOT start the service yet: the Python bridge still holds UDP 1885 and TCP 8266.

- [ ] **Step 5: Check the install (no secrets printed)**

```bash
ssh $SCHOOL 'ls -l /opt/ltl /opt/ltl/fw; systemctl is-enabled ltl-bridge; sudo -n true 2>/dev/null || echo "(no sudo for this user: fine)"; /opt/ltl/ltl-bridge -h 2>&1 | head -3'
```

Expected: binary 755, `public.key` present, `disabled`, the flag help.

---

### Task 7: Switch the school to `ltl-bridge`, copy the history, verify

- [ ] **Step 0: Every room already sends 10 fields (Claude, one wake cycle)**

The Go bridge does not answer datagrams with fewer fields, so a sensor on old firmware would go silent at the switch.

```bash
ssh $SCHOOL 'timeout 660 mosquitto_sub -t "sensor/fw/#" -v'
```

Expected: a line for every room (`sensor/fw/101 ...`, `sensor/fw/247 ...`). If a room is missing: do not switch.

- [ ] **Step 1: Stop the Python bridge (Claude)**

```bash
ssh $SCHOOL 'crontab -l > ~/ltl/crontab.bak-$(date -u +%F) && crontab -l | grep -v ltl_udp_bridge | crontab - && pkill -f "[l]tl_udp_bridge.py"; sleep 2; pgrep -fa "[l]tl_udp_bridge" || echo "python bridge stopped"; crontab -l'
```

(The `[l]` keeps `pkill` from matching the ssh shell's own command line.) Expected: `python bridge stopped`,
the crontab without the bridge line.

- [ ] **Step 2: Start the Go bridge (user)**

```bash
ssh -t $SCHOOL 'sudo systemctl enable --now ltl-bridge && sleep 2 && systemctl status ltl-bridge --no-pager -n 5'
```

Expected: `active (running)`, log line `ltl-bridge: UDP :1885, HTTP :8266, InfluxDB http://localhost:8086 bucket …`.

- [ ] **Step 3: Verify that every room arrives in `ltl` (Claude; wait up to 30 min, wakes get lost sometimes)**

```bash
ssh $SCHOOL 'curl -s -H "Authorization: Token $(cat ~/ltl/grafana-flux-read.token)" -H "Content-Type: application/vnd.flux" -H "Accept: application/csv" "http://localhost:8086/api/v2/query?org=<org>" --data "from(bucket: \"<bucket>\") |> range(start: -30m) |> filter(fn: (r) => r._measurement == \"ltl\" and r._field == \"temp\") |> keep(columns: [\"_time\", \"_value\", \"room\"])"'
```

Expected: rows for room 101 and room 247. If after 30 min a room is missing, or the user sees errors in
`journalctl -u ltl-bridge`: roll back (Step 6) and investigate.

- [ ] **Step 4: Back up and export the `mqtt_consumer` history (Claude)**

```bash
ssh $SCHOOL 'curl -s -H "Authorization: Token $(cat ~/ltl/grafana-flux-read.token)" -H "Content-Type: application/vnd.flux" -H "Accept: application/csv" "http://localhost:8086/api/v2/query?org=<org>" --data "from(bucket: \"<bucket>\") |> range(start: 0) |> filter(fn: (r) => r._measurement == \"mqtt_consumer\")" | gzip > ~/ltl/backup-mqtt-consumer-$(date -u +%F).csv.gz && ls -l ~/ltl/backup-mqtt-consumer-*'
scp $SCHOOL:'~/ltl/backup-mqtt-consumer-*.csv.gz' "$SCRATCH/"
```

(`$SCRATCH` = the session's scratchpad directory.) The file on the server is the backup; it stays there.

- [ ] **Step 5: Convert, check, upload; the user writes it**

```bash
python3 tool/mqtt_consumer_to_ltl.py "$SCRATCH"/backup-mqtt-consumer-*.csv.gz > "$SCRATCH/history-ltl.lp"
wc -l "$SCRATCH/history-ltl.lp"; head -3 "$SCRATCH/history-ltl.lp"; cut -d' ' -f1 "$SCRATCH/history-ltl.lp" | sort | uniq -c
scp "$SCRATCH/history-ltl.lp" $SCHOOL:ltl/
```

Expected: one line per arrived wake (about 12 per hour per room), only `ltl,room=101` and `ltl,room=247`, and
the newest timestamp before the switch in Step 2. Show the counts to the user, then the user runs:

```bash
ssh -t $SCHOOL 'sudo sh -c ". /etc/ltl/bridge.env && curl -sf -H \"Authorization: Token \$INFLUX_TOKEN\" \"http://localhost:8086/api/v2/write?org=\$INFLUX_ORG&bucket=\$INFLUX_BUCKET&precision=ns\" --data-binary @/home/sensor/ltl/history-ltl.lp && echo written"'
```

Expected: `written`. Check with the query from Step 3 and `range(start: 0)` plus `|> count()`: the number per room
is the converted lines plus the wakes since the switch. Before writing, compare the line count per room with the
number of wakes expected (about 12 per hour since the room's first point).

- [ ] **Step 6: Rollback (only if needed)**

User: `ssh -t $SCHOOL 'sudo systemctl disable --now ltl-bridge'`. Claude:
`ssh $SCHOOL 'crontab ~/ltl/crontab.bak-<date> && crontab -l'`; the cron line starts the Python bridge within a
minute. The `ltl` points written so far stay; the `mqtt_consumer` data was never touched.

---

### Task 8: School dashboards on `ltl`, first update through Go, docs

- [ ] **Step 1: Make `grafana/home-dashboards.py` site-aware (gitignored, never committed)**

Move the site values into a dict per site and choose one with `--site home|school`:
- home: the current values (host, token file, InfluxQL and Flux datasource, `ltl-zuhause-temp`,
  `ltl-zuhause-diag`, titles "Zuhause: …"), published through the API as today.
- school: the datasources from `grafana/school-battery-prognose.py`, the existing school dashboard uids and
  titles ("Schule: Temperatur und Batterie", "Schule: Sensor-Diagnose"). No API token exists for the school:
  write the dashboard JSON into a publish snippet (`grafana/school-dashboards.publish.js`, the same way
  `school-battery-prognose.py` writes `school-battery-prognose.publish.js`) that runs in the user's logged-in
  Grafana tab.
The queries (measurement `ltl`, tag `room`) are the same for both sites.

- [ ] **Step 2: Compare with the current school dashboards; the user decides every difference**

In the user's Grafana tab: `fetch('/api/dashboards/uid/<uid>')` for both school dashboards, save the JSON to the
scratchpad, and diff panel by panel against the generated JSON (titles, gridPos, units, thresholds, colours,
legends, links, the battery projection row). Show the differences to the user; adapt the generator per their
answers. The user tuned the school layouts by hand: nothing of theirs is overwritten without their OK.

- [ ] **Step 3: Publish and check (with the user's OK)**

Run the snippet in the Grafana tab. Check: both dashboards show rooms 101 and 247 from the first school day
(the copied history) up to now without a gap at the switch. The old versions stay in Grafana's version
history for a rollback.

- [ ] **Step 4: First update through Go (only with the user's go-ahead)**

```bash
/opt/homebrew/opt/python@3.14/bin/python3.14 tool/ota_publish.py --credentials credentials_school.h --bridge http://<school-server>:8266 \
  --admin-token-file ~/.config/ltl/school-admin.token --rooms 247
```

Watch `ltl_ota` (`offered`, `started`, `succeeded`) and the `fw` field of room 247 (Flux query as in Task 7
Step 3 with `r._measurement == "ltl_ota"`). If the room's RSSI is −75 dBm or worse or its battery ADC below
772, it is not offered: tell the user instead of changing the limits. After success and the user's OK:
`--rollout all`.

- [ ] **Step 5: Docs and commit**

- `README.md`, "Overview": replace "The school still uses `bridge/ltl_udp_bridge.py`, which needs an MQTT broker
  before it sends the `OK`, until it migrates." with "Home and school both run it."
- `CHANGELOG.md`, `[Unreleased]`:
  - Changed: "**`bridge/go`** — answers `OK;UPDATE` and serves `/fw/<room>.bin` (only to the room's own IP), the
    protocol of the deployed firmware; runs at the school instead of the Python bridge"
  - Changed: "**`tool/ota_publish.py`** — releases through the bridge's admin API (`--rooms` canary, then
    `--rollout all`) instead of copying image files"
  - Added: "**`tool/mqtt_consumer_to_ltl.py`** — one-time copy of telegraf's `mqtt_consumer` history into `ltl`"
- `CLAUDE.md`, Project Overview: the bridge bullet becomes
  "**Bridge** (`bridge/go`, `ltl-bridge`) — runs on the InfluxDB host, writes the sensors' datagrams to InfluxDB
  and serves firmware updates; `bridge/ltl_udp_bridge.py` (UDP → MQTT) is kept for a rollback".

```bash
git -c core.fileMode=false add README.md CHANGELOG.md CLAUDE.md
git diff --cached | grep '^+' | grep -i -E -f ~/.config/ltl/school-patterns.txt   # must print nothing
git commit -m "docs: the school runs ltl-bridge"
```

Ask the user before pushing.
