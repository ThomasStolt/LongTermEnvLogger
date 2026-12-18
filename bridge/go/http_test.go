package main

import (
	"bytes"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"
)

func put(t *testing.T, url, token string, body []byte) (int, string) {
	t.Helper()
	req, _ := http.NewRequest(http.MethodPut, url, bytes.NewReader(body))
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(b)
}

func TestAdminReleaseRolloutAndDownload(t *testing.T) {
	k := testKey(t)
	events := &[]string{}
	o := LoadOTA(t.TempDir(), &k.PublicKey, 772, func(l string) { *events = append(*events, l) })
	srv := httptest.NewServer(o.Handler("secret"))
	defer srv.Close()
	img := signLikeSigningPy(t, k, []byte("image"))
	rel := srv.URL + "/admin/release?version=" + url.QueryEscape(targetFW) // "+" must be sent as %2B

	if code, _ := put(t, rel, "", img); code != http.StatusUnauthorized {
		t.Fatal("release without token:", code)
	}
	if code, _ := put(t, rel, "wrong", img); code != http.StatusUnauthorized {
		t.Fatal("release with a wrong token:", code)
	}
	code, msg := put(t, rel, "secret", []byte("unsigned image"))
	if code != http.StatusBadRequest || !strings.Contains(msg, "refused") || !hasEvent(*events, `ltl_ota event="rejected"`) {
		t.Fatal("unsigned image:", code, msg, *events)
	}
	if code, msg := put(t, rel, "secret", img); code != http.StatusOK {
		t.Fatal(code, msg)
	}
	if code, msg := put(t, srv.URL+"/admin/rollout", "secret", []byte(`{"rooms":[1]}`)); code != http.StatusOK {
		t.Fatal(code, msg)
	}
	if code, _ := put(t, srv.URL+"/admin/rollout", "secret", []byte(`{"rooms":"some"}`)); code != http.StatusBadRequest {
		t.Fatal("bad rooms accepted")
	}

	if o.Decide(reading(1, "AA", oldFW), "127.0.0.1", time.Now()) != replyUpdate {
		t.Fatal("canary should get UPD")
	}
	resp, err := http.Get(srv.URL + "/fw/1.bin")
	if err != nil {
		t.Fatal(err)
	}
	got, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if !bytes.Equal(got, img) {
		t.Fatal("download is not the released image")
	}
	if !hasEvent(*events, `ltl_ota,room=001 event="started"`) {
		t.Fatal("download by the pending room must log started")
	}
}

func TestDownloadBeforeAnyRelease(t *testing.T) {
	o := LoadOTA(t.TempDir(), nil, 772, nil)
	srv := httptest.NewServer(o.Handler(""))
	defer srv.Close()
	o.Decide(reading(1, "AA", oldFW), "127.0.0.1", time.Now()) // the room is known, but nothing is released
	resp, _ := http.Get(srv.URL + "/fw/1.bin")
	if resp.StatusCode != http.StatusNotFound {
		t.Fatal(resp.Status)
	}
	if code, _ := put(t, srv.URL+"/admin/rollout", "", []byte(`{"rooms":"all"}`)); code != http.StatusUnauthorized {
		t.Fatal("empty token must disable the admin API")
	}
}

func TestDownloadOnlyToTheRoomsOwnIP(t *testing.T) {
	o, _ := newTestOTA(t)
	srv := httptest.NewServer(o.Handler(""))
	defer srv.Close()
	get := func(path string) int {
		t.Helper()
		resp, err := http.Get(srv.URL + path)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		return resp.StatusCode
	}
	if got := get("/fw/1.bin"); got != http.StatusNotFound {
		t.Fatal("a room that never reported must get 404, got", got)
	}
	o.Decide(reading(1, "AA", oldFW), "127.0.0.1", t0)   // the test client's address
	o.Decide(reading(101, "BB", oldFW), "127.0.0.1", t0) // its last IP, but not ending in .101
	o.Decide(reading(102, "CC", oldFW), "10.0.0.102", t0)
	for path, want := range map[string]int{
		"/fw/1.bin":    http.StatusOK,       // own IP, ends in .1 here; a sensor may fetch without being in the rollout
		"/fw/101.bin":  http.StatusNotFound, // last IP does not end in .101
		"/fw/102.bin":  http.StatusNotFound, // another IP
		"/fw/0001.bin": http.StatusNotFound, // 4 digits
		"/fw/1.bin.x":  http.StatusNotFound,
		"/fw/abc.bin":  http.StatusNotFound,
		"/fw/ltl.bin":  http.StatusNotFound, // the old path is gone
	} {
		if got := get(path); got != want {
			t.Errorf("%s: got %d, want %d", path, got, want)
		}
	}
}
