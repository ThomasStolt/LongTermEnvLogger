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
