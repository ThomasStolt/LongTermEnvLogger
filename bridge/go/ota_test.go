package main

import (
	"fmt"
	"os"
	"path/filepath"
	"strconv"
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
	o := LoadOTA(t.TempDir(), &k.PublicKey, 772, func(l string) { *events = append(*events, l) })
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
	if got := o.Decide(reading(253, "AA", oldFW), "x", t0); got != replyUpdate {
		t.Fatal(got)
	}
	if got := o.Decide(reading(253, "AA", oldFW), "x", t0.Add(time.Second)); got != replyUpdate {
		t.Fatal("a resend within the slot gets UPD again, got", got)
	}
	if got := o.Decide(reading(253, "AA", targetFW), "x", t0.Add(20*time.Second)); got != "OK" {
		t.Fatal(got)
	}
	for _, want := range []string{
		`ltl_ota,room=253 event="queued",version="5.2.0+cd34ef5",attempt=0i 1765900000000000000`,
		`ltl_ota,room=253 event="offered",version="5.2.0+cd34ef5",attempt=1i 1765900000000000001`, // 1 ns after queued: no event overwrites another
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
	if o.Decide(weak, "x", t0) != "OK" || o.Decide(low, "x", t0) != "OK" || o.Decide(good, "x", t0) != replyUpdate {
		t.Fatal("RSSI must be better than -75 and ADC at least 772")
	}
}

func TestSlotsPerAccessPointAndSite(t *testing.T) {
	o, _ := newTestOTA(t)
	o.SetRollout(Rooms{List: []int{1, 2, 3, 4, 5, 6, 7}}, t0)
	if o.Decide(reading(1, "AA", oldFW), "x", t0) != replyUpdate || o.Decide(reading(2, "AA", oldFW), "x", t0) != "OK" {
		t.Fatal("only one update per access point at a time")
	}
	for room, ap := range map[int]string{3: "B", 4: "C", 5: "D", 6: "E"} {
		if got := o.Decide(reading(room, ap, oldFW), "x", t0); got != replyUpdate {
			t.Fatalf("room %d: %s", room, got)
		}
	}
	if o.Decide(reading(7, "F", oldFW), "x", t0) != "OK" {
		t.Fatal("at most 5 updates on the site at a time")
	}
	if o.Decide(reading(2, "AA", oldFW), "x", t0.Add(61*time.Second)) != replyUpdate {
		t.Fatal("the slot of room 1 is free after 60 s")
	}
}

func TestFailuresHaltAndThreeAttempts(t *testing.T) {
	o, events := newTestOTA(t)
	o.SetRollout(Rooms{List: []int{253}}, t0)
	at := func(m int) time.Time { return t0.Add(time.Duration(m) * time.Minute) }
	o.Decide(reading(253, "AA", oldFW), "x", at(0)) // attempt 1
	if o.Decide(reading(253, "AA", oldFW), "x", at(5)) != replyUpdate {
		t.Fatal("first failure: next attempt right away")
	} // attempt 2
	if o.Decide(reading(253, "AA", oldFW), "x", at(10)) != "OK" {
		t.Fatal("second failure in the wave halts the rollout")
	}
	if !hasEvent(*events, `event="halted"`) {
		t.Fatal("halted event missing")
	}
	o.SetRollout(Rooms{List: []int{253}}, at(11)) // resume
	if o.Decide(reading(253, "AA", oldFW), "x", at(15)) != replyUpdate {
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
	o.Tick(t0.Add(29 * time.Minute)) // 30 min: at a 50 % arrival rate, 15 min (3 wakes) were lost in 1 of 8 updates
	if hasEvent(*events, `event="failed"`) {
		t.Fatal("too early")
	}
	o.Tick(t0.Add(31 * time.Minute))
	if !hasEvent(*events, `ltl_ota,room=253 event="failed"`) {
		t.Fatal("no datagram for 30 min after UPD is a failure")
	}
}

// The update worked but every datagram for 30 min was lost: the first one with the new version still counts as success.
func TestLateSuccessAfterSilence(t *testing.T) {
	o, events := newTestOTA(t)
	o.SetRollout(Rooms{List: []int{253}}, t0)
	o.Decide(reading(253, "AA", oldFW), "x", t0)
	o.Tick(t0.Add(31 * time.Minute))
	if o.st.WaveFailures != 1 {
		t.Fatal("silence must count as a failure first")
	}
	o.Decide(reading(253, "AA", targetFW), "x", t0.Add(35*time.Minute))
	if !hasEvent(*events, `ltl_ota,room=253 event="succeeded",version="5.2.0+cd34ef5",attempt=1i`) || o.st.WaveFailures != 0 {
		t.Fatalf("late success not recorded (failures %d): %q", o.st.WaveFailures, *events)
	}
	o.Decide(reading(253, "AA", targetFW), "x", t0.Add(40*time.Minute))
	if countEvents(*events, `event="succeeded"`) != 1 {
		t.Fatalf("success written twice: %q", *events)
	}
}

func TestStatePersists(t *testing.T) {
	o, _ := newTestOTA(t)
	o.SetRollout(Rooms{List: []int{253}}, t0)
	o.Decide(reading(253, "AA", oldFW), "10.0.0.253", t0)
	again := LoadOTA(o.Dir, o.Pub, 772, nil)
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

func TestPendingOfferFromTheFutureExpires(t *testing.T) {
	o, events := newTestOTA(t)
	o.SetRollout(Rooms{List: []int{253}}, t0)
	o.Decide(reading(253, "AA", oldFW), "x", t0)
	o.st.Rooms[253].LastOffer = t0.Add(time.Hour) // clock restarted behind state.json
	o.Tick(t0.Add(time.Minute))
	if !hasEvent(*events, `ltl_ota,room=253 event="failed"`) || o.st.Rooms[253].Pending {
		t.Fatal("a negative age must not keep the room pending")
	}
	// the same on the Decide path: a future offer is not a resend within the slot
	rs := o.st.Rooms[253]
	rs.Pending, rs.LastOffer, o.st.WaveFailures, o.st.Status = true, t0.Add(time.Hour), 0, "running"
	*events = nil
	o.Decide(reading(253, "AA", oldFW), "x", t0.Add(2*time.Minute))
	if !hasEvent(*events, `event="failed"`) {
		t.Fatal("future offer must count as failed, not as a resend")
	}
}

func TestResendWhileHaltedGetsOK(t *testing.T) {
	o, _ := newTestOTA(t)
	o.SetRollout(Rooms{List: []int{253, 254}}, t0)
	o.Decide(reading(253, "AA", oldFW), "x", t0)
	o.st.Status = "halted"
	if got := o.Decide(reading(253, "AA", oldFW), "x", t0.Add(time.Second)); got != "OK" {
		t.Fatal("halted: resend must get OK, got", got)
	}
}

func TestReleaseAndRolloutReturnSaveErrors(t *testing.T) {
	k := testKey(t)
	o := LoadOTA(t.TempDir(), &k.PublicKey, 772, nil)
	img := signLikeSigningPy(t, k, []byte("x"))
	if err := o.Release(targetFW, img, t0); err != nil { // so SetRollout fails on the write, not on "no release"
		t.Fatal(err)
	}
	if err := os.Chmod(o.Dir, 0o500); err != nil {
		t.Skip(err)
	}
	defer os.Chmod(o.Dir, 0o700)
	if f, err := os.Create(filepath.Join(o.Dir, "probe")); err == nil {
		f.Close()
		t.Skip("directory still writable (root?)")
	}
	if o.Release("5.3.0+aaaaaaa", img, t0) == nil {
		t.Error("Release must fail when nothing can be written")
	}
	if o.SetRollout(Rooms{List: []int{1}}, t0) == nil {
		t.Error("SetRollout must fail when state.json cannot be written")
	}
}

func TestRolloutToAllRunsTwoWaves(t *testing.T) {
	o, _ := newTestOTA(t)
	for room := 1; room <= 20; room++ { // the bridge knows 20 rooms on the old version
		o.Decide(reading(room, fmt.Sprintf("AP%02d", room), oldFW), "x", t0)
	}
	o.SetRollout(Rooms{All: true}, t0)
	var wave1 []int
	for room := 1; room <= 20; room++ {
		if o.Decide(reading(room, fmt.Sprintf("AP%02d", room), oldFW), "x", t0) == replyUpdate {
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
		if o.Decide(reading(room, fmt.Sprintf("AP%02d", room), oldFW), "x", later) == replyUpdate {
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

// Ruling A: a wave-1 room on its last attempt is not finished while that attempt is pending.
func TestWaveTwoWaitsForPendingLastAttempt(t *testing.T) {
	o, _ := newTestOTA(t)
	for room := 1; room <= 20; room++ {
		o.Decide(reading(room, fmt.Sprintf("AP%02d", room), oldFW), "x", t0)
	}
	o.SetRollout(Rooms{All: true}, t0)
	var wave1 []int
	for room, rs := range o.st.Rooms {
		if rs.Wave == 1 {
			wave1 = append(wave1, room)
		}
	}
	a, b := wave1[0], wave1[1]
	ra := o.st.Rooms[a]
	ra.Attempts, ra.Pending, ra.LastOffer = maxAttempts, true, t0
	o.Decide(reading(b, "BB", oldFW), "x", t0) // UPD
	o.Decide(reading(b, "BB", targetFW), "x", t0.Add(10*time.Second))
	if o.st.Wave != 1 {
		t.Fatal("wave 2 must wait while room", a, "has its last attempt pending")
	}
	o.Decide(reading(a, "AA", targetFW), "x", t0.Add(20*time.Second))
	if o.st.Wave != 2 {
		t.Fatal("wave 2 starts once the last attempt succeeded")
	}
}

// Ruling B: rooms silent for staleAfter stay out of wave 1 and do not block wave 2.
func TestStaleRoomsLeaveWaveOne(t *testing.T) {
	o, _ := newTestOTA(t)
	for room := 1; room <= 19; room++ {
		o.Decide(reading(room, "A", oldFW), "x", t0)
	}
	now := t0.Add(staleAfter + time.Hour)
	o.Decide(reading(20, "A", oldFW), "x", now)
	o.SetRollout(Rooms{All: true}, now)
	for room, rs := range o.st.Rooms {
		if (rs.Wave == 1) != (room == 20) {
			t.Fatalf("only the live room 20 is in wave 1, room %d has wave %d", room, rs.Wave)
		}
	}
}

func TestStaleWaveOneRoomDoesNotBlockWaveTwo(t *testing.T) {
	o, _ := newTestOTA(t)
	for room := 1; room <= 20; room++ {
		o.Decide(reading(room, "A", oldFW), "x", t0)
	}
	o.SetRollout(Rooms{All: true}, t0)
	o.Tick(t0.Add(staleAfter - time.Hour))
	if o.st.Wave != 1 {
		t.Fatal("rooms seen within 24 h still block wave 2")
	}
	o.Tick(t0.Add(staleAfter + time.Hour))
	if o.st.Wave != 2 {
		t.Fatal("dead wave-1 rooms must not block wave 2")
	}
}

func TestLoadTreatsMissingLastSeenAsNow(t *testing.T) {
	dir := t.TempDir()
	os.WriteFile(filepath.Join(dir, "state.json"), []byte(`{"status":"running","rooms":{"7":{"fw":"x"}}}`), 0o644)
	o := LoadOTA(dir, nil, 772, nil)
	if time.Since(o.st.Rooms[7].LastSeen) > time.Minute {
		t.Fatal("a room without last_seen counts as seen at load time")
	}
}

// A wave-1 room whose readings never qualify (low battery, weak signal) is never offered; it must not block wave 2.
func TestIneligibleWaveOneRoomDoesNotBlockWaveTwo(t *testing.T) {
	o, _ := newTestOTA(t)
	for room := 1; room <= 20; room++ {
		o.Decide(reading(room, fmt.Sprintf("AP%02d", room), oldFW), "x", t0)
	}
	o.SetRollout(Rooms{All: true}, t0)
	var wave1 []int
	for room, rs := range o.st.Rooms {
		if rs.Wave == 1 {
			wave1 = append(wave1, room)
		}
	}
	a, b := wave1[0], wave1[1]
	low := reading(a, "AA", oldFW)
	low.ADC = 700
	if o.Decide(low, "x", t0) != "OK" {
		t.Fatal("low battery gets OK")
	}
	o.Decide(reading(b, "BB", oldFW), "x", t0) // UPD
	o.Decide(reading(b, "BB", targetFW), "x", t0.Add(10*time.Second))
	if o.st.Wave != 2 {
		t.Fatal("low-battery wave-1 room", a, "must not block wave 2")
	}
}

func TestWaveOneOnlyFromEligibleRooms(t *testing.T) {
	o, _ := newTestOTA(t)
	for room := 1; room <= 20; room++ {
		r := reading(room, "A", oldFW)
		if room != 20 {
			r.ADC = 700
		}
		o.Decide(r, "x", t0)
	}
	o.SetRollout(Rooms{All: true}, t0)
	for room, rs := range o.st.Rooms {
		if (rs.Wave == 1) != (room == 20) {
			t.Fatalf("only the eligible room 20 is in wave 1, room %d has wave %d", room, rs.Wave)
		}
	}
}

func TestEventTimestampsStrictlyIncrease(t *testing.T) {
	o, events := newTestOTA(t)
	*events = nil
	o.event(253, "failed", targetFW, 1, t0)
	o.event(0, "halted", targetFW, 0, t0)
	o.event(253, "offered", targetFW, 2, t0.Add(-time.Second)) // clock stepped back
	var ts []int64
	for _, e := range *events {
		f := strings.Fields(e)
		v, _ := strconv.ParseInt(f[len(f)-1], 10, 64)
		ts = append(ts, v)
	}
	if ts[0] != t0.UnixNano() || ts[1] <= ts[0] || ts[2] <= ts[1] {
		t.Fatalf("ltl_ota timestamps must be ns and strictly increasing: %v", ts)
	}
}

func TestLoadResetsPendingLastOffer(t *testing.T) {
	dir := t.TempDir()
	os.WriteFile(filepath.Join(dir, "state.json"), []byte(`{"status":"running","rooms":{"7":{"fw":"x","pending":true,"last_offer":"2020-01-01T00:00:00Z"}}}`), 0o644)
	o := LoadOTA(dir, nil, 772, nil)
	if time.Since(o.st.Rooms[7].LastOffer) > time.Minute {
		t.Fatal("a pending offer counts from load time (no RTC on the Pi)")
	}
}

func TestCorruptStateFallsBackToDataBridge(t *testing.T) {
	o, _ := newTestOTA(t)
	o.SetRollout(Rooms{List: []int{253}}, t0)
	os.WriteFile(filepath.Join(o.Dir, "state.json"), []byte(`{"status":`), 0o644)
	again := LoadOTA(o.Dir, o.Pub, 772, nil)
	if again.Pub != nil {
		t.Fatal("a corrupt state.json disables updates")
	}
	if got := again.Decide(reading(253, "AA", oldFW), "x", t0); got != "OK" {
		t.Fatal("bridge must still answer OK, got", got)
	}
	if _, err := os.Stat(filepath.Join(o.Dir, "state.json.bad")); err != nil {
		t.Fatal("corrupt state.json must be moved aside:", err)
	}
}

func countEvents(events []string, want string) int {
	n := 0
	for _, e := range events {
		if strings.Contains(e, want) {
			n++
		}
	}
	return n
}

// "queued" marks every room a rollout covers that is not on the release yet, so pending updates show before the first wake.
func TestRolloutQueuesRooms(t *testing.T) {
	o, events := newTestOTA(t)
	o.Decide(reading(1, "AA", oldFW), "x", t0)
	o.Decide(reading(2, "BB", targetFW), "x", t0)
	o.Decide(reading(3, "CC", oldFW), "x", t0)
	o.SetRollout(Rooms{List: []int{1, 2, 4}}, t0)
	want := map[string]int{"room=001": 1, "room=002": 0, "room=003": 0, "room=004": 1}
	for room, n := range want {
		if got := countEvents(*events, room+` event="queued",version="5.2.0+cd34ef5"`); got != n {
			t.Errorf("canary: %s queued %d times, want %d: %q", room, got, n, *events)
		}
	}
	o.SetRollout(Rooms{All: true}, t0.Add(time.Second))
	want = map[string]int{"room=001": 2, "room=002": 0, "room=003": 1, "room=004": 1} // "all" covers known rooms only
	for room, n := range want {
		if got := countEvents(*events, room+` event="queued"`); got != n {
			t.Errorf("all: %s queued %d times, want %d: %q", room, got, n, *events)
		}
	}
}

// A room the rollout covers but whose signal or battery is too weak gets one "deferred-…" event per release, not one per wake.
func TestDeferredOncePerRelease(t *testing.T) {
	o, events := newTestOTA(t)
	o.SetRollout(Rooms{List: []int{1, 2}}, t0)
	weak := reading(1, "AA", oldFW)
	weak.RSSI = -80
	low := reading(2, "BB", oldFW)
	low.ADC = 700
	other := reading(3, "CC", oldFW) // not in the rollout
	other.RSSI = -80
	for i := 0; i < 3; i++ {
		at := t0.Add(time.Duration(i) * 5 * time.Minute)
		o.Decide(weak, "x", at)
		o.Decide(low, "x", at)
		o.Decide(other, "x", at)
	}
	if countEvents(*events, `room=001 event="deferred-signal",version="5.2.0+cd34ef5"`) != 1 ||
		countEvents(*events, `room=002 event="deferred-battery"`) != 1 || countEvents(*events, `room=003`) != 0 {
		t.Fatalf("%q", *events)
	}
	k := testKey(t) // a new release defers again
	o.Pub = &k.PublicKey
	if err := o.Release("5.3.0", signLikeSigningPy(t, k, []byte("image2")), t0.Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	o.SetRollout(Rooms{List: []int{1}}, t0.Add(time.Hour))
	o.Decide(weak, "x", t0.Add(2*time.Hour))
	if countEvents(*events, `room=001 event="deferred-signal",version="5.3.0"`) != 1 {
		t.Fatalf("%q", *events)
	}
}
