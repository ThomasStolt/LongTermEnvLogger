# OTA Part 1: Go Bridge (`ltl-bridge`) Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Replace `bridge/ltl_udp_bridge.py` with a single Go binary `ltl-bridge` that answers every valid datagram at once with `OK` or `UPD`, spools measurements to InfluxDB, serves the signed firmware image and runs the staged OTA rollout.

**Architecture:** One `package main` under `bridge/go/`, Go standard library only. The UDP loop parses a datagram, asks the OTA logic for `OK`/`UPD`, replies, then appends the InfluxDB line to an on-disk spool. A worker flushes the spool to InfluxDB every 10 s. One HTTP server on port 8266 serves `/fw/ltl.bin` and the token-protected `/admin/release` and `/admin/rollout`. Rollout state lives in `manifest.json` and `state.json` next to the images.

**Tech Stack:** Go 1.21 (installed on the Mac: `go version go1.21.0 darwin/arm64`), standard library only, systemd, InfluxDB 2 HTTP API.

**Spec:** `docs/superpowers/specs/2026-12-16-ota-updates-design.md` (sections 1, 4, 6 and *Migration*). Read it before starting.

**Part of:** OTA work, in this order: firmware (part 2), **Go bridge (this plan)**, programmer tool and release script (part 3). This plan can be built and tested without the other parts. Only Task 10 (home cut-over) waits for the new firmware on sensor 253.

**Working copy:** the user has uncommitted changes in `~/dev/LongTermEnvLogger` (README, CHANGELOG, .gitignore, file modes). Execute this plan in a separate worktree from `origin/master` (superpowers:using-git-worktrees) and never touch the main checkout.

## Global Constraints

Copied from the spec. Every task implicitly includes these.

- Datagram, 10 fields, version required: `room;temp;hum;adc;awake_ms;pinned;rssi;bssid;channel;fw`, e.g. `253;21.04;40.5;845;1290;1;-51;788A20D17751;1;5.1.0+ab12cd3`
- Rooms 1–9999. `fw` = `FW_VERSION`, max. 20 characters. No backward compatibility with 6/7/9-field datagrams.
- Replies compared exactly by the sensor: `OK` or `UPD`. Invalid datagram → no reply.
- UDP port 1885. HTTP port 8266. Download URL `http://<bridge>:8266/fw/ltl.bin`.
- **MQTT is removed completely**: no MQTT client, no topics.
- Valid datagram → reply **immediately**; measurement goes to the on-disk spool `/var/lib/ltl/spool` (line protocol), written to InfluxDB via `POST /api/v2/write`, token from `INFLUX_TOKEN`; failed writes retried every 10 s; spool capped at 100 MB, oldest lines dropped first with a log line.
- InfluxDB point: `ltl,room=…` with `temp`, `hum`, `volt`, `awake`, `pinned`, `rssi`, `bssid`, `channel`, plus text field `fw`.
- Measurement `ltl_ota`, tag `room`, fields `event` (`offered`, `started`, `succeeded`, `failed`, `rejected`, `halted`), `version`, `attempt`.
- `/opt/ltl/fw/`: `manifest.json` `{"version": "5.2.0+cd34ef5", "file": "ltl-5.2.0+cd34ef5.bin.gz.signed", "rooms": [253] | "all"}`, the image file, `state.json` (per room: attempts, last offer, wave; rollout status running/halted).
- `GET /fw/ltl.bin` serves the manifest's file. `PUT /admin/release` uploads an image, verified with `public.key` (SHA-256, RSA PKCS#1 v1.5, image ‖ signature ‖ length trailer as written by `signing.py`); unsigned or foreign images refused with a clear error to the tool, the log and `ltl_ota` (`event="rejected"`). `PUT /admin/rollout` sets `rooms` and resumes a halted rollout.
- Update slots: 5 concurrent per site; 1–2 per access point (BSSID); released when the sensor reports the target version or after 60 s; only for RSSI better than −75 dBm and battery above ~3.7 V; at most 3 attempts per room.
- Staged rollout: `rooms: [canary]` first; "all" = random 10 % of the remaining rooms, then the rest once the first wave reported the new version. Two failures within a wave (old version reported again after an attempt, or no datagram for 15 min after `UPD`) halt all `UPD` replies until resumed.
- Binary `ltl-bridge`, cross-compiled `GOOS=linux GOARCH=arm64` (or `arm`), one systemd unit `ltl-bridge.service`.
- The Python bridge stays in service until the Go bridge replaces it.

### Signature format (checked against the installed core)

`~/Library/Arduino15/packages/esp8266/hardware/esp8266/3.1.2/tools/signing.py`, `sign_and_write()`:
`out = data ‖ $(openssl dgst -sha256 -sign private.key) ‖ struct.pack("<L", len(signature))`, i.e. RSA PKCS#1 v1.5
over SHA-256 of the whole data, then the signature length as uint32 little-endian (256 for RSA-2048).
`cores/esp8266/Updater.cpp` reads the length from the last 4 bytes. CLI: `signing.py --mode sign --privatekey <key> --bin <in> --out <out>`.
Go equivalent: `rsa.VerifyPKCS1v15(pub, crypto.SHA256, sha256(data), sig)`. Task 3 cross-checks this against the real `signing.py`.

### Decisions taken in this plan

The spec leaves these open. Each choice is the simplest one; keep them consistent across tasks.

1. **Admin API on port 8266**, same server as `/fw/ltl.bin`. Auth header `Authorization: Bearer <token>`, token from env `LTL_ADMIN_TOKEN` (in `/etc/ltl/bridge.env`). Empty token = admin API disabled.
2. **`PUT /admin/release?version=<fw>`**, body = the signed `.bin.gz.signed` image (max. 2 MB). The version must be URL-encoded (`+` → `%2B`), otherwise it arrives as a space and is refused. A new release resets attempts, pending offers and waves and sets `rooms` to `[]`. No room gets it before `PUT /admin/rollout`.
3. **`PUT /admin/rollout`**, body `{"rooms":[253]}` or `{"rooms":"all"}`. The same call resumes a halted rollout. Sending `"all"` while `"all"` is already active keeps the existing waves (resume, not restart).
4. **Per-access-point limit = 1** (spec: 1–2), constant `slotsPerAP`.
5. **Battery threshold:** flag `-update-min-adc`, default `772`. That is 3.7 V × 10k/49k × 1023 / 1.0 V with today's divider. It needs calibrating per *Open points*; it's a flag, not a constant, because the hardware varies.
6. **RSSI:** offered only if `rssi > -75`.
7. **Failure:** the room reports the old version more than 60 s after `UPD`, or sends no datagram for 15 min after `UPD`. Within 60 s, a resent datagram gets `UPD` again (the sensor resends every 100 ms until it gets a reply).
8. **Waves:**
   - They only cover rooms the bridge has already seen (`state.json`).
   - Wave 1 = 10 % of the rooms not on target and with attempts left, rounded up (`(n+9)/10`).
   - Wave 2 starts when every wave-1 room is on target or out of attempts.
   - Rooms first seen while `"all"` is active belong to wave 2.
   - The failure counter resets on a new wave and on resume. The canary counts as a wave.
9. **Spool:**
   - One file, `/var/lib/ltl/spool`.
   - Every line carries its own timestamp (`precision=s`, receive time). Duplicates from sensor resends overwrite each other in InfluxDB.
   - Flushed every 10 s in chunks of ≤ 1 MB.
   - An InfluxDB `400`/`422` drops the chunk with a log line, because bad lines never become good. Every other error keeps the chunk.
10. **InfluxDB layout as today:**
    - room tag zero-padded `%03d` (`room=007`, `room=253`), so existing dashboards keep working
    - `bssid` with colons
    - `fw` as a string field, allowed characters `[0-9A-Za-z.+-]`, 1–20 characters
11. **Required fields:** exactly 10 fields. `rssi`, `bssid`, `channel` and `fw` are required. `temp`/`hum` may be empty (failed SHT40 read). `NaN`/`Inf` are rejected (InfluxDB can't store them).
12. **`started` event:** written when the IP of a room with a pending `UPD` fetches `/fw/ltl.bin`.
13. **Host setup:**
    - system user `ltl` owns `/opt/ltl/fw` and `/var/lib/ltl`
    - InfluxDB org and bucket come from `/etc/ltl/bridge.env` (`INFLUX_ORG`, `INFLUX_BUCKET`), so one unit file fits home and school
14. **Without `public.key`:** if `/opt/ltl/fw/public.key` is missing, the bridge runs as a pure data bridge. It never sends `UPD` and refuses releases.
15. **Home cut-over together with the reflash of sensor 253:** the Python bridge rejects 10-field datagrams and the Go bridge rejects 9-field ones. Before that, a smoke test runs on UDP 1886 / HTTP 8267 (Task 9).
16. **Not in this plan:** the Grafana "LTL Firmware" dashboard and alerts (spec section 6). This plan only writes the data they need.
17. **Python bridge removal:** `bridge/ltl_udp_bridge.py` and its test are removed only after the school runs `ltl-bridge` (Task 11).

---

## File Structure

| File | Responsibility |
|---|---|
| `bridge/go/go.mod` | Module `ltl-bridge`, `go 1.21` |
| `bridge/go/datagram.go` | `Reading`, `ParseDatagram()`, `Reading.LineProtocol()` |
| `bridge/go/spool.go` | `Spool` (append, flush, trim), `InfluxWriter()`, `replaceFile()` |
| `bridge/go/sign.go` | `LoadPublicKey()`, `VerifyImage()` |
| `bridge/go/ota.go` | Manifest/state, `OTA.Decide()`, `Release()`, `SetRollout()`, `Tick()`, slots, waves, `ltl_ota` events |
| `bridge/go/http.go` | `OTA.Handler()`: `/fw/ltl.bin`, `/admin/release`, `/admin/rollout` |
| `bridge/go/main.go` | Flags, wiring, `serveUDP()` |
| `bridge/go/*_test.go` | One test file per source file, plus `e2e_test.go` |
| `bridge/go/ltl-bridge.service` | systemd unit |
| `.gitignore` | Built binaries |
| `README.md` | Bridge section rewritten |

---

### Task 1: Module, datagram parser and InfluxDB line

**Files:**
- Create: `bridge/go/go.mod`, `bridge/go/datagram.go`
- Test: `bridge/go/datagram_test.go`

**Interfaces:**
- Produces: `type Reading struct { Room int; Temp, Hum string; ADC, Awake, Pinned, RSSI int; BSSID string; Channel int; FW string }`, `func ParseDatagram(b []byte) (Reading, error)`, `func (r Reading) LineProtocol(t time.Time) string`, `var fwRe *regexp.Regexp` (valid `fw` strings, reused for release versions)

- [ ] **Step 1: Create the module**

`bridge/go/go.mod`:

```
module ltl-bridge

go 1.21
```

- [ ] **Step 2: Write the failing tests**

`bridge/go/datagram_test.go` (ported from `bridge/test_ltl_udp_bridge.py`, adapted to 10 fields):

```go
package main

import (
	"testing"
	"time"
)

func TestParseFullDatagram(t *testing.T) {
	r, err := ParseDatagram([]byte("253;21.04;40.5;845;1290;1;-51;788a20d17751;1;5.1.0+ab12cd3\n"))
	if err != nil {
		t.Fatal(err)
	}
	want := Reading{Room: 253, Temp: "21.04", Hum: "40.5", ADC: 845, Awake: 1290, Pinned: 1, RSSI: -51,
		BSSID: "78:8A:20:D1:77:51", Channel: 1, FW: "5.1.0+ab12cd3"}
	if r != want {
		t.Fatalf("got %+v", r)
	}
}

func TestSensorReadFailedKeepsTempAndHumEmpty(t *testing.T) {
	r, err := ParseDatagram([]byte("7;;;690;1200;0;-60;F09FC2A1B2C3;6;5.1.0"))
	if err != nil || r.Temp != "" || r.Hum != "" {
		t.Fatalf("%+v %v", r, err)
	}
}

func TestPinnedIPRepairedAccepted(t *testing.T) {
	if _, err := ParseDatagram([]byte("101;21.4;45.2;712;380;11;-67;F09FC2A1B2C3;6;5.1.0")); err != nil {
		t.Fatal(err)
	}
}

func TestMalformedDatagramsRejected(t *testing.T) {
	for _, bad := range []string{
		"",
		"101;21.4;45.2;712;380;1;-67;F09FC2A1B2C3;6",                       // 9 fields: old firmware
		"0;21.4;45.2;712;380;1;-67;F09FC2A1B2C3;6;5.1.0",                   // room 0
		"10000;21.4;45.2;712;380;1;-67;F09FC2A1B2C3;6;5.1.0",               // room > 9999
		"101;x;45.2;712;380;1;-67;F09FC2A1B2C3;6;5.1.0",                    // temp not a number
		"101;NaN;45.2;712;380;1;-67;F09FC2A1B2C3;6;5.1.0",                  // InfluxDB cannot store NaN
		"101;21.4;45.2;2000;380;1;-67;F09FC2A1B2C3;6;5.1.0",                // adc > 1023
		"101;21.4;45.2;712;380;3;-67;F09FC2A1B2C3;6;5.1.0",                 // pinned 3
		"101;21.4;45.2;712;380;1;9;F09FC2A1B2C3;6;5.1.0",                   // rssi > 0
		"101;21.4;45.2;712;380;1;-67;F09FC2A1B2;6;5.1.0",                   // bssid too short
		"101;21.4;45.2;712;380;1;-67;F09FC2A1B2XX;6;5.1.0",                 // bssid not hex
		"101;21.4;45.2;712;380;1;-67;F09FC2A1B2C3;0;5.1.0",                 // channel 0
		"101;21.4;45.2;712;380;1;-67;F09FC2A1B2C3;6;",                      // fw missing
		"101;21.4;45.2;712;380;1;-67;F09FC2A1B2C3;6;5.1.0 beta",            // space in fw
		"101;21.4;45.2;712;380;1;-67;F09FC2A1B2C3;6;123456789012345678901", // fw > 20 characters
		"\xff\xfe",
	} {
		if _, err := ParseDatagram([]byte(bad)); err == nil {
			t.Errorf("accepted %q", bad)
		}
	}
}

func TestLineProtocol(t *testing.T) {
	r, _ := ParseDatagram([]byte("253;21.04;40.5;845;1290;1;-51;788A20D17751;1;5.1.0+ab12cd3"))
	want := `ltl,room=253 temp=21.04,hum=40.5,volt=845i,awake=1290i,pinned=1i,rssi=-51i,bssid="78:8A:20:D1:77:51",channel=1i,fw="5.1.0+ab12cd3" 1765900000`
	if got := r.LineProtocol(time.Unix(1765900000, 0)); got != want {
		t.Fatalf("\n got %s\nwant %s", got, want)
	}
	r, _ = ParseDatagram([]byte("7;;;690;1200;0;-60;F09FC2A1B2C3;6;5.1.0"))
	want = `ltl,room=007 volt=690i,awake=1200i,pinned=0i,rssi=-60i,bssid="F0:9F:C2:A1:B2:C3",channel=6i,fw="5.1.0" 1`
	if got := r.LineProtocol(time.Unix(1, 0)); got != want {
		t.Fatalf("\n got %s\nwant %s", got, want)
	}
}
```

- [ ] **Step 3: Run the tests to verify they fail**

Run: `cd bridge/go && go test ./...`
Expected: FAIL with `undefined: ParseDatagram` / `undefined: Reading`

- [ ] **Step 4: Write the implementation**

`bridge/go/datagram.go`:

```go
// Command ltl-bridge receives LongTermEnvLogger datagrams over UDP, answers OK or UPD at once,
// spools the measurements to InfluxDB and serves signed firmware updates.
package main

import (
	"fmt"
	"math"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// Reading is one validated sensor datagram.
type Reading struct {
	Room    int
	Temp    string // "" if the SHT40 read failed
	Hum     string
	ADC     int
	Awake   int
	Pinned  int
	RSSI    int
	BSSID   string // "F0:9F:C2:A1:B2:C3"
	Channel int
	FW      string
}

var fwRe = regexp.MustCompile(`^[0-9A-Za-z.+-]{1,20}$`)

// ParseDatagram validates room;temp;hum;adc;awake_ms;pinned;rssi;bssid;channel;fw.
func ParseDatagram(b []byte) (Reading, error) {
	f := strings.Split(strings.TrimSpace(string(b)), ";")
	if len(f) != 10 {
		return Reading{}, fmt.Errorf("want 10 fields, got %d", len(f))
	}
	var err error
	num := func(s string, lo, hi int) int {
		v, e := strconv.Atoi(s)
		if err == nil && (e != nil || v < lo || v > hi) {
			err = fmt.Errorf("bad value %q", s)
		}
		return v
	}
	r := Reading{Room: num(f[0], 1, 9999), ADC: num(f[3], 0, 1023), Awake: num(f[4], 0, 600000),
		Pinned: num(f[5], 0, 12), RSSI: num(f[6], -120, 0), Channel: num(f[8], 1, 14), Temp: f[1], Hum: f[2]}
	if err != nil {
		return Reading{}, err
	}
	switch r.Pinned {
	case 0, 1, 2, 10, 11, 12:
	default:
		return Reading{}, fmt.Errorf("bad pinned %d", r.Pinned)
	}
	for _, v := range []string{r.Temp, r.Hum} {
		if v == "" {
			continue
		}
		if x, e := strconv.ParseFloat(v, 64); e != nil || math.IsNaN(x) || math.IsInf(x, 0) {
			return Reading{}, fmt.Errorf("bad number %q", v)
		}
	}
	if _, e := strconv.ParseUint(f[7], 16, 64); len(f[7]) != 12 || e != nil {
		return Reading{}, fmt.Errorf("bad bssid %q", f[7])
	}
	u := strings.ToUpper(f[7])
	r.BSSID = strings.Join([]string{u[0:2], u[2:4], u[4:6], u[6:8], u[8:10], u[10:12]}, ":")
	if !fwRe.MatchString(f[9]) {
		return Reading{}, fmt.Errorf("bad fw %q", f[9])
	}
	r.FW = f[9]
	return r, nil
}

// LineProtocol is the InfluxDB line for r, received at t (precision s).
func (r Reading) LineProtocol(t time.Time) string {
	var b strings.Builder
	fmt.Fprintf(&b, "ltl,room=%03d ", r.Room)
	if r.Temp != "" {
		fmt.Fprintf(&b, "temp=%s,", r.Temp)
	}
	if r.Hum != "" {
		fmt.Fprintf(&b, "hum=%s,", r.Hum)
	}
	fmt.Fprintf(&b, `volt=%di,awake=%di,pinned=%di,rssi=%di,bssid="%s",channel=%di,fw="%s" %d`,
		r.ADC, r.Awake, r.Pinned, r.RSSI, r.BSSID, r.Channel, r.FW, t.Unix())
	return b.String()
}
```

- [ ] **Step 5: Run the tests to verify they pass**

Run: `cd bridge/go && go vet ./... && go test ./...`
Expected: `ok  ltl-bridge`

- [ ] **Step 6: Commit**

```bash
git add bridge/go/go.mod bridge/go/datagram.go bridge/go/datagram_test.go
git commit -m "feat(bridge): Go datagram parser for the 10-field format with fw version"
```

---

### Task 2: On-disk spool and InfluxDB writer

**Files:**
- Create: `bridge/go/spool.go`
- Test: `bridge/go/spool_test.go`

**Interfaces:**
- Produces: `type Spool struct { Path string; Max int64 }` with `func (s *Spool) Append(line string) error` and `func (s *Spool) Flush(write func([]byte) error) error`; `func InfluxWriter(base, org, bucket, token string) func([]byte) error`; `func replaceFile(path string, b []byte) error` (atomic write, reused by Task 4)

- [ ] **Step 1: Write the failing tests**

`bridge/go/spool_test.go`:

```go
package main

import (
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
)

func TestSpoolKeepsLinesUntilInfluxAccepts(t *testing.T) {
	s := &Spool{Path: filepath.Join(t.TempDir(), "spool"), Max: 1 << 20}
	for _, l := range []string{"a 1", "b 2"} {
		if err := s.Append(l); err != nil {
			t.Fatal(err)
		}
	}
	down := errors.New("down")
	if err := s.Flush(func([]byte) error { return down }); err != down {
		t.Fatalf("want the write error, got %v", err)
	}
	var got []byte
	if err := s.Flush(func(b []byte) error { got = append(got, b...); return nil }); err != nil {
		t.Fatal(err)
	}
	if string(got) != "a 1\nb 2\n" {
		t.Fatalf("%q", got)
	}
	if b, _ := os.ReadFile(s.Path); len(b) != 0 {
		t.Fatalf("spool not emptied: %q", b)
	}
}

func TestSpoolDropsOldestBeyondMax(t *testing.T) {
	s := &Spool{Path: filepath.Join(t.TempDir(), "spool"), Max: 10}
	for _, l := range []string{"old 1", "mid 2", "new 3"} {
		if err := s.Append(l); err != nil {
			t.Fatal(err)
		}
	}
	var got []byte
	if err := s.Flush(func(b []byte) error { got = append(got, b...); return nil }); err != nil {
		t.Fatal(err)
	}
	if string(got) != "new 3\n" {
		t.Fatalf("%q", got)
	}
}

func TestFlushOnEmptySpool(t *testing.T) {
	s := &Spool{Path: filepath.Join(t.TempDir(), "spool"), Max: 10}
	if err := s.Flush(func([]byte) error { t.Fatal("nothing to write"); return nil }); err != nil {
		t.Fatal(err)
	}
}

func TestInfluxWriter(t *testing.T) {
	var gotQuery, gotAuth, gotBody string
	status := http.StatusNoContent
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotQuery, gotAuth = r.URL.RawQuery, r.Header.Get("Authorization")
		b, _ := io.ReadAll(r.Body)
		gotBody = string(b)
		w.WriteHeader(status)
	}))
	defer srv.Close()
	write := InfluxWriter(srv.URL, "iobroker", "iobroker/autogen", "tok")
	if err := write([]byte("x 1\n")); err != nil {
		t.Fatal(err)
	}
	if gotAuth != "Token tok" || gotBody != "x 1\n" || gotQuery != "bucket=iobroker%2Fautogen&org=iobroker&precision=s" {
		t.Fatal(gotQuery, gotAuth, gotBody)
	}
	status = http.StatusServiceUnavailable
	if err := write([]byte("x 1\n")); err == nil {
		t.Fatal("503 must keep the lines in the spool")
	}
	status = http.StatusBadRequest
	if err := write([]byte("x 1\n")); err != nil {
		t.Fatal("400 drops the lines, they never become valid")
	}
}
```

- [ ] **Step 2: Run the tests to verify they fail**

Run: `cd bridge/go && go test ./...`
Expected: FAIL with `undefined: Spool` / `undefined: InfluxWriter`

- [ ] **Step 3: Write the implementation**

`bridge/go/spool.go`:

```go
package main

import (
	"bytes"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/url"
	"os"
	"sync"
	"time"
)

// Spool keeps line-protocol lines on disk until InfluxDB has accepted them.
// The UDP loop only appends, so a slow or missing InfluxDB never delays an OK.
type Spool struct {
	mu   sync.Mutex
	Path string
	Max  int64 // bytes; beyond this the oldest lines are dropped
}

const flushChunk = 1 << 20 // at most 1 MB per InfluxDB write

func (s *Spool) Append(line string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	f, err := os.OpenFile(s.Path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
	if err != nil {
		return err
	}
	_, err = f.WriteString(line + "\n")
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	return err
}

// Flush sends the spooled lines with write, oldest first, and removes what was accepted.
// On a write error the lines stay for the next call.
func (s *Spool) Flush(write func([]byte) error) error {
	for {
		s.mu.Lock()
		data, err := os.ReadFile(s.Path)
		if err == nil && int64(len(data)) > s.Max {
			data, err = s.trimLocked(data)
		}
		s.mu.Unlock()
		if os.IsNotExist(err) || (err == nil && len(data) == 0) {
			return nil
		}
		if err != nil {
			return err
		}
		n := len(data)
		if n > flushChunk {
			if n = bytes.LastIndexByte(data[:flushChunk], '\n') + 1; n == 0 {
				n = len(data) // ponytail: a single line > 1 MB cannot come from a 512-byte datagram
			}
		}
		if err := write(data[:n]); err != nil {
			return err
		}
		s.mu.Lock()
		cur, err := os.ReadFile(s.Path) // lines appended meanwhile stay behind the sent ones
		if err == nil {
			err = replaceFile(s.Path, cur[n:])
		}
		s.mu.Unlock()
		if err != nil {
			return err
		}
	}
}

// trimLocked keeps the newest lines that fit into Max.
func (s *Spool) trimLocked(data []byte) ([]byte, error) {
	cut := len(data) - int(s.Max)
	var keep []byte
	if i := bytes.IndexByte(data[cut:], '\n'); i >= 0 {
		keep = data[cut+i+1:]
	}
	log.Printf("spool over %d bytes: dropped the oldest %d lines", s.Max, bytes.Count(data[:len(data)-len(keep)], []byte("\n")))
	return keep, replaceFile(s.Path, keep)
}

// replaceFile writes b to path atomically.
func replaceFile(path string, b []byte) error {
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, b, 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

// InfluxWriter returns a write function for InfluxDB 2 (/api/v2/write, precision s).
func InfluxWriter(base, org, bucket, token string) func([]byte) error {
	endpoint := base + "/api/v2/write?" + url.Values{"org": {org}, "bucket": {bucket}, "precision": {"s"}}.Encode()
	client := &http.Client{Timeout: 10 * time.Second}
	return func(body []byte) error {
		req, err := http.NewRequest(http.MethodPost, endpoint, bytes.NewReader(body))
		if err != nil {
			return err
		}
		req.Header.Set("Authorization", "Token "+token)
		resp, err := client.Do(req)
		if err != nil {
			return err
		}
		defer resp.Body.Close()
		msg, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
		switch {
		case resp.StatusCode/100 == 2:
			return nil
		case resp.StatusCode == http.StatusBadRequest || resp.StatusCode == http.StatusUnprocessableEntity:
			log.Printf("InfluxDB rejected %d bytes, dropped: %s", len(body), msg)
			return nil
		default:
			return fmt.Errorf("InfluxDB %s: %s", resp.Status, msg)
		}
	}
}
```

- [ ] **Step 4: Run the tests to verify they pass**

Run: `cd bridge/go && go vet ./... && go test ./...`
Expected: `ok  ltl-bridge`

- [ ] **Step 5: Commit**

```bash
git add bridge/go/spool.go bridge/go/spool_test.go
git commit -m "feat(bridge): on-disk spool with InfluxDB retry, OK no longer waits for the database"
```

---

### Task 3: Signature verification (matches `signing.py`)

**Files:**
- Create: `bridge/go/sign.go`
- Test: `bridge/go/sign_test.go`

**Interfaces:**
- Produces: `func LoadPublicKey(pemBytes []byte) (*rsa.PublicKey, error)`, `func VerifyImage(img []byte, pub *rsa.PublicKey) error`; test helpers used by later test files: `func testKey(t *testing.T) *rsa.PrivateKey`, `func signLikeSigningPy(t *testing.T, k *rsa.PrivateKey, data []byte) []byte`

- [ ] **Step 1: Write the failing tests**

`bridge/go/sign_test.go`:

```go
package main

import (
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/binary"
	"encoding/pem"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

func testKey(t *testing.T) *rsa.PrivateKey {
	t.Helper()
	k, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	return k
}

// signLikeSigningPy builds data ‖ signature ‖ uint32 LE length, like tools/signing.py of the ESP8266 core.
func signLikeSigningPy(t *testing.T, k *rsa.PrivateKey, data []byte) []byte {
	t.Helper()
	h := sha256.Sum256(data)
	sig, err := rsa.SignPKCS1v15(rand.Reader, k, crypto.SHA256, h[:])
	if err != nil {
		t.Fatal(err)
	}
	out := append(append([]byte{}, data...), sig...)
	return binary.LittleEndian.AppendUint32(out, uint32(len(sig)))
}

func TestVerifyImage(t *testing.T) {
	k, other := testKey(t), testKey(t)
	img := signLikeSigningPy(t, k, []byte("firmware"))
	if err := VerifyImage(img, &k.PublicKey); err != nil {
		t.Fatal(err)
	}
	if err := VerifyImage([]byte("firmware"), &k.PublicKey); err == nil {
		t.Fatal("unsigned image accepted")
	}
	if err := VerifyImage(img, &other.PublicKey); err == nil {
		t.Fatal("image of a foreign key accepted")
	}
	img[0] ^= 1
	if err := VerifyImage(img, &k.PublicKey); err == nil {
		t.Fatal("tampered image accepted")
	}
}

func TestLoadPublicKeyFromPEM(t *testing.T) {
	k := testKey(t)
	der, _ := x509.MarshalPKIXPublicKey(&k.PublicKey)
	pub, err := LoadPublicKey(pem.EncodeToMemory(&pem.Block{Type: "PUBLIC KEY", Bytes: der}))
	if err != nil || !pub.Equal(&k.PublicKey) {
		t.Fatal(err)
	}
	if _, err := LoadPublicKey([]byte("not a key")); err == nil {
		t.Fatal("garbage accepted")
	}
}

// Cross-check with the real signing.py and openssl; skipped where the ESP8266 core is not installed.
func TestSigningPyFormat(t *testing.T) {
	py, _ := filepath.Glob(os.ExpandEnv("$HOME/Library/Arduino15/packages/esp8266/hardware/esp8266/*/tools/signing.py"))
	if len(py) == 0 {
		t.Skip("ESP8266 Arduino core not installed")
	}
	if _, err := exec.LookPath("openssl"); err != nil {
		t.Skip("openssl not installed")
	}
	dir := t.TempDir()
	run := func(name string, args ...string) {
		cmd := exec.Command(name, args...)
		cmd.Dir = dir
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("%s %v: %v\n%s", name, args, err, out)
		}
	}
	run("openssl", "genrsa", "-out", "private.key", "2048")
	run("openssl", "rsa", "-in", "private.key", "-pubout", "-out", "public.key")
	if err := os.WriteFile(filepath.Join(dir, "fw.bin"), []byte("firmware image"), 0o644); err != nil {
		t.Fatal(err)
	}
	run("python3", py[len(py)-1], "--mode", "sign", "--privatekey", "private.key", "--bin", "fw.bin", "--out", "fw.signed")
	pemBytes, _ := os.ReadFile(filepath.Join(dir, "public.key"))
	pub, err := LoadPublicKey(pemBytes)
	if err != nil {
		t.Fatal(err)
	}
	img, _ := os.ReadFile(filepath.Join(dir, "fw.signed"))
	if err := VerifyImage(img, pub); err != nil {
		t.Fatal(err)
	}
}
```

- [ ] **Step 2: Run the tests to verify they fail**

Run: `cd bridge/go && go test ./...`
Expected: FAIL with `undefined: VerifyImage` / `undefined: LoadPublicKey`

- [ ] **Step 3: Write the implementation**

`bridge/go/sign.go`:

```go
package main

import (
	"crypto"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/binary"
	"encoding/pem"
	"errors"
)

// LoadPublicKey reads public.key as written by `openssl rsa -pubout` (PEM, SubjectPublicKeyInfo).
func LoadPublicKey(pemBytes []byte) (*rsa.PublicKey, error) {
	b, _ := pem.Decode(pemBytes)
	if b == nil {
		return nil, errors.New("public.key: no PEM block")
	}
	k, err := x509.ParsePKIXPublicKey(b.Bytes)
	if err != nil {
		return nil, err
	}
	rk, ok := k.(*rsa.PublicKey)
	if !ok {
		return nil, errors.New("public.key: not an RSA key")
	}
	return rk, nil
}

// VerifyImage checks an image signed by the ESP8266 core's signing.py:
// data ‖ signature (RSA PKCS#1 v1.5 over SHA-256 of data) ‖ signature length (uint32, little-endian).
func VerifyImage(img []byte, pub *rsa.PublicKey) error {
	n := pub.Size()
	if len(img) < n+4 || binary.LittleEndian.Uint32(img[len(img)-4:]) != uint32(n) {
		return errors.New("image has no signature of the expected length (unsigned?)")
	}
	data, sig := img[:len(img)-4-n], img[len(img)-4-n:len(img)-4]
	h := sha256.Sum256(data)
	if err := rsa.VerifyPKCS1v15(pub, crypto.SHA256, h[:], sig); err != nil {
		return errors.New("signature does not match public.key")
	}
	return nil
}
```

- [ ] **Step 4: Run the tests to verify they pass**

Run: `cd bridge/go && go vet ./... && go test -v -run 'Verify|PublicKey|SigningPy' ./...`
Expected: all PASS. On the maintainer's Mac `TestSigningPyFormat` runs, not skips (core 3.1.2 is installed). If it skips, find out why before continuing.

- [ ] **Step 5: Commit**

```bash
git add bridge/go/sign.go bridge/go/sign_test.go
git commit -m "feat(bridge): verify images signed by the ESP8266 core's signing.py"
```

---

### Task 4: OTA decisions for a canary rollout (slots, thresholds, attempts, events)

**Files:**
- Create: `bridge/go/ota.go`
- Test: `bridge/go/ota_test.go`

**Interfaces:**
- Consumes: `Reading`, `fwRe` (Task 1), `replaceFile` (Task 2), `VerifyImage` (Task 3); test helpers `testKey`, `signLikeSigningPy` (Task 3)
- Produces:
  - `type Rooms struct { All bool; List []int }`, which JSON-encodes as `"all"` or `[253]`
  - `type Manifest struct { Version, File string; Rooms Rooms }`
  - `func LoadOTA(dir string, pub *rsa.PublicKey, minADC int, event func(string)) (*OTA, error)`
  - `func (o *OTA) Decide(r Reading, ip string, now time.Time) string` (returns `"OK"` or `"UPD"`)
  - `func (o *OTA) Release(version string, img []byte, now time.Time) error`
  - `func (o *OTA) SetRollout(rooms Rooms, now time.Time) error`
  - `func (o *OTA) Tick(now time.Time)`
  - `ltl_ota` event lines, format: `ltl_ota,room=253 event="offered",version="5.2.0+cd34ef5",attempt=1i 1765900000`. The `room` tag is omitted for `rejected`/`halted`.

- [ ] **Step 1: Write the failing tests**

`bridge/go/ota_test.go`:

```go
package main

import (
	"strings"
	"testing"
	"time"
)

const (
	oldFW    = "5.1.0+ab12cd3"
	targetFW = "5.2.0+cd34ef5"
)

var t0 = time.Unix(1765900000, 0)

func reading(room int, bssid, fw string) Reading {
	return Reading{Room: room, ADC: 845, RSSI: -51, Pinned: 1, BSSID: bssid, Channel: 1, FW: fw}
}

// newTestOTA has release targetFW uploaded, but no rollout yet.
func newTestOTA(t *testing.T) (*OTA, *[]string) {
	t.Helper()
	k := testKey(t)
	events := &[]string{}
	o, err := LoadOTA(t.TempDir(), &k.PublicKey, 772, func(l string) { *events = append(*events, l) })
	if err != nil {
		t.Fatal(err)
	}
	if err := o.Release(targetFW, signLikeSigningPy(t, k, []byte("image")), t0); err != nil {
		t.Fatal(err)
	}
	return o, events
}

func hasEvent(events []string, want string) bool {
	for _, e := range events {
		if strings.Contains(e, want) {
			return true
		}
	}
	return false
}

func TestCanaryGetsUpdateOthersGetOK(t *testing.T) {
	o, events := newTestOTA(t)
	if got := o.Decide(reading(253, "AA", oldFW), "10.0.0.253", t0); got != "OK" {
		t.Fatal("no rollout yet, got", got)
	}
	if err := o.SetRollout(Rooms{List: []int{253}}, t0); err != nil {
		t.Fatal(err)
	}
	if got := o.Decide(reading(101, "BB", oldFW), "x", t0); got != "OK" {
		t.Fatal("room 101 is not in the rollout, got", got)
	}
	if got := o.Decide(reading(253, "AA", oldFW), "x", t0); got != "UPD" {
		t.Fatal(got)
	}
	if got := o.Decide(reading(253, "AA", oldFW), "x", t0.Add(time.Second)); got != "UPD" {
		t.Fatal("a resend within the slot gets UPD again, got", got)
	}
	if got := o.Decide(reading(253, "AA", targetFW), "x", t0.Add(20*time.Second)); got != "OK" {
		t.Fatal(got)
	}
	for _, want := range []string{
		`ltl_ota,room=253 event="offered",version="5.2.0+cd34ef5",attempt=1i 1765900000`,
		`ltl_ota,room=253 event="succeeded"`,
	} {
		if !hasEvent(*events, want) {
			t.Errorf("missing %s in %q", want, *events)
		}
	}
}

func TestWeakSignalOrLowBatteryGetsOK(t *testing.T) {
	o, _ := newTestOTA(t)
	o.SetRollout(Rooms{List: []int{1, 2, 3}}, t0)
	weak := reading(1, "AA", oldFW)
	weak.RSSI = -75
	low := reading(2, "BB", oldFW)
	low.ADC = 771
	good := reading(3, "CC", oldFW)
	good.RSSI = -74
	if o.Decide(weak, "x", t0) != "OK" || o.Decide(low, "x", t0) != "OK" || o.Decide(good, "x", t0) != "UPD" {
		t.Fatal("RSSI must be better than -75 and ADC at least 772")
	}
}

func TestSlotsPerAccessPointAndSite(t *testing.T) {
	o, _ := newTestOTA(t)
	o.SetRollout(Rooms{List: []int{1, 2, 3, 4, 5, 6, 7}}, t0)
	if o.Decide(reading(1, "AA", oldFW), "x", t0) != "UPD" || o.Decide(reading(2, "AA", oldFW), "x", t0) != "OK" {
		t.Fatal("only one update per access point at a time")
	}
	for room, ap := range map[int]string{3: "B", 4: "C", 5: "D", 6: "E"} {
		if got := o.Decide(reading(room, ap, oldFW), "x", t0); got != "UPD" {
			t.Fatalf("room %d: %s", room, got)
		}
	}
	if o.Decide(reading(7, "F", oldFW), "x", t0) != "OK" {
		t.Fatal("at most 5 updates on the site at a time")
	}
	if o.Decide(reading(2, "AA", oldFW), "x", t0.Add(61*time.Second)) != "UPD" {
		t.Fatal("the slot of room 1 is free after 60 s")
	}
}

func TestFailuresHaltAndThreeAttempts(t *testing.T) {
	o, events := newTestOTA(t)
	o.SetRollout(Rooms{List: []int{253}}, t0)
	at := func(m int) time.Time { return t0.Add(time.Duration(m) * time.Minute) }
	o.Decide(reading(253, "AA", oldFW), "x", at(0)) // attempt 1
	if o.Decide(reading(253, "AA", oldFW), "x", at(5)) != "UPD" {
		t.Fatal("first failure: next attempt right away")
	} // attempt 2
	if o.Decide(reading(253, "AA", oldFW), "x", at(10)) != "OK" {
		t.Fatal("second failure in the wave halts the rollout")
	}
	if !hasEvent(*events, `event="halted"`) {
		t.Fatal("halted event missing")
	}
	o.SetRollout(Rooms{List: []int{253}}, at(11)) // resume
	if o.Decide(reading(253, "AA", oldFW), "x", at(15)) != "UPD" {
		t.Fatal("resumed: attempt 3")
	}
	if o.Decide(reading(253, "AA", oldFW), "x", at(20)) != "OK" {
		t.Fatal("no fourth attempt")
	}
	if !hasEvent(*events, `ltl_ota,room=253 event="failed",version="5.2.0+cd34ef5",attempt=3i`) {
		t.Fatalf("%q", *events)
	}
}

func TestSilentSensorCountsAsFailed(t *testing.T) {
	o, events := newTestOTA(t)
	o.SetRollout(Rooms{List: []int{253}}, t0)
	o.Decide(reading(253, "AA", oldFW), "x", t0)
	o.Tick(t0.Add(14 * time.Minute))
	if hasEvent(*events, `event="failed"`) {
		t.Fatal("too early")
	}
	o.Tick(t0.Add(16 * time.Minute))
	if !hasEvent(*events, `ltl_ota,room=253 event="failed"`) {
		t.Fatal("no datagram for 15 min after UPD is a failure")
	}
}

func TestStatePersists(t *testing.T) {
	o, _ := newTestOTA(t)
	o.SetRollout(Rooms{List: []int{253}}, t0)
	o.Decide(reading(253, "AA", oldFW), "10.0.0.253", t0)
	again, err := LoadOTA(o.Dir, o.Pub, 772, nil)
	if err != nil {
		t.Fatal(err)
	}
	if again.m.Version != targetFW || len(again.m.Rooms.List) != 1 || !again.st.Rooms[253].Pending {
		t.Fatalf("%+v %+v", again.m, again.st.Rooms[253])
	}
}

func TestRoomsJSON(t *testing.T) {
	for in, want := range map[string]Rooms{`"all"`: {All: true}, `[253,101]`: {List: []int{253, 101}}} {
		var r Rooms
		if err := r.UnmarshalJSON([]byte(in)); err != nil || r.All != want.All || len(r.List) != len(want.List) {
			t.Fatal(in, r, err)
		}
		if b, _ := r.MarshalJSON(); string(b) != in {
			t.Fatal(string(b))
		}
	}
	var r Rooms
	if r.UnmarshalJSON([]byte(`"some"`)) == nil {
		t.Fatal(`only "all" or a list`)
	}
}
```

- [ ] **Step 2: Run the tests to verify they fail**

Run: `cd bridge/go && go test ./...`
Expected: FAIL with `undefined: LoadOTA` / `undefined: Rooms`

- [ ] **Step 3: Write the implementation**

`bridge/go/ota.go`:

```go
package main

import (
	"crypto/rsa"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"math/rand"
	"os"
	"path/filepath"
	"sync"
	"time"
)

// Rollout rules, spec section 4d.
const (
	slotsSite    = 5
	slotsPerAP   = 1 // spec: 1–2 per access point; 1 to start with
	slotTimeout  = 60 * time.Second
	minRSSI      = -75 // an update needs an RSSI better than this
	maxAttempts  = 3
	silentLimit  = 15 * time.Minute // no datagram this long after UPD = failed
	haltFailures = 2                // failures within one wave stop the rollout
)

// Rooms is the rollout target: a canary list or "all".
type Rooms struct {
	All  bool
	List []int
}

func (r Rooms) MarshalJSON() ([]byte, error) {
	if r.All {
		return []byte(`"all"`), nil
	}
	if r.List == nil {
		return []byte(`[]`), nil
	}
	return json.Marshal(r.List)
}

func (r *Rooms) UnmarshalJSON(b []byte) error {
	if string(b) == `"all"` {
		*r = Rooms{All: true}
		return nil
	}
	*r = Rooms{}
	return json.Unmarshal(b, &r.List)
}

type Manifest struct {
	Version string `json:"version"`
	File    string `json:"file"`
	Rooms   Rooms  `json:"rooms"`
}

type RoomState struct {
	FW        string    `json:"fw"`
	IP        string    `json:"ip"`
	LastSeen  time.Time `json:"last_seen"`
	Attempts  int       `json:"attempts"`
	LastOffer time.Time `json:"last_offer"`
	Pending   bool      `json:"pending"` // got UPD, outcome not known yet
	Wave      int       `json:"wave"`    // 1 or 2 while rooms is "all"
}

type State struct {
	Status       string             `json:"status"` // "running" or "halted"
	Wave         int                `json:"wave"`   // wave in progress while rooms is "all"
	WaveFailures int                `json:"wave_failures"`
	Rooms        map[int]*RoomState `json:"rooms"`
}

type slot struct {
	bssid string
	until time.Time
}

// OTA decides OK or UPD per datagram. manifest.json and state.json in Dir survive restarts.
type OTA struct {
	mu     sync.Mutex
	Dir    string
	Pub    *rsa.PublicKey // nil: updates disabled
	MinADC int
	Event  func(line string) // ltl_ota lines, spooled to InfluxDB
	m      Manifest
	st     State
	slots  map[int]slot
}

func LoadOTA(dir string, pub *rsa.PublicKey, minADC int, event func(string)) (*OTA, error) {
	o := &OTA{Dir: dir, Pub: pub, MinADC: minADC, Event: event, slots: map[int]slot{},
		st: State{Status: "running", Rooms: map[int]*RoomState{}}}
	for name, v := range map[string]any{"manifest.json": &o.m, "state.json": &o.st} {
		b, err := os.ReadFile(filepath.Join(dir, name))
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return nil, err
		}
		if err := json.Unmarshal(b, v); err != nil {
			return nil, fmt.Errorf("%s: %w", name, err)
		}
	}
	if o.st.Rooms == nil {
		o.st.Rooms = map[int]*RoomState{}
	}
	return o, nil
}

func (o *OTA) saveLocked() {
	for name, v := range map[string]any{"manifest.json": o.m, "state.json": o.st} {
		b, _ := json.MarshalIndent(v, "", "  ")
		if err := replaceFile(filepath.Join(o.Dir, name), b); err != nil {
			log.Printf("save %s: %v", name, err)
		}
	}
}

// event writes one ltl_ota point; room 0 leaves out the room tag.
func (o *OTA) event(room int, ev, version string, attempt int, now time.Time) {
	tag := ""
	if room > 0 {
		tag = fmt.Sprintf(",room=%03d", room)
	}
	line := fmt.Sprintf(`ltl_ota%s event="%s",version="%s",attempt=%di %d`, tag, ev, version, attempt, now.Unix())
	log.Print(line)
	if o.Event != nil {
		o.Event(line)
	}
}

// Decide returns "OK" or "UPD" for a valid reading that came from ip.
func (o *OTA) Decide(r Reading, ip string, now time.Time) string {
	o.mu.Lock()
	defer o.mu.Unlock()
	rs := o.st.Rooms[r.Room]
	if rs == nil {
		rs = &RoomState{}
		if o.m.Rooms.All {
			rs.Wave = 2 // first seen during "all": second wave
		}
		o.st.Rooms[r.Room] = rs
	}
	rs.FW, rs.IP, rs.LastSeen = r.FW, ip, now
	if rs.Pending {
		switch {
		case r.FW == o.m.Version:
			o.finishLocked(r.Room, rs, "succeeded", now)
		case now.Sub(rs.LastOffer) < slotTimeout:
			return "UPD" // resend of the datagram that got UPD
		default:
			o.finishLocked(r.Room, rs, "failed", now)
		}
	}
	if !o.offerableLocked(r, rs) {
		return "OK"
	}
	perAP := 0
	for room, s := range o.slots {
		if now.After(s.until) {
			delete(o.slots, room)
		} else if s.bssid == r.BSSID {
			perAP++
		}
	}
	if len(o.slots) >= slotsSite || perAP >= slotsPerAP {
		return "OK" // next chance at the next wake
	}
	o.slots[r.Room] = slot{r.BSSID, now.Add(slotTimeout)}
	rs.Attempts++
	rs.LastOffer, rs.Pending = now, true
	o.event(r.Room, "offered", o.m.Version, rs.Attempts, now)
	o.saveLocked()
	return "UPD"
}

func (o *OTA) offerableLocked(r Reading, rs *RoomState) bool {
	if o.Pub == nil || o.m.Version == "" || r.FW == o.m.Version || o.st.Status != "running" {
		return false
	}
	if rs.Attempts >= maxAttempts || r.RSSI <= minRSSI || r.ADC < o.MinADC {
		return false
	}
	if o.m.Rooms.All {
		return rs.Wave <= o.st.Wave
	}
	for _, room := range o.m.Rooms.List {
		if room == r.Room {
			return true
		}
	}
	return false
}

// finishLocked records the outcome of an offered update.
func (o *OTA) finishLocked(room int, rs *RoomState, outcome string, now time.Time) {
	rs.Pending = false
	delete(o.slots, room)
	o.event(room, outcome, o.m.Version, rs.Attempts, now)
	if outcome == "failed" {
		o.st.WaveFailures++
		if o.st.WaveFailures >= haltFailures && o.st.Status == "running" {
			o.st.Status = "halted"
			o.event(0, "halted", o.m.Version, 0, now)
		}
	}
	o.advanceWaveLocked()
	o.saveLocked()
}

// advanceWaveLocked starts wave 2 once every wave-1 room is on target or out of attempts.
func (o *OTA) advanceWaveLocked() {
	if !o.m.Rooms.All || o.st.Wave != 1 {
		return
	}
	for _, rs := range o.st.Rooms {
		if rs.Wave == 1 && rs.FW != o.m.Version && rs.Attempts < maxAttempts {
			return
		}
	}
	o.st.Wave, o.st.WaveFailures = 2, 0
}

// Tick fails pending updates whose sensor stayed silent; call it every minute.
func (o *OTA) Tick(now time.Time) {
	o.mu.Lock()
	defer o.mu.Unlock()
	for room, rs := range o.st.Rooms {
		if rs.Pending && now.Sub(rs.LastOffer) > silentLimit {
			o.finishLocked(room, rs, "failed", now)
		}
	}
}

// Release stores a verified image as the new target. No room gets it before SetRollout.
func (o *OTA) Release(version string, img []byte, now time.Time) error {
	o.mu.Lock()
	defer o.mu.Unlock()
	if o.Pub == nil {
		return errors.New("no public.key on the bridge: firmware updates are disabled")
	}
	if !fwRe.MatchString(version) {
		return fmt.Errorf("bad version %q", version)
	}
	if err := VerifyImage(img, o.Pub); err != nil {
		o.event(0, "rejected", version, 0, now)
		return fmt.Errorf("image for %s refused: %w", version, err)
	}
	file := "ltl-" + version + ".bin.gz.signed"
	if err := replaceFile(filepath.Join(o.Dir, file), img); err != nil {
		return err
	}
	o.m = Manifest{Version: version, File: file}
	o.st.Status, o.st.Wave, o.st.WaveFailures = "running", 0, 0
	for _, rs := range o.st.Rooms {
		rs.Attempts, rs.Pending, rs.Wave = 0, false, 0
	}
	o.slots = map[int]slot{}
	o.saveLocked()
	return nil
}

// SetRollout sets the target rooms and resumes a halted rollout.
// "all" picks a random first wave of 10 %; sending "all" again keeps the waves.
func (o *OTA) SetRollout(rooms Rooms, now time.Time) error {
	o.mu.Lock()
	defer o.mu.Unlock()
	if o.m.Version == "" {
		return errors.New("no release uploaded yet")
	}
	wasAll := o.m.Rooms.All
	o.m.Rooms = rooms
	o.st.Status, o.st.WaveFailures = "running", 0
	if rooms.All && !wasAll {
		var todo []int
		for room, rs := range o.st.Rooms {
			rs.Wave = 2
			if rs.FW != o.m.Version && rs.Attempts < maxAttempts {
				todo = append(todo, room)
			}
		}
		rand.Shuffle(len(todo), func(i, j int) { todo[i], todo[j] = todo[j], todo[i] })
		for _, room := range todo[:(len(todo)+9)/10] { // first wave: 10 %, rounded up (integer math, no float surprises)
			o.st.Rooms[room].Wave = 1
		}
		o.st.Wave = 1
		o.advanceWaveLocked() // nothing to do in wave 1: straight to wave 2
	}
	o.saveLocked()
	return nil
}
```

- [ ] **Step 4: Run the tests to verify they pass**

Run: `cd bridge/go && go vet ./... && go test -race ./...`
Expected: `ok  ltl-bridge`

- [ ] **Step 5: Commit**

```bash
git add bridge/go/ota.go bridge/go/ota_test.go
git commit -m "feat(bridge): OK/UPD decisions with update slots, attempts, halt and ltl_ota events"
```

---

### Task 5: Rollout to all rooms in two waves

**Files:**
- Test: `bridge/go/ota_test.go` (append)
- Modify: `bridge/go/ota.go` only if a test fails. The wave code is already in Task 4. This task proves it.

**Interfaces:**
- Consumes: `newTestOTA`, `reading`, `oldFW`, `targetFW`, `t0` (Task 4 tests)

- [ ] **Step 1: Write the tests**

Append to `bridge/go/ota_test.go`:

```go
func TestRolloutToAllRunsTwoWaves(t *testing.T) {
	o, _ := newTestOTA(t)
	for room := 1; room <= 20; room++ { // the bridge knows 20 rooms on the old version
		o.Decide(reading(room, fmt.Sprintf("AP%02d", room), oldFW), "x", t0)
	}
	o.SetRollout(Rooms{All: true}, t0)
	var wave1 []int
	for room := 1; room <= 20; room++ {
		if o.Decide(reading(room, fmt.Sprintf("AP%02d", room), oldFW), "x", t0) == "UPD" {
			wave1 = append(wave1, room)
		}
	}
	if len(wave1) != 2 {
		t.Fatalf("first wave is 10 %% of 20 rooms, got %v", wave1)
	}
	later := t0.Add(5 * time.Minute)
	for _, room := range wave1 {
		o.Decide(reading(room, fmt.Sprintf("AP%02d", room), targetFW), "x", later)
	}
	inWave1 := map[int]bool{wave1[0]: true, wave1[1]: true}
	upd := 0
	for room := 1; room <= 20; room++ {
		if inWave1[room] {
			continue
		}
		if o.Decide(reading(room, fmt.Sprintf("AP%02d", room), oldFW), "x", later) == "UPD" {
			upd++
		}
	}
	if upd != slotsSite {
		t.Fatalf("second wave fills all %d site slots, got %d", slotsSite, upd)
	}
}

func TestNewRoomDuringAllJoinsWaveTwo(t *testing.T) {
	o, _ := newTestOTA(t)
	o.Decide(reading(1, "A", oldFW), "x", t0)
	o.Decide(reading(2, "B", oldFW), "x", t0)
	o.SetRollout(Rooms{All: true}, t0) // ceil(10 % of 2) = 1 room in wave 1
	if o.Decide(reading(99, "C", oldFW), "x", t0) != "OK" {
		t.Fatal("a room first seen during wave 1 waits for wave 2")
	}
}

func TestResumeAllKeepsWaves(t *testing.T) {
	o, _ := newTestOTA(t)
	for room := 1; room <= 20; room++ {
		o.Decide(reading(room, fmt.Sprintf("AP%02d", room), oldFW), "x", t0)
	}
	o.SetRollout(Rooms{All: true}, t0)
	before := map[int]int{}
	for room, rs := range o.st.Rooms {
		before[room] = rs.Wave
	}
	o.SetRollout(Rooms{All: true}, t0.Add(time.Minute))
	for room, rs := range o.st.Rooms {
		if rs.Wave != before[room] {
			t.Fatal("resume must not pick new waves")
		}
	}
}
```

Add `"fmt"` to the imports of `ota_test.go`.

- [ ] **Step 2: Run the tests**

Run: `cd bridge/go && go test -race -run 'Wave|Resume' -v ./...`
Expected: all PASS. If one fails, fix `SetRollout`/`advanceWaveLocked`/`offerableLocked` in `ota.go`. Don't change the tests.

- [ ] **Step 3: Commit**

```bash
git add bridge/go/ota_test.go bridge/go/ota.go
git commit -m "test(bridge): staged rollout to all rooms in two waves"
```

---

### Task 6: HTTP — firmware download and admin API

**Files:**
- Create: `bridge/go/http.go`
- Test: `bridge/go/http_test.go`

**Interfaces:**
- Consumes: `OTA`, `Rooms`, `Release`, `SetRollout`, `event` (Task 4); test helpers `testKey`, `signLikeSigningPy`, `reading`, `oldFW`, `targetFW`, `hasEvent`
- Produces: `func (o *OTA) Handler(token string) http.Handler` with `GET /fw/ltl.bin`, `PUT /admin/release?version=<fw>` (body: image) and `PUT /admin/rollout` (body: `{"rooms":[253]}` or `{"rooms":"all"}`), auth `Authorization: Bearer <token>`

- [ ] **Step 1: Write the failing tests**

`bridge/go/http_test.go`:

```go
package main

import (
	"bytes"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"
)

func put(t *testing.T, url, token string, body []byte) (int, string) {
	t.Helper()
	req, _ := http.NewRequest(http.MethodPut, url, bytes.NewReader(body))
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(b)
}

func TestAdminReleaseRolloutAndDownload(t *testing.T) {
	k := testKey(t)
	events := &[]string{}
	o, _ := LoadOTA(t.TempDir(), &k.PublicKey, 772, func(l string) { *events = append(*events, l) })
	srv := httptest.NewServer(o.Handler("secret"))
	defer srv.Close()
	img := signLikeSigningPy(t, k, []byte("image"))
	rel := srv.URL + "/admin/release?version=" + url.QueryEscape(targetFW) // "+" must be sent as %2B

	if code, _ := put(t, rel, "", img); code != http.StatusUnauthorized {
		t.Fatal("release without token:", code)
	}
	if code, _ := put(t, rel, "wrong", img); code != http.StatusUnauthorized {
		t.Fatal("release with a wrong token:", code)
	}
	code, msg := put(t, rel, "secret", []byte("unsigned image"))
	if code != http.StatusBadRequest || !strings.Contains(msg, "refused") || !hasEvent(*events, `ltl_ota event="rejected"`) {
		t.Fatal("unsigned image:", code, msg, *events)
	}
	if code, msg := put(t, rel, "secret", img); code != http.StatusOK {
		t.Fatal(code, msg)
	}
	if code, msg := put(t, srv.URL+"/admin/rollout", "secret", []byte(`{"rooms":[253]}`)); code != http.StatusOK {
		t.Fatal(code, msg)
	}
	if code, _ := put(t, srv.URL+"/admin/rollout", "secret", []byte(`{"rooms":"some"}`)); code != http.StatusBadRequest {
		t.Fatal("bad rooms accepted")
	}

	if o.Decide(reading(253, "AA", oldFW), "127.0.0.1", time.Now()) != "UPD" {
		t.Fatal("canary should get UPD")
	}
	resp, err := http.Get(srv.URL + "/fw/ltl.bin")
	if err != nil {
		t.Fatal(err)
	}
	got, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if !bytes.Equal(got, img) {
		t.Fatal("download is not the released image")
	}
	if !hasEvent(*events, `ltl_ota,room=253 event="started"`) {
		t.Fatal("download by the pending room must log started")
	}
}

func TestDownloadBeforeAnyRelease(t *testing.T) {
	o, _ := LoadOTA(t.TempDir(), nil, 772, nil)
	srv := httptest.NewServer(o.Handler(""))
	defer srv.Close()
	resp, _ := http.Get(srv.URL + "/fw/ltl.bin")
	if resp.StatusCode != http.StatusNotFound {
		t.Fatal(resp.Status)
	}
	if code, _ := put(t, srv.URL+"/admin/rollout", "", []byte(`{"rooms":"all"}`)); code != http.StatusUnauthorized {
		t.Fatal("empty token must disable the admin API")
	}
}
```

- [ ] **Step 2: Run the tests to verify they fail**

Run: `cd bridge/go && go test ./...`
Expected: FAIL with `o.Handler undefined`

- [ ] **Step 3: Write the implementation**

`bridge/go/http.go`:

```go
package main

import (
	"crypto/subtle"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"path/filepath"
	"time"
)

// Handler serves the firmware download and the admin API on one port (8266).
// An empty token disables the admin API.
func (o *OTA) Handler(token string) http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("/fw/ltl.bin", o.serveFirmware)
	mux.HandleFunc("/admin/release", admin(token, o.handleRelease))
	mux.HandleFunc("/admin/rollout", admin(token, o.handleRollout))
	return mux
}

func admin(token string, next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if token == "" || subtle.ConstantTimeCompare([]byte(r.Header.Get("Authorization")), []byte("Bearer "+token)) != 1 {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		if r.Method != http.MethodPut {
			http.Error(w, "use PUT", http.StatusMethodNotAllowed)
			return
		}
		next(w, r)
	}
}

func (o *OTA) serveFirmware(w http.ResponseWriter, r *http.Request) {
	ip, _, _ := net.SplitHostPort(r.RemoteAddr)
	o.mu.Lock()
	file := o.m.File
	for room, rs := range o.st.Rooms {
		if rs.Pending && rs.IP == ip {
			o.event(room, "started", o.m.Version, rs.Attempts, time.Now())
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

func (o *OTA) handleRelease(w http.ResponseWriter, r *http.Request) {
	img, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 2<<20))
	if err != nil {
		http.Error(w, "image too large or unreadable: "+err.Error(), http.StatusBadRequest)
		return
	}
	version := r.URL.Query().Get("version")
	if err := o.Release(version, img, time.Now()); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	fmt.Fprintf(w, "release %s stored; no sensor gets it before PUT /admin/rollout\n", version)
}

func (o *OTA) handleRollout(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Rooms Rooms `json:"rooms"`
	}
	err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<16)).Decode(&body)
	if err != nil || (!body.Rooms.All && len(body.Rooms.List) == 0) {
		http.Error(w, `body must be {"rooms":[<room>, ...]} or {"rooms":"all"}`, http.StatusBadRequest)
		return
	}
	if err := o.SetRollout(body.Rooms, time.Now()); err != nil {
		http.Error(w, err.Error(), http.StatusConflict)
		return
	}
	b, _ := body.Rooms.MarshalJSON()
	fmt.Fprintf(w, "rollout running for rooms %s\n", b)
}
```

- [ ] **Step 4: Run the tests to verify they pass**

Run: `cd bridge/go && go vet ./... && go test -race ./...`
Expected: `ok  ltl-bridge`

- [ ] **Step 5: Commit**

```bash
git add bridge/go/http.go bridge/go/http_test.go
git commit -m "feat(bridge): firmware download and token-protected release/rollout API"
```

---

### Task 7: Wiring, UDP loop and end-to-end test

**Files:**
- Create: `bridge/go/main.go`
- Test: `bridge/go/e2e_test.go`

**Interfaces:**
- Consumes: everything above
- Produces: `func serveUDP(conn net.PacketConn, ota *OTA, spool *Spool)`; binary flags `-udp :1885 -http :8266 -fw-dir /opt/ltl/fw -spool /var/lib/ltl/spool -influx-url http://localhost:8086 -influx-org <org> -influx-bucket <bucket> -update-min-adc 772`; env `INFLUX_TOKEN`, `LTL_ADMIN_TOKEN`

- [ ] **Step 1: Write the failing end-to-end test**

`bridge/go/e2e_test.go`. It sends real datagrams over UDP to a running bridge and uses a fake InfluxDB:

```go
package main

import (
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestBridgeEndToEnd(t *testing.T) {
	var mu sync.Mutex
	var influx strings.Builder
	fake := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		mu.Lock()
		influx.Write(b)
		mu.Unlock()
		w.WriteHeader(http.StatusNoContent)
	}))
	defer fake.Close()

	k := testKey(t)
	spool := &Spool{Path: filepath.Join(t.TempDir(), "spool"), Max: 1 << 20}
	ota, err := LoadOTA(t.TempDir(), &k.PublicKey, 772, func(l string) { spool.Append(l) })
	if err != nil {
		t.Fatal(err)
	}
	if err := ota.Release(targetFW, signLikeSigningPy(t, k, []byte("image")), time.Now()); err != nil {
		t.Fatal(err)
	}
	ota.SetRollout(Rooms{List: []int{253}}, time.Now())

	conn, err := net.ListenPacket("udp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	go serveUDP(conn, ota, spool)

	send := func(msg string) (string, error) {
		c, err := net.Dial("udp", conn.LocalAddr().String())
		if err != nil {
			t.Fatal(err)
		}
		defer c.Close()
		c.SetDeadline(time.Now().Add(500 * time.Millisecond))
		c.Write([]byte(msg))
		buf := make([]byte, 16)
		n, err := c.Read(buf)
		return string(buf[:n]), err
	}
	if got, err := send("253;21.04;40.5;845;1290;1;-51;788A20D17751;1;" + oldFW); got != "UPD" {
		t.Fatal("canary:", got, err)
	}
	if got, err := send("101;20.10;41.0;845;1290;1;-51;788A20D17751;1;" + oldFW); got != "OK" {
		t.Fatal("other room:", got, err)
	}
	if _, err := send("101;20.1;41;845;1290;1;-51;788A20D17751;1"); err == nil {
		t.Fatal("an old 9-field datagram must get no reply")
	}

	if err := spool.Flush(InfluxWriter(fake.URL, "org", "ltl", "tok")); err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	got := influx.String()
	mu.Unlock()
	for _, want := range []string{`ltl,room=253 temp=21.04`, `fw="5.1.0+ab12cd3"`, `ltl,room=101 `, `ltl_ota,room=253 event="offered"`} {
		if !strings.Contains(got, want) {
			t.Errorf("InfluxDB did not get %q in:\n%s", want, got)
		}
	}
}
```

- [ ] **Step 2: Run the test to verify it fails**

Run: `cd bridge/go && go test -run EndToEnd ./...`
Expected: FAIL with `undefined: serveUDP`

- [ ] **Step 3: Write the implementation**

`bridge/go/main.go`:

```go
package main

import (
	"crypto/rsa"
	"errors"
	"flag"
	"log"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"time"
)

func main() {
	udpAddr := flag.String("udp", ":1885", "UDP address for sensor datagrams")
	httpAddr := flag.String("http", ":8266", "HTTP address for /fw/ltl.bin and /admin/*")
	fwDir := flag.String("fw-dir", "/opt/ltl/fw", "public.key, images, manifest.json, state.json")
	spoolPath := flag.String("spool", "/var/lib/ltl/spool", "measurements waiting for InfluxDB")
	influxURL := flag.String("influx-url", "http://localhost:8086", "InfluxDB 2 base URL; token in $INFLUX_TOKEN")
	org := flag.String("influx-org", "", "InfluxDB organisation")
	bucket := flag.String("influx-bucket", "ltl", "InfluxDB bucket")
	minADC := flag.Int("update-min-adc", 772, "lowest battery ADC value that may update (~3.7 V; calibrate per board)")
	flag.Parse()
	log.SetFlags(0) // journald adds the time

	var pub *rsa.PublicKey
	if b, err := os.ReadFile(filepath.Join(*fwDir, "public.key")); err == nil {
		if pub, err = LoadPublicKey(b); err != nil {
			log.Fatal(err)
		}
	} else {
		log.Printf("no public.key in %s: firmware updates disabled", *fwDir)
	}
	spool := &Spool{Path: *spoolPath, Max: 100 << 20}
	ota, err := LoadOTA(*fwDir, pub, *minADC, func(l string) {
		if err := spool.Append(l); err != nil {
			log.Print("spool: ", err)
		}
	})
	if err != nil {
		log.Fatal(err)
	}
	write := InfluxWriter(*influxURL, *org, *bucket, os.Getenv("INFLUX_TOKEN"))
	go every(10*time.Second, func() {
		if err := spool.Flush(write); err != nil {
			log.Print("InfluxDB: ", err, " (kept in the spool)")
		}
	})
	go every(time.Minute, func() { ota.Tick(time.Now()) })
	go func() { log.Fatal(http.ListenAndServe(*httpAddr, ota.Handler(os.Getenv("LTL_ADMIN_TOKEN")))) }()

	conn, err := net.ListenPacket("udp", *udpAddr)
	if err != nil {
		log.Fatal(err)
	}
	log.Printf("ltl-bridge: UDP %s, HTTP %s, InfluxDB %s bucket %s", *udpAddr, *httpAddr, *influxURL, *bucket)
	serveUDP(conn, ota, spool)
}

func every(d time.Duration, f func()) {
	for range time.Tick(d) {
		f()
	}
}

// serveUDP answers every valid datagram at once, then spools the measurement.
func serveUDP(conn net.PacketConn, ota *OTA, spool *Spool) {
	buf := make([]byte, 512)
	for {
		n, addr, err := conn.ReadFrom(buf)
		if errors.Is(err, net.ErrClosed) {
			return
		}
		if err != nil {
			log.Print(err)
			continue
		}
		r, err := ParseDatagram(buf[:n])
		if err != nil {
			log.Printf("ignored datagram from %s: %v: %q", addr, err, buf[:min(n, 64)])
			continue
		}
		now := time.Now()
		ip, _, _ := net.SplitHostPort(addr.String())
		if _, err := conn.WriteTo([]byte(ota.Decide(r, ip, now)), addr); err != nil {
			log.Print(err)
		}
		if err := spool.Append(r.LineProtocol(now)); err != nil {
			log.Print("spool: ", err)
		}
	}
}
```

- [ ] **Step 4: Run all tests**

Run: `cd bridge/go && go vet ./... && go test -race ./...`
Expected: `ok  ltl-bridge`. The malformed-datagram check waits 500 ms, so the appends of the two valid datagrams are done before the flush.

- [ ] **Step 5: Commit**

```bash
git add bridge/go/main.go bridge/go/e2e_test.go
git commit -m "feat(bridge): ltl-bridge binary, UDP loop answering before spooling"
```

---

### Task 8: Build, systemd unit, README

**Files:**
- Create: `bridge/go/ltl-bridge.service`
- Modify: `.gitignore` (append), `README.md` (section `### UDP → MQTT Bridge` → `### Bridge (ltl-bridge)`)

- [ ] **Step 1: Cross-compile and check the binaries**

```bash
cd bridge/go
GOOS=linux GOARCH=arm64 CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o ltl-bridge-arm64 .
GOOS=linux GOARCH=arm GOARM=7 CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o ltl-bridge-armv7 .
file ltl-bridge-arm64 ltl-bridge-armv7
```

Expected: `ELF 64-bit LSB executable, ARM aarch64, … statically linked` and `ELF 32-bit LSB executable, ARM, EABI5 … statically linked`. Use `arm64` for raspi-053 (`uname -m` = `aarch64`). Use `armv7` for a 32-bit Raspberry Pi OS (`getconf LONG_BIT` = 32).

- [ ] **Step 2: Ignore the binaries**

Append to `.gitignore`:

```
bridge/go/ltl-bridge-*
```

Check: `git status --short bridge/go` must not list `ltl-bridge-arm64` / `ltl-bridge-armv7`, but must list `ltl-bridge.service` once it exists.

- [ ] **Step 3: Write the systemd unit**

`bridge/go/ltl-bridge.service`:

```ini
[Unit]
Description=LongTermEnvLogger bridge (UDP 1885 to InfluxDB, firmware updates on 8266)
After=network-online.target influxdb.service
Wants=network-online.target

[Service]
User=ltl
Group=ltl
# INFLUX_TOKEN, LTL_ADMIN_TOKEN, INFLUX_ORG, INFLUX_BUCKET; root-only file, read by systemd before dropping privileges
EnvironmentFile=/etc/ltl/bridge.env
ExecStart=/opt/ltl/ltl-bridge -influx-org ${INFLUX_ORG} -influx-bucket ${INFLUX_BUCKET}
Restart=always
RestartSec=5

[Install]
WantedBy=multi-user.target
```

- [ ] **Step 4: Rewrite the README bridge section**

Replace the whole section that starts with `### UDP → MQTT Bridge` (up to, not including, the next `###` heading) with:

````markdown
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
ssh HOST 'sudo useradd --system --no-create-home --shell /usr/sbin/nologin ltl 2>/dev/null
  sudo install -d -o ltl -g ltl /opt/ltl/fw /var/lib/ltl
  sudo install -m 755 /tmp/ltl-bridge /opt/ltl/ltl-bridge
  sudo install -m 644 /tmp/ltl-bridge.service /etc/systemd/system/ltl-bridge.service
  sudo systemctl daemon-reload'
```

`/etc/ltl/bridge.env` (mode 600, owner root) holds `INFLUX_TOKEN`, `INFLUX_ORG`, `INFLUX_BUCKET` and
`LTL_ADMIN_TOKEN` (create with `openssl rand -hex 24`). Copy `code/LTL_sensor/public.key` to
`/opt/ltl/fw/public.key` to enable updates; without it the bridge only forwards data.
````

- [ ] **Step 5: Commit**

```bash
git add .gitignore bridge/go/ltl-bridge.service README.md
git commit -m "docs(bridge): build, install and systemd unit for ltl-bridge"
```

---

### Task 9: Smoke test on raspi-053 next to the Python bridge

The Python bridge keeps serving sensor 253 on UDP 1885. The Go bridge runs as a temporary unit on UDP 1886 / HTTP 8267, with its own state directory. Use the LAN (`ssh pi@raspi-053`). Don't print any token.

**Files:** none in the repository. Log the work in `~/dev/raspi-053/ARBEITSLOG.md` (Step 6).

- [ ] **Step 1: Install binary, user, directories, unit**

Run the install block from Task 8, Step 4 with `HOST=pi@raspi-053`. Then add the new variables to the existing env file, without printing it:

```bash
ssh pi@raspi-053 'sudo grep -q "^LTL_ADMIN_TOKEN=" /etc/ltl/bridge.env || {
  printf "INFLUX_ORG=iobroker\nINFLUX_BUCKET=iobroker/autogen\nLTL_ADMIN_TOKEN=%s\n" "$(openssl rand -hex 24)" | sudo tee -a /etc/ltl/bridge.env >/dev/null; }
  sudo chmod 600 /etc/ltl/bridge.env; sudo grep -c "=" /etc/ltl/bridge.env'
```

Expected: a count ≥ 4 (the existing `INFLUX_TOKEN` plus the three new variables).

- [ ] **Step 2: Start the Go bridge on the test ports**

```bash
ssh pi@raspi-053 'sudo install -d -o ltl -g ltl /var/lib/ltl/fw-test
  sudo systemd-run --unit ltl-bridge-test -p User=ltl -p EnvironmentFile=/etc/ltl/bridge.env \
    /opt/ltl/ltl-bridge -udp :1886 -http :8267 -fw-dir /var/lib/ltl/fw-test -spool /var/lib/ltl/spool-test \
    -influx-org iobroker -influx-bucket iobroker/autogen
  sleep 2; journalctl -u ltl-bridge-test -n 5 --no-pager'
```

Expected log: `no public.key in /var/lib/ltl/fw-test: firmware updates disabled` and `ltl-bridge: UDP :1886, HTTP :8267, …`.

- [ ] **Step 3: Send a test datagram from the Mac (room 9999)**

```bash
printf '9999;20.00;40.0;845;1290;1;-51;788A20D17751;1;0.0.0-test' | nc -u -w1 192.168.2.53 1886; echo
printf '9999;20.00;40.0;845;1290;1;-51;788A20D17751;1' | nc -u -w1 192.168.2.53 1886; echo "(no reply expected)"
```

Expected: `OK` for the first. Nothing for the second, and the journal shows `ignored datagram … want 10 fields, got 9`.

- [ ] **Step 4: Check the point in InfluxDB after ≥ 10 s**

```bash
sleep 12
ssh pi@raspi-053 'sudo bash -s' <<'EOF'
. /etc/ltl/bridge.env
curl -s -H "Authorization: Token $INFLUX_TOKEN" -H "Content-Type: application/vnd.flux" \
  "http://localhost:8086/api/v2/query?org=$INFLUX_ORG" \
  --data-binary 'from(bucket: "iobroker/autogen") |> range(start: -10m) |> filter(fn: (r) => r._measurement == "ltl" and r.room == "9999" and r._field == "fw")' \
  | grep -c 0.0.0-test
EOF
```

Expected: `1`. If the token has no read permission, run the same Flux query through the Grafana API instead (datasource uid `fg6cjergxq8sgc`, as in `~/dev/raspi-053/grafana/battery-253-prognose.py`).

- [ ] **Step 5: Remove the test point and the test unit**

Delete with a narrow time range only. A full-range delete once pushed influxd to 4.7 GB RAM on this Pi.

```bash
ssh pi@raspi-053 'sudo bash -s' <<'EOF'
. /etc/ltl/bridge.env
curl -s -o /dev/null -w "%{http_code}\n" -X POST -H "Authorization: Token $INFLUX_TOKEN" -H "Content-Type: application/json" \
  "http://localhost:8086/api/v2/delete?org=$INFLUX_ORG&bucket=iobroker%2Fautogen" \
  --data "{\"start\":\"$(date -u -d '-1 hour' +%FT%TZ)\",\"stop\":\"$(date -u -d '+1 min' +%FT%TZ)\",\"predicate\":\"_measurement=\\\"ltl\\\" AND room=\\\"9999\\\"\"}"
systemctl stop ltl-bridge-test
rm -rf /var/lib/ltl/fw-test /var/lib/ltl/spool-test
EOF
```

Expected: `204`. Re-run the Step 4 query and expect `0`.

- [ ] **Step 6: Log it**

Add a dated entry to `~/dev/raspi-053/ARBEITSLOG.md`, in German like the existing entries. It records: Go bridge installed (`/opt/ltl/ltl-bridge`, user `ltl`, `ltl-bridge.service` not yet enabled), smoke test on 1886 OK, test point deleted, Python bridge unchanged. Never write tokens into the log.

---

### Task 10: Cut-over on raspi-053 (together with the reflash of sensor 253)

**Precondition:** sensor 253 is about to be flashed with the new universal firmware (OTA part 2). From that moment it sends 10 fields, which the Python bridge rejects. So the switch happens in the same session as the reflash. Do Steps 1–2 right before flashing.

- [ ] **Step 1: Copy the public key**

```bash
scp code/LTL_sensor/public.key pi@raspi-053:/tmp/public.key
ssh pi@raspi-053 'sudo install -m 644 -o ltl -g ltl /tmp/public.key /opt/ltl/fw/public.key'
```

- [ ] **Step 2: Switch the services**

```bash
ssh pi@raspi-053 'sudo systemctl disable --now ltl-udp-bridge && sudo systemctl enable --now ltl-bridge
  sleep 2; systemctl is-active ltl-bridge ltl-udp-bridge; journalctl -u ltl-bridge -n 5 --no-pager'
```

Expected: `active` / `inactive`; the log shows `ltl-bridge: UDP :1885, HTTP :8266, …` and no `firmware updates disabled`.

- [ ] **Step 3: Flash sensor 253, then verify**

After flashing (OTA part 2/3), wait for one wake (≤ 5 min), then check:

```bash
ssh pi@raspi-053 'journalctl -u ltl-bridge --since -10min --no-pager | grep -c ignored'
```

Expected `0`. The Flux query from Task 9 Step 4 with `r.room == "253"` must show a `fw` value equal to the flashed version. The `awake` of the newest point stays around 1300 ms. A much higher value would mean the reply is not accepted by the sensor.

- [ ] **Step 4: Rollback, if needed**

```bash
ssh pi@raspi-053 'sudo systemctl disable --now ltl-bridge && sudo systemctl enable --now ltl-udp-bridge'
```

The Python bridge only works with the old 9-field firmware. Rolling back the bridge alone doesn't help a reflashed sensor.

- [ ] **Step 5: Log and README of raspi-053**

- `~/dev/raspi-053/ARBEITSLOG.md`: a dated entry about the switch, with the commands and the checks.
- `~/dev/raspi-053/README.md`: in the services row, replace "LTL-Bridge UDP 1885" with "LTL-Bridge (`ltl-bridge`, Go) UDP 1885 · Firmware HTTP 8266".

Leave ioBroker's MQTT adapter alone, it serves other devices. Switching off the obsolete ioBroker `influxdb.0` logging for rooms 250–252 is optional and only with the user's OK.

---

### Task 11: School cut-over and removal of the Python bridge (later)

**Precondition:** the school's sensors are migrated to the new firmware (spec *Migration*). Done by whoever has access to the school host.

- [ ] **Step 1:** Install and switch as in Tasks 8–10. Use the school's org and bucket in `/etc/ltl/bridge.env`. Then stop the broker: `sudo systemctl disable --now mosquitto`.
- [ ] **Step 2:** Remove the Python bridge from the repository:

```bash
git rm bridge/ltl_udp_bridge.py bridge/test_ltl_udp_bridge.py
grep -rn "ltl_udp_bridge\|paho" README.md CLAUDE.md
```

Expected after editing: no hits. Update the `CLAUDE.md` line "UDP → MQTT bridge (`bridge/ltl_udp_bridge.py`)" to "`ltl-bridge` (`bridge/go/`) — UDP → InfluxDB, firmware updates".

- [ ] **Step 3: Commit**

```bash
git add -A bridge README.md CLAUDE.md
git commit -m "chore(bridge): remove the Python bridge, ltl-bridge runs everywhere"
```

---

## Self-review against the spec

- **Spec 1:** replies `OK`/`UPD` (Tasks 4, 7); fixed URL `/fw/ltl.bin` serving the manifest file (Task 6); the slot is freed when the new `fw` arrives (Task 4).
- **Spec 2c:** 10-field datagram, `fw` required, invalid → no reply (Tasks 1, 7).
- **Spec 4a:**
  - Go binary, cross-compiled, one systemd unit (Task 8)
  - no MQTT (whole plan)
  - parser rules kept and adapted, InfluxDB layout plus `fw` (Task 1)
  - parser tests ported to `go test` (Task 1)
- **Spec 4b:** reply before the spool, `/var/lib/ltl/spool`, retry every 10 s, 100 MB cap dropping the oldest lines with a log line (Tasks 2, 7).
- **Spec 4c:** manifest/state files, `GET /fw/ltl.bin`, signature check matching `signing.py` with `rejected` event, `PUT /admin/rollout` with resume (Tasks 3, 4, 6).
- **Spec 4d:** 5 per site, 1 per AP, 60 s release, RSSI/battery rules, 3 attempts, canary → 10 % → rest, halt after 2 failures (old version, or 15 min silent) (Tasks 4, 5).
- **Spec 6:** `fw` field (Task 1); `ltl_ota` with `offered`, `started`, `succeeded`, `failed`, `rejected`, `halted` (Tasks 4, 6). The dashboard and alerts are out of scope, see Decision 16.
- **Migration:**
  - Go bridge replaces the Python bridge (Tasks 9–10)
  - Mosquitto stopped at the school (Task 11)
  - ioBroker logging for rooms 250–252 only with the user's OK (Task 10, Step 5)
