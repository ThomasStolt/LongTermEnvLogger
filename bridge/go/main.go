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
	httpAddr := flag.String("http", ":8266", "HTTP address for /fw/<room>.bin and /admin/*")
	fwDir := flag.String("fw-dir", "/opt/ltl/fw", "public.key, images, manifest.json, state.json")
	spoolPath := flag.String("spool", "/var/lib/ltl/spool", "measurements waiting for InfluxDB")
	influxURL := flag.String("influx-url", "http://localhost:8086", "InfluxDB 2 base URL; token in $INFLUX_TOKEN")
	org := flag.String("influx-org", "", "InfluxDB organisation")
	bucket := flag.String("influx-bucket", "ltl", "InfluxDB bucket")
	minADC := flag.Int("update-min-adc", 772, "lowest battery ADC value that may update (~3.7 V; calibrate per board)")
	flag.Parse()
	log.SetFlags(0) // journald adds the time

	token := os.Getenv("INFLUX_TOKEN")
	if *org == "" || *bucket == "" || token == "" {
		log.Fatal("-influx-org, -influx-bucket and $INFLUX_TOKEN must all be set")
	}
	var pub *rsa.PublicKey
	b, err := os.ReadFile(filepath.Join(*fwDir, "public.key"))
	if err == nil {
		pub, err = LoadPublicKey(b)
	}
	switch {
	case os.IsNotExist(err):
		log.Printf("no public.key in %s: firmware updates disabled", *fwDir)
	case err != nil:
		pub = nil
		log.Printf("ERROR: public.key: %v -- FIRMWARE UPDATES DISABLED, bridging data only", err)
	}
	spool := &Spool{Path: *spoolPath, Max: 100 << 20}
	ota := LoadOTA(*fwDir, pub, *minADC, func(l string) {
		if err := spool.Append(l); err != nil {
			log.Print("spool: ", err)
		}
	})
	write := InfluxWriter(*influxURL, *org, *bucket, token)
	go every(10*time.Second, func() {
		if err := spool.Flush(write); err != nil {
			log.Print("InfluxDB: ", err, " (kept in the spool)")
		}
	})
	go every(time.Minute, func() { ota.Tick(time.Now()) })
	srv := &http.Server{
		Addr:              *httpAddr,
		Handler:           ota.Handler(os.Getenv("LTL_ADMIN_TOKEN")),
		ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout:       60 * time.Second, // 2 MB uploads on a LAN
		WriteTimeout:      60 * time.Second,
		IdleTimeout:       120 * time.Second,
	}
	go func() { // without HTTP the sensors still get OK; only downloads and the admin API are gone
		log.Print("ERROR: HTTP: ", srv.ListenAndServe(), " -- firmware downloads and /admin unavailable, UDP keeps running")
	}()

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
