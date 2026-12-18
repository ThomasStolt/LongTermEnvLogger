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
	ota := LoadOTA(t.TempDir(), &k.PublicKey, 772, func(l string) { spool.Append(l) })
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
	// the exact reply the deployed firmware installs on (anything else counts as a plain OK)
	if got, err := send("253;21.04;40.5;845;1290;1;-51;788A20D17751;1;" + oldFW); got != "OK;UPDATE" {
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
