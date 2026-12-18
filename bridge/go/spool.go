package main

import (
	"bytes"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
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
		data, err := s.headLocked()
		s.mu.Unlock()
		if os.IsNotExist(err) || (err == nil && len(data) == 0) {
			return nil
		}
		if err != nil {
			return err
		}
		n := bytes.LastIndexByte(data, '\n') + 1 // Append writes whole lines under the lock
		if n == 0 {
			n = len(data) // ponytail: a single line > 1 MB cannot come from a 512-byte datagram
		}
		if err := write(data[:n]); err != nil {
			return err
		}
		s.mu.Lock()
		cur, err := os.ReadFile(s.Path) // lines appended meanwhile stay behind the sent ones
		if err == nil {
			// ponytail: rewrites the rest per 1 MB chunk, O(n²) while draining a big backlog; fine at ~1 MB/day
			err = replaceFile(s.Path, cur[min(n, len(cur)):])
		}
		s.mu.Unlock()
		if err != nil {
			return err
		}
	}
}

// headLocked returns up to flushChunk bytes from the start of the spool. Over Max it first drops the
// oldest lines down to 90 % of Max, so the next trim is far away instead of at the next flush.
func (s *Spool) headLocked() ([]byte, error) {
	if fi, err := os.Stat(s.Path); err != nil {
		return nil, err
	} else if fi.Size() > s.Max {
		if err := s.trimLocked(); err != nil {
			return nil, err
		}
	}
	f, err := os.Open(s.Path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	b := make([]byte, flushChunk)
	n, err := io.ReadFull(f, b)
	if err == io.EOF || err == io.ErrUnexpectedEOF {
		err = nil
	}
	return b[:n], err
}

// trimLocked keeps the newest lines that fit into 90 % of Max.
func (s *Spool) trimLocked() error {
	data, err := os.ReadFile(s.Path)
	if err != nil {
		return err
	}
	var keep []byte
	if cut := len(data) - int(s.Max*9/10); cut <= 0 {
		keep = data
	} else if i := bytes.IndexByte(data[cut:], '\n'); i >= 0 {
		keep = data[cut+i+1:]
	}
	log.Printf("spool over %d bytes: dropped the oldest %d lines", s.Max, bytes.Count(data[:len(data)-len(keep)], []byte("\n")))
	return replaceFile(s.Path, keep)
}

// replaceFile writes b to path atomically and durably: file synced before the rename, directory after.
func replaceFile(path string, b []byte) error {
	tmp := path + ".tmp"
	f, err := os.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o644)
	if err != nil {
		return err
	}
	_, err = f.Write(b)
	if serr := f.Sync(); err == nil {
		err = serr
	}
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		err = os.Rename(tmp, path)
	}
	if err != nil {
		return err
	}
	d, err := os.Open(filepath.Dir(path))
	if err != nil {
		return err
	}
	defer d.Close()
	return d.Sync()
}

// InfluxWriter returns a write function for InfluxDB 2 (/api/v2/write, precision ns).
func InfluxWriter(base, org, bucket, token string) func([]byte) error {
	endpoint := base + "/api/v2/write?" + url.Values{"org": {org}, "bucket": {bucket}, "precision": {"ns"}}.Encode()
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
		case (resp.StatusCode == http.StatusBadRequest || resp.StatusCode == http.StatusUnprocessableEntity) &&
			(bytes.Contains(msg, []byte("unable to parse")) || bytes.Contains(msg, []byte("partial write"))):
			// bad lines never become valid; any other 400 (missing org or bucket, ...) is kept and retried
			log.Printf("InfluxDB rejected %d bytes, dropped: %s", len(body), msg)
			return nil
		default:
			return fmt.Errorf("InfluxDB %s: %s", resp.Status, msg)
		}
	}
}
