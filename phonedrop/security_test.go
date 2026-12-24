package main

import (
	"math"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// ---------- linking, sensitive folders, limits ----------

// A device in the middle already knows the code on the phone and needs the PC to show the same
// one. Each request gives it another one-in-a-million try, so it must not get many.
func TestLinkingCodesCannotBeTriedInBulk(t *testing.T) {
	resetPairs()
	try := func(ip string) int {
		return do("POST", "/api/pair/request", []byte(`{"name":"P"}`), fromPhone(ip), hdr("X-PD", "1")).Code
	}
	got := 0
	for range 200 {
		if try("192.168.1.50") == 200 {
			got++
		}
	}
	if got != linkTriesPerDevice {
		t.Errorf("one device got %d codes in a moment, want %d", got, linkTriesPerDevice)
	}
	if c := try("192.168.1.51"); c != 200 {
		t.Errorf("one noisy device locks out your phone: %d", c)
	}
	for i := range 100 { // the same attacker with many addresses
		if try("192.168.2."+string(rune('0'+i%10))) == 200 {
			got++
		}
	}
	if got+1 != linkTriesTotal {
		t.Errorf("all devices together got %d codes, want %d", got+1, linkTriesTotal)
	}
	// Later it works again.
	pairMu.Lock()
	for i := range linkTries {
		linkTries[i].at = linkTries[i].at.Add(-linkTriesWithin)
	}
	pairMu.Unlock()
	if c := try("192.168.1.50"); c != 200 {
		t.Errorf("still refused a minute later: %d", c)
	}
	resetPairs()
}

func TestRedirectIgnoresAFalseHost(t *testing.T) {
	r := httptest.NewRequest("GET", "http://evil.example/f/a.txt", nil)
	r.RemoteAddr = "192.168.1.9:5000"
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, r)
	if l := w.Header().Get("Location"); w.Code != 308 || strings.Contains(l, "evil") || !strings.HasSuffix(l, "/f/a.txt") {
		t.Errorf("%d to %q", w.Code, l)
	}
}

func TestByeNeedsPOST(t *testing.T) {
	left := make(chan int, 1)
	defer func(f func(int), g time.Duration) { exitFn, reloadGrace = f, g }(exitFn, reloadGrace)
	exitFn, reloadGrace = func(c int) { left <- c }, 0
	if c := do("GET", "/api/bye", nil, fromPC()).Code; c != http.StatusMethodNotAllowed {
		t.Errorf("GET: %d", c)
	}
	select {
	case <-left:
		t.Error("a plain link could close PhoneDrop")
	case <-time.After(100 * time.Millisecond):
	}
}

func TestUploadMemoryHasALimit(t *testing.T) {
	slotsMu.Lock()
	old := slots
	slots = map[string]*upSlot{}
	slotsMu.Unlock()
	defer func() { slotsMu.Lock(); slots = old; slotsMu.Unlock() }()
	ph := []reqOpt{fromPhone("192.168.1.9"), withKey(token), hdr("X-PD", "1")}
	running, cut := takeSlot(strings.Repeat("0a", 16), http.NewResponseController(httptest.NewRecorder()))
	last := ""
	for range maxSlots + 500 {
		last = randomHex(16)
		do("DELETE", "/api/upload/status?rid="+last, nil, ph...)
	}
	slotsMu.Lock()
	n, stillRunning, newest := len(slots), slots[strings.Repeat("0a", 16)] == running, slots[last] != nil
	slotsMu.Unlock()
	if n > maxSlots || !stillRunning || !newest {
		t.Errorf("%d remembered (limit %d), running upload kept=%v, newest kept=%v", n, maxSlots, stillRunning, newest)
	}
	running.release(cut)
}

func TestSystemFoldersCannotBeShared(t *testing.T) {
	home := t.TempDir()
	cfg := filepath.Join(home, "cfg")
	guarded := []string{cfg, filepath.Join(home, "Windows")}
	for _, d := range []string{"Downloads/PhoneDrop", "cfg2", "Windows photos", "Pictures"} {
		if tooSensitive(filepath.Join(home, d), home, guarded) {
			t.Errorf("%s refused", d)
		}
	}
	for _, d := range []string{home, filepath.Dir(home), "/", cfg, filepath.Join(cfg, "PhoneDrop"), filepath.Join(home, "WINDOWS", "Temp")} {
		if !tooSensitive(d, home, guarded) {
			t.Errorf("%s allowed", d)
		}
	}
	// PhoneDrop's own settings hold the PC's private key: a phone must never be able to fetch it.
	if err := setShareDir(settingsDir()); err == nil {
		t.Error("PhoneDrop's own settings folder can be shared")
	}
	link := filepath.Join(t.TempDir(), "innocent")
	if os.Symlink(settingsDir(), link) == nil {
		if err := setShareDir(link); err == nil {
			t.Error("shared through a link")
		}
	}
}

func TestTextDirectionMarksAreDropped(t *testing.T) {
	if got := safeName("a\u200eb\u200fc\u061c.txt"); got != "abc.txt" {
		t.Errorf("%q", got)
	}
}

func TestSpaceClaimsCannotOverflow(t *testing.T) {
	defer func(f func(string) (int64, error)) { freeSpaceFn = f }(freeSpaceFn)
	start := reserved()
	freeSpaceFn = func(string) (int64, error) { return 0, os.ErrInvalid } // can't be read: uploads are allowed
	var cs []*claim
	for range 3 {
		c, _ := claimSpace(math.MaxInt64)
		cs = append(cs, c)
	}
	if r := reserved(); r != start {
		t.Errorf("claimed %d without knowing the free space", r)
	}
	for _, c := range cs {
		c.release()
	}
	freeSpaceFn = func(string) (int64, error) { return minFreeBytes * 2, nil }
	for _, n := range []int64{math.MaxInt64, -5} {
		if c, _ := claimSpace(n); c != nil {
			if n > 0 || reserved() != start {
				t.Errorf("claim of %d: reserved %d", n, reserved())
			}
			c.release()
		}
	}
	id := jsonOf(t, do("POST", "/api/bundle/start", []byte(`{"name":"F"}`), fromPC(), hdr("X-PD", "1")))["id"].(string)
	r := httptest.NewRequest("POST", "/api/upload?path=a&bundle="+id, strings.NewReader("x"))
	r.RemoteAddr, r.Host, r.ContentLength = "127.0.0.1:1", "localhost:8765", math.MaxInt64/2+10
	r.Header.Set("X-PD", "1")
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, r)
	if w.Code != 507 {
		t.Errorf("absurd size accepted: %d", w.Code)
	}
	do("POST", "/api/bundle/cancel?id="+id, nil, fromPC(), hdr("X-PD", "1"))
}

func TestFolderZipChecksRoomFirst(t *testing.T) {
	defer func(f func(string) (int64, error)) { freeSpaceFn = f }(freeSpaceFn)
	pc := []reqOpt{fromPC(), hdr("X-PD", "1")}
	for name, want := range map[string]int{"film.mp4": 507, "notes.txt": 200} { // text shrinks, so let it try
		id := jsonOf(t, do("POST", "/api/bundle/start", []byte(`{"name":"Z"}`), pc...))["id"].(string)
		freeSpaceFn = func(string) (int64, error) { return minFreeBytes * 2, nil }
		do("POST", "/api/upload?bundle="+id+"&path="+name, make([]byte, 9<<20), pc...)
		freeSpaceFn = func(string) (int64, error) { return minFreeBytes + 5<<20, nil }
		if c := do("POST", "/api/bundle/finish?id="+id, nil, pc...).Code; c != want {
			t.Errorf("%s: %d, want %d", name, c, want)
		}
	}
	os.Remove(filepath.Join(shareDir(), "Z.zip"))
}

func TestPhoneWithoutIDCanBeRemoved(t *testing.T) {
	dir := freshSettings(t)
	key := strings.Repeat("7c", 16)
	os.WriteFile(filepath.Join(dir, "phones.json"), []byte(`{"pc":"aabbccddeeff","phones":[{"name":"Old","hash":"`+hashKey(key)+`"}]}`), 0o600)
	loadPhones()
	if !works(key) || removePhone(linked(t)["Old"]) != 200 || works(key) {
		t.Errorf("list %v, still works=%v", linked(t), works(key))
	}
}

func TestFirewallRuleWithPorts(t *testing.T) {
	exe := `C:\PhoneDrop.exe`
	if !firewallLetsUsIn([]string{`v2.33|Action=Allow|Active=TRUE|Dir=In|Protocol=6|Profile=Private|LPort2_10=8765-8784|App=` + exe + `|Name=` + fwRule + `|`}, exe) {
		t.Error("our own new rule isn't recognised")
	}
}
