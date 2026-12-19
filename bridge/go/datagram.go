// Command ltl-bridge receives LongTermEnvLogger datagrams over UDP, answers OK or OK;UPDATE at once,
// spools the measurements to InfluxDB and serves signed firmware updates.
package main

import (
	"fmt"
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

var numRe = regexp.MustCompile(`^-?[0-9]+(\.[0-9]+)?$`)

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
		Pinned: num(f[5], 0, 32), RSSI: num(f[6], -120, 0), Channel: num(f[8], 1, 14), Temp: f[1], Hum: f[2]}
	if err != nil {
		return Reading{}, err
	}
	if r.Pinned%10 > 2 { // 0/1/2, +10 IP re-applied, +20 second send round
		return Reading{}, fmt.Errorf("bad pinned %d", r.Pinned)
	}
	for _, v := range []string{r.Temp, r.Hum} {
		if v == "" {
			continue
		}
		if !numRe.MatchString(v) { // plain decimals only: no NaN, Inf, hex floats, exponents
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

// LineProtocol is the InfluxDB line for r, received at t: whole seconds in ns (the spool is written
// with precision ns), so a sensor resend within the same second overwrites the same point.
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
		r.ADC, r.Awake, r.Pinned, r.RSSI, r.BSSID, r.Channel, r.FW, t.Unix()*1e9)
	return b.String()
}
