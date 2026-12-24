package main

import (
	"crypto/tls"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// ---------- every phone has its own key, and can be removed on its own ----------

// linkPhone goes through the whole linking and returns the key the phone gets.
func linkPhone(t *testing.T, ip, name, phoneID string) string {
	t.Helper()
	resetPairs()
	w := do("POST", "/api/pair/request", []byte(`{"name":"`+name+`","phone":"`+phoneID+`"}`), fromPhone(ip), hdr("X-PD", "1"))
	id := jsonOf(t, w)["id"].(string)
	do("POST", "/api/pair/nonce?id="+id, []byte(`{"nonce":"`+strings.Repeat("ab", 16)+`"}`), fromPhone(ip), hdr("X-PD", "1"))
	do("POST", "/api/pair/answer?id="+id+"&allow=1", nil, fromPC(), hdr("X-PD", "1"))
	m := jsonOf(t, do("GET", "/api/pair/status?id="+id, nil, fromPhone(ip)))
	if m["status"] != "allowed" || m["pcid"] != pcID() || m["own"] != true {
		t.Fatalf("linking: %v", m)
	}
	return m["key"].(string)
}

func works(key string) bool {
	return do("GET", "/api/state", nil, fromPhone("192.168.1.9"), withKey(key)).Code == 200
}

// linked returns what the PC window shows: name -> id.
func linked(t *testing.T) map[string]string {
	t.Helper()
	out := map[string]string{}
	list, _ := jsonOf(t, do("GET", "/api/state", nil, fromPC()))["phones"].([]any)
	for _, d := range list {
		m := d.(map[string]any)
		out[m["name"].(string)] = m["id"].(string)
	}
	return out
}

func removePhone(id string) int {
	return do("POST", "/api/phone/remove?id="+url.QueryEscape(id), nil, fromPC(), hdr("X-PD", "1")).Code
}

// setConfigDir: Linux and Windows each look at their own variable.
func setConfigDir(dir string) {
	os.Setenv("XDG_CONFIG_HOME", dir)
	os.Setenv("AppData", dir)
}

// freshSettings runs a test with its own settings folder, then puts the usual one back.
func freshSettings(t *testing.T) string {
	old, _ := os.UserConfigDir()
	dir := t.TempDir()
	setConfigDir(dir)
	t.Cleanup(func() { setConfigDir(old); loadPhones() })
	os.MkdirAll(filepath.Join(dir, appName), 0o700)
	return filepath.Join(dir, appName)
}

func TestRemovingOnePhoneLeavesTheOthers(t *testing.T) {
	freshSettings(t)
	loadPhones()
	a, b := linkPhone(t, "192.168.1.41", "Phone A", strings.Repeat("a1", 16)), linkPhone(t, "192.168.1.42", "Phone B", strings.Repeat("b1", 16))
	if a == b || !works(a) || !works(b) {
		t.Fatalf("each phone needs its own working key (same: %v)", a == b)
	}
	if c := do("POST", "/api/phone/remove?id="+linked(t)["Phone B"], nil, fromPhone("192.168.1.41"), withKey(a), hdr("X-PD", "1")).Code; c != 403 || !works(b) {
		t.Fatalf("a phone could remove another phone: %d", c)
	}
	if c := removePhone(linked(t)["Phone A"]); c != 200 {
		t.Fatalf("remove: %d", c)
	}
	if works(a) || !works(b) {
		t.Fatalf("after removing A: A works=%v, B works=%v", works(a), works(b))
	}
	loadPhones() // PhoneDrop restarts
	if works(a) || !works(b) {
		t.Fatalf("after a restart: A works=%v, B works=%v", works(a), works(b))
	}
	if l := linked(t); len(l) != 1 || l["Phone B"] == "" {
		t.Fatalf("list: %v", l)
	}
}

func TestPhonesDontSeeTheList(t *testing.T) {
	if b := do("GET", "/api/state", nil, fromPhone("192.168.1.9"), withKey(token)).Body.String(); strings.Contains(b, `"phones"`) {
		t.Errorf("a phone can read the list of phones: %s", b)
	}
}

func TestSettingsHoldNoKeys(t *testing.T) {
	dir := freshSettings(t)
	loadPhones()
	k := linkPhone(t, "192.168.1.43", "Phone", strings.Repeat("c1", 16))
	files, _ := filepath.Glob(filepath.Join(dir, "*"))
	for _, f := range files {
		if b, _ := os.ReadFile(f); strings.Contains(string(b), k) {
			t.Errorf("%s contains a phone's key", filepath.Base(f))
		}
	}
	if len(files) == 0 {
		t.Error("nothing was saved")
	}
}

func TestRelinkingTheSamePhoneReplacesIt(t *testing.T) {
	freshSettings(t)
	loadPhones()
	id := strings.Repeat("d1", 16)
	first := linkPhone(t, "192.168.1.44", "Galaxy", id)
	second := linkPhone(t, "192.168.1.44", "Galaxy", id)
	if works(first) || !works(second) || len(linked(t)) != 1 {
		t.Errorf("old key works=%v, new key works=%v, list %v", works(first), works(second), linked(t))
	}
}

func TestUpdateFrom21KeepsThePhoneLinked(t *testing.T) {
	dir := freshSettings(t)
	shared := strings.Repeat("0123456789abcdef", 2)
	os.WriteFile(filepath.Join(dir, "key-v2.txt"), []byte(shared), 0o600)
	loadPhones()
	if pcID() != sha([]byte("phonedrop:" + shared))[:12] {
		t.Fatal("the PC got a new identity: the phone would no longer find it")
	}
	if !works(shared) || len(linked(t)) != 1 {
		t.Fatalf("the phone linked with 2.1 is locked out (list %v)", linked(t))
	}
	if _, err := os.Stat(filepath.Join(dir, "key-v2.txt")); err == nil {
		t.Error("the shared key is still on disk")
	}
	loadPhones()
	if !works(shared) {
		t.Fatal("locked out after a restart")
	}
	// The updated app swaps the shared key for its own.
	body := []byte(`{"name":"Samsung A52","phone":"` + strings.Repeat("e5", 16) + `"}`)
	renew := func(k string) (int, string) {
		w := do("POST", "/api/key/renew", body, fromPhone("192.168.1.9"), withKey(k), hdr("X-PD", "1"))
		if w.Code != 200 {
			return w.Code, ""
		}
		return 200, jsonOf(t, w)["key"].(string)
	}
	_, lost := renew(shared) // the answer never reached the phone, so it asks again
	code, own := renew(shared)
	if code != 200 || own == shared || !works(own) || works(lost) {
		t.Fatalf("renew: %d, own works=%v, lost one works=%v", code, works(own), works(lost))
	}
	if c, _ := renew(own); c != 409 {
		t.Errorf("a phone with its own key was given another: %d", c)
	}
	if !works(shared) {
		t.Error("a transfer still using the shared key was cut off during the swap")
	}
	if l := linked(t); len(l) != 1 || l["Samsung A52"] == "" {
		t.Errorf("list: %v", l)
	}
	// Removing the phone must also end the shared key it had before.
	removePhone(linked(t)["Samsung A52"])
	if works(own) || works(shared) {
		t.Errorf("removed phone still gets in: own=%v shared=%v", works(own), works(shared))
	}
}

func TestSharedKeyEndsAfterTheSwap(t *testing.T) {
	dir := freshSettings(t)
	shared := strings.Repeat("fedcba9876543210", 2)
	os.WriteFile(filepath.Join(dir, "key-v2.txt"), []byte(shared), 0o600)
	loadPhones()
	defer func(d time.Duration) { sharedKeyGrace = d }(sharedKeyGrace)
	sharedKeyGrace = 50 * time.Millisecond
	w := do("POST", "/api/key/renew", []byte(`{"name":"P"}`), fromPhone("192.168.1.9"), withKey(shared), hdr("X-PD", "1"))
	own := jsonOf(t, w)["key"].(string)
	works(own) // first use proves the phone has it
	time.Sleep(80 * time.Millisecond)
	if works(shared) || !works(own) {
		t.Errorf("shared=%v own=%v", works(shared), works(own))
	}
}

func TestRemovedOldPhoneStaysRemoved(t *testing.T) {
	dir := freshSettings(t)
	shared := strings.Repeat("00112233445566778", 2)
	os.WriteFile(filepath.Join(dir, "key-v2.txt"), []byte(shared), 0o600)
	loadPhones()
	for _, id := range linked(t) {
		removePhone(id)
	}
	loadPhones()
	if works(shared) {
		t.Error("the removed phone is back after a restart")
	}
}

func TestDamagedSettingsStartFresh(t *testing.T) {
	dir := freshSettings(t)
	os.WriteFile(filepath.Join(dir, "phones.json"), []byte(`{"id":"x","pho`), 0o600)
	loadPhones()
	if works("") || !works(linkPhone(t, "192.168.1.45", "Phone", strings.Repeat("f1", 16))) {
		t.Error("PhoneDrop can't link phones after its settings file was damaged")
	}
}

func TestQRCodeLinksOneBrowser(t *testing.T) {
	freshSettings(t)
	loadPhones()
	code := func() string {
		u, _ := url.Parse(jsonOf(t, do("GET", "/api/info", nil, fromPC()))["url"].(string))
		return u.Query().Get("k")
	}
	c := code()
	if c == "" || c != code() || works(c) {
		t.Fatalf("the code must stay the same until used, and not be a key itself (%q)", c)
	}
	scan := func(k string, o ...reqOpt) (int, string) {
		w := do("GET", "/?k="+k, nil, append([]reqOpt{fromPhone("192.168.1.9"), hdr("User-Agent", "Mozilla/5.0 (iPhone; CPU iPhone OS 18_0 like Mac OS X)")}, o...)...)
		v, _, _ := strings.Cut(strings.TrimPrefix(w.Header().Get("Set-Cookie"), "pd="), ";")
		return w.Code, v
	}
	st, key := scan(c)
	if st != 302 || !works(key) || linked(t)["iPhone browser"] == "" {
		t.Fatalf("scan: %d, works=%v, list %v", st, works(key), linked(t))
	}
	if st, _ := scan(c); st != 403 {
		t.Errorf("a photo of the old QR code still links phones: %d", st)
	}
	next := code()
	if next == c {
		t.Error("the PC still shows the used code")
	}
	if st, _ := scan(next, hdr("Cookie", "pd="+key)); st != 302 || code() != next || len(linked(t)) != 1 {
		t.Errorf("scanning again with a linked browser: %d, list %v", st, linked(t))
	}
}

func TestStateStaysTheSameWhileNothingHappens(t *testing.T) {
	works(token)
	a := do("GET", "/api/state", nil, fromPC()).Body.String()
	time.Sleep(20 * time.Millisecond)
	works(token)
	if b := do("GET", "/api/state", nil, fromPC()).Body.String(); a != b {
		t.Errorf("the PC window would redraw its list all the time:\n%s\n%s", a, b)
	}
}

// Removing a phone also stops what it is doing right now.
func TestRemoveStopsARunningTransfer(t *testing.T) {
	freshSettings(t)
	loadPhones()
	lost, mine := linkPhone(t, "192.168.1.46", "Lost", strings.Repeat("a7", 16)), linkPhone(t, "192.168.1.47", "Mine", strings.Repeat("a8", 16))
	big := filepath.Join(shareDir(), "big-secret.bin")
	f, _ := os.Create(big)
	f.Truncate(300 << 20)
	f.Close()
	defer os.Remove(big)
	ln, _ := net.Listen("tcp", "127.0.0.1:0")
	srv := newServer()
	go srv.Serve(newMuxListener(ln, loadOrCreateCert()))
	defer srv.Close()
	open := func(key string) io.ReadCloser {
		req, _ := http.NewRequest("GET", fmt.Sprintf("https://%s/f/big-secret.bin?dl=1", ln.Addr()), nil)
		req.Header.Set("X-Key", key)
		tr := &http.Transport{Proxy: nil, TLSClientConfig: &tls.Config{InsecureSkipVerify: true}}
		r, err := (&http.Client{Transport: tr}).Do(req)
		if err != nil || r.StatusCode != 200 {
			t.Fatalf("download: %v %v", r, err)
		}
		io.CopyN(io.Discard, r.Body, 1<<20)
		return r.Body
	}
	bad, good := open(lost), open(mine)
	defer bad.Close()
	defer good.Close()
	if c := removePhone(linked(t)["Lost"]); c != 200 {
		t.Fatalf("remove: %d", c)
	}
	if n, err := io.Copy(io.Discard, bad); err == nil {
		t.Errorf("the removed phone finished its download (%d MB)", n>>20)
	}
	if n, err := io.Copy(io.Discard, good); err != nil || n != 299<<20 {
		t.Errorf("the other phone's download broke: %d %v", n, err)
	}
}
