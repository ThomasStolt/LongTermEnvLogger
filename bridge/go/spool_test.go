package main

import (
	"errors"
	"fmt"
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

// Trimming must leave headroom, or every flush after the first trim rewrites the whole spool again.
func TestSpoolTrimLeavesHeadroom(t *testing.T) {
	s := &Spool{Path: filepath.Join(t.TempDir(), "spool"), Max: 100}
	for i := 0; i < 20; i++ { // 20 lines of 6 bytes = 120 bytes
		s.Append(fmt.Sprintf("l%04d", i))
	}
	down := errors.New("down")
	s.Flush(func([]byte) error { return down }) // trims
	s.Append("l0020")
	s.Append("l0021")
	before, _ := os.ReadFile(s.Path)
	s.Flush(func([]byte) error { return down })
	after, _ := os.ReadFile(s.Path)
	if len(after) > 100 || string(before) != string(after) {
		t.Fatalf("a few lines after a trim must not trim again:\n%q\n%q", before, after)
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
	status, reply := http.StatusNoContent, ""
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotQuery, gotAuth = r.URL.RawQuery, r.Header.Get("Authorization")
		b, _ := io.ReadAll(r.Body)
		gotBody = string(b)
		w.WriteHeader(status)
		io.WriteString(w, reply)
	}))
	defer srv.Close()
	write := InfluxWriter(srv.URL, "iobroker", "iobroker/autogen", "tok")
	if err := write([]byte("x 1\n")); err != nil {
		t.Fatal(err)
	}
	if gotAuth != "Token tok" || gotBody != "x 1\n" || gotQuery != "bucket=iobroker%2Fautogen&org=iobroker&precision=ns" {
		t.Fatal(gotQuery, gotAuth, gotBody)
	}
	status = http.StatusServiceUnavailable
	if err := write([]byte("x 1\n")); err == nil {
		t.Fatal("503 must keep the lines in the spool")
	}
	status, reply = http.StatusBadRequest, `{"code":"invalid","message":"unable to parse 'x 1': missing fields"}`
	if err := write([]byte("x 1\n")); err != nil {
		t.Fatal("unparsable lines are dropped, they never become valid")
	}
	status, reply = http.StatusUnprocessableEntity, `{"code":"unprocessable entity","message":"failure writing points to database: partial write: field type conflict"}`
	if err := write([]byte("x 1\n")); err != nil {
		t.Fatal("a partial write is dropped")
	}
	status, reply = http.StatusBadRequest, `{"code":"invalid","message":"organization name \"\" not found"}`
	if err := write([]byte("x 1\n")); err == nil {
		t.Fatal("a 400 for a config error must keep the lines in the spool")
	}
}
