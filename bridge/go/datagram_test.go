package main

import (
	"fmt"
	"strings"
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

// pinned = 0/1/2, +10 (IP re-applied), +20 (second send round), +30 (both); same set as the Python bridge.
func TestPinnedValues(t *testing.T) {
	for p := 0; p <= 40; p++ {
		_, err := ParseDatagram([]byte(fmt.Sprintf("101;21.4;45.2;712;380;%d;-67;F09FC2A1B2C3;6;5.1.0", p)))
		if want := p <= 32 && p%10 <= 2; (err == nil) != want {
			t.Errorf("pinned %d: err %v, want accepted=%v", p, err, want)
		}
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
		"101;0x1p-2;45.2;712;380;1;-67;F09FC2A1B2C3;6;5.1.0",               // hex float temp: InfluxDB answers 400
		"101;21.4;0x1_0p0;712;380;1;-67;F09FC2A1B2C3;6;5.1.0",              // hex float hum
		"101;21.4;4x;712;380;1;-67;F09FC2A1B2C3;6;5.1.0",                   // bad hum
		"101;Inf;45.2;712;380;1;-67;F09FC2A1B2C3;6;5.1.0",                  // Inf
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
	want := `ltl,room=253 temp=21.04,hum=40.5,volt=845i,awake=1290i,pinned=1i,rssi=-51i,bssid="78:8A:20:D1:77:51",channel=1i,fw="5.1.0+ab12cd3" 1765900000000000000`
	if got := r.LineProtocol(time.Unix(1765900000, 0)); got != want {
		t.Fatalf("\n got %s\nwant %s", got, want)
	}
	r, _ = ParseDatagram([]byte("7;;;690;1200;0;-60;F09FC2A1B2C3;6;5.1.0"))
	want = `ltl,room=007 volt=690i,awake=1200i,pinned=0i,rssi=-60i,bssid="F0:9F:C2:A1:B2:C3",channel=6i,fw="5.1.0" 1000000000`
	if got := r.LineProtocol(time.Unix(1, 0)); got != want {
		t.Fatalf("\n got %s\nwant %s", got, want)
	}
	// whole seconds in ns, so a resend in the same second overwrites the same point
	at := time.Date(2026, 12, 16, 12, 0, 0, 7e8, time.UTC)
	if got := r.LineProtocol(at); !strings.HasSuffix(got, fmt.Sprintf(" %d", at.Truncate(time.Second).UnixNano())) {
		t.Fatal("12:00:00.7 must be stored as 12:00:00:", got)
	}
}
