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
