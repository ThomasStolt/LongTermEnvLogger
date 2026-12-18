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

// replyUpdate tells the sensor to fetch /fw/<room>.bin. The firmware installs only on exactly this reply;
// any other reply is a plain acknowledgement to it.
const replyUpdate = "OK;UPDATE"

// Rollout rules, spec section 4d.
const (
	slotsSite    = 5
	slotsPerAP   = 1 // spec: 1–2 per access point; 1 to start with
	slotTimeout  = 60 * time.Second
	minRSSI      = -75 // an update needs an RSSI better than this
	maxAttempts  = 3
	silentLimit  = 15 * time.Minute // no datagram this long after replyUpdate = failed
	haltFailures = 2                // failures within one wave stop the rollout
	staleAfter   = 24 * time.Hour   // a room silent this long is dead for wave logic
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
	Pending   bool      `json:"pending"`  // got replyUpdate, outcome not known yet
	Wave      int       `json:"wave"`     // 1 or 2 while rooms is "all"
	Eligible  bool      `json:"eligible"` // last reading had RSSI and battery for an update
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

// OTA decides OK or replyUpdate per datagram. manifest.json and state.json in Dir survive restarts.
type OTA struct {
	mu     sync.Mutex
	Dir    string
	Pub    *rsa.PublicKey // nil: updates disabled
	MinADC int
	Event  func(line string) // ltl_ota lines, spooled to InfluxDB
	m      Manifest
	st     State
	slots  map[int]slot
	last   time.Time // last ltl_ota timestamp; events are strictly increasing so none overwrites another
}

// LoadOTA never fails: if manifest.json or state.json cannot be loaded, the bridge runs as a pure
// data bridge (updates disabled, fresh state) and a corrupt file is moved aside to <name>.bad.
func LoadOTA(dir string, pub *rsa.PublicKey, minADC int, event func(string)) *OTA {
	fresh := func() (Manifest, State) { return Manifest{}, State{Status: "running", Rooms: map[int]*RoomState{}} }
	o := &OTA{Dir: dir, Pub: pub, MinADC: minADC, Event: event, slots: map[int]slot{}}
	o.m, o.st = fresh()
	for name, v := range map[string]any{"manifest.json": &o.m, "state.json": &o.st} {
		path := filepath.Join(dir, name)
		b, err := os.ReadFile(path)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err == nil {
			if err = json.Unmarshal(b, v); err != nil {
				if rerr := os.Rename(path, path+".bad"); rerr != nil {
					log.Printf("ERROR: %s: %v", name, rerr)
				}
				err = fmt.Errorf("corrupt, moved to %s.bad: %w", name, err)
			}
		}
		if err != nil {
			log.Printf("ERROR: %s: %v -- FIRMWARE UPDATES DISABLED, bridging data only", name, err)
			o.Pub = nil
			o.m, o.st = fresh()
			break
		}
	}
	if o.st.Rooms == nil {
		o.st.Rooms = map[int]*RoomState{}
	}
	now := time.Now()
	for _, rs := range o.st.Rooms {
		if rs.LastSeen.IsZero() { // older state.json: count as seen now
			rs.LastSeen = now
		}
		if rs.Pending { // no RTC on the Pi: count a pending offer from now, not from a clock that may jump
			rs.LastOffer = now
		}
	}
	return o
}

// saveLocked writes manifest.json and state.json; Release and SetRollout return its error,
// Decide and Tick log it (a lost write only costs a re-offer after a restart).
func (o *OTA) saveLocked() error {
	var errs []error
	for name, v := range map[string]any{"manifest.json": o.m, "state.json": o.st} {
		b, _ := json.MarshalIndent(v, "", "  ")
		if err := replaceFile(filepath.Join(o.Dir, name), b); err != nil {
			log.Printf("save %s: %v", name, err)
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

// event writes one ltl_ota point; room 0 leaves out the room tag.
func (o *OTA) event(room int, ev, version string, attempt int, now time.Time) {
	if !now.After(o.last) {
		now = o.last.Add(1)
	}
	o.last = now
	tag := ""
	if room > 0 {
		tag = fmt.Sprintf(",room=%03d", room)
	}
	line := fmt.Sprintf(`ltl_ota%s event="%s",version="%s",attempt=%di %d`, tag, ev, version, attempt, now.UnixNano())
	log.Print(line)
	if o.Event != nil {
		o.Event(line)
	}
}

// Decide returns "OK" or replyUpdate for a valid reading that came from ip.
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
	rs.Eligible = r.RSSI > minRSSI && r.ADC >= o.MinADC
	if rs.Pending {
		// d < 0: LastOffer from state.json is ahead of a clock that restarted behind; count it as expired.
		d := now.Sub(rs.LastOffer)
		switch {
		case r.FW == o.m.Version:
			o.finishLocked(r.Room, rs, "succeeded", now)
		case d >= 0 && d < slotTimeout:
			if o.Pub != nil && o.st.Status == "running" {
				return replyUpdate // resend of the datagram that got the offer
			}
			return "OK" // halted or disabled meanwhile; the pending offer fails later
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
	return replyUpdate
}

func (o *OTA) offerableLocked(r Reading, rs *RoomState) bool {
	if o.Pub == nil || o.m.Version == "" || r.FW == o.m.Version || o.st.Status != "running" {
		return false
	}
	if rs.Attempts >= maxAttempts || !rs.Eligible {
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
	o.advanceWaveLocked(now)
	o.saveLocked()
}

// advanceWaveLocked starts wave 2 once every wave-1 room is on target or out of attempts.
// A room is finished when on target, silent for staleAfter, or not pending and out of attempts or
// not eligible (its last reading had too weak a signal or battery, so it would never be offered).
func (o *OTA) advanceWaveLocked(now time.Time) {
	if !o.m.Rooms.All || o.st.Wave != 1 {
		return
	}
	for _, rs := range o.st.Rooms {
		if rs.Wave == 1 && rs.FW != o.m.Version && now.Sub(rs.LastSeen) <= staleAfter &&
			(rs.Pending || rs.Eligible && rs.Attempts < maxAttempts) {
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
		if d := now.Sub(rs.LastOffer); rs.Pending && (d > silentLimit || d < 0) { // d < 0: clock behind state.json
			o.finishLocked(room, rs, "failed", now)
		}
	}
	if w := o.st.Wave; w == 1 { // dead wave-1 rooms may have been the last blockers
		if o.advanceWaveLocked(now); o.st.Wave != w {
			o.saveLocked()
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
	return o.saveLocked()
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
			if rs.FW != o.m.Version && rs.Eligible && rs.Attempts < maxAttempts && now.Sub(rs.LastSeen) <= staleAfter {
				todo = append(todo, room)
			}
		}
		rand.Shuffle(len(todo), func(i, j int) { todo[i], todo[j] = todo[j], todo[i] })
		for _, room := range todo[:(len(todo)+9)/10] { // first wave: 10 %, rounded up (integer math, no float surprises)
			o.st.Rooms[room].Wave = 1
		}
		o.st.Wave = 1
		o.advanceWaveLocked(now) // nothing to do in wave 1: straight to wave 2
	}
	return o.saveLocked()
}
