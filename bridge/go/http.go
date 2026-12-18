package main

import (
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// Handler serves the firmware download and the admin API on one port (8266).
// An empty token disables the admin API.
func (o *OTA) Handler(token string) http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("/fw/", o.serveFirmware)
	mux.HandleFunc("/admin/release", admin(token, o.handleRelease))
	mux.HandleFunc("/admin/rollout", admin(token, o.handleRollout))
	return mux
}

func admin(token string, next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if token == "" || subtle.ConstantTimeCompare([]byte(r.Header.Get("Authorization")), []byte("Bearer "+token)) != 1 {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		if r.Method != http.MethodPut {
			http.Error(w, "use PUT", http.StatusMethodNotAllowed)
			return
		}
		next(w, r)
	}
}

// failCode maps disk errors (manifest/image could not be saved) to 500, everything else to the client's fault.
func failCode(err error, clientCode int) int {
	var pe *fs.PathError
	var le *os.LinkError
	if errors.As(err, &pe) || errors.As(err, &le) {
		return http.StatusInternalServerError
	}
	return clientCode
}

var fwPath = regexp.MustCompile(`^/fw/([0-9]{1,3})\.bin$`)

// serveFirmware sends the released image as /fw/<room>.bin, the path the firmware fetches after OK;UPDATE,
// and only to the IP that room last reported from, which must end in the room number, like the sensor's
// static IP (the image holds the WiFi password, and any host can send a datagram for any room).
func (o *OTA) serveFirmware(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		http.Error(w, "use GET", http.StatusMethodNotAllowed)
		return
	}
	ip, _, _ := net.SplitHostPort(r.RemoteAddr)
	file := ""
	o.mu.Lock()
	if m := fwPath.FindStringSubmatch(r.URL.Path); m != nil {
		room, _ := strconv.Atoi(m[1])
		if rs := o.st.Rooms[room]; rs != nil && rs.IP == ip && strings.HasSuffix(ip, "."+strconv.Itoa(room)) {
			file = o.m.File
			if rs.Pending && file != "" {
				o.event(room, "started", o.m.Version, rs.Attempts, time.Now())
			}
		}
	}
	o.mu.Unlock()
	if file == "" {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Content-Type", "application/octet-stream")
	http.ServeFile(w, r, filepath.Join(o.Dir, file))
}

func (o *OTA) handleRelease(w http.ResponseWriter, r *http.Request) {
	img, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 2<<20))
	if err != nil {
		http.Error(w, "image too large or unreadable: "+err.Error(), http.StatusBadRequest)
		return
	}
	version := r.URL.Query().Get("version")
	if err := o.Release(version, img, time.Now()); err != nil {
		http.Error(w, err.Error(), failCode(err, http.StatusBadRequest))
		return
	}
	fmt.Fprintf(w, "release %s stored; no sensor gets it before PUT /admin/rollout\n", version)
}

func (o *OTA) handleRollout(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Rooms Rooms `json:"rooms"`
	}
	err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<16)).Decode(&body)
	if err != nil || (!body.Rooms.All && len(body.Rooms.List) == 0) {
		http.Error(w, `body must be {"rooms":[<room>, ...]} or {"rooms":"all"}`, http.StatusBadRequest)
		return
	}
	if err := o.SetRollout(body.Rooms, time.Now()); err != nil {
		http.Error(w, err.Error(), failCode(err, http.StatusConflict))
		return
	}
	b, _ := body.Rooms.MarshalJSON()
	fmt.Fprintf(w, "rollout running for rooms %s\n", b)
}
