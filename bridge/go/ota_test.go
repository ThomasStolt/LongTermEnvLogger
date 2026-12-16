package main

import (
	"os"
	"path/filepath"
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
	o, err := LoadOTA(t.TempDir(), &k.PublicKey, 772, nil)
	if err != nil {
		t.Fatal(err)
	}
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
