package main

import (
	"crypto/tls"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

// ---------- odd names, damaged settings, full disks, broken connections ----------

func TestDamagedPhoneEntriesAreSkipped(t *testing.T) {
	dir := freshSettings(t)
	good := strings.Repeat("9f", 16)
	os.WriteFile(filepath.Join(dir, "phones.json"), []byte(`{"pc":"aabbccddeeff","phones":[null,{},{"id":"1","name":"Mine","hash":"`+hashKey(good)+`"}]}`), 0o600)
	loadPhones()
	if !works(good) || works("wrong") || len(linked(t)) != 1 {
		t.Errorf("good phone works=%v, list %v", works(good), linked(t))
	}
}

func TestNamesCannotDisguiseAProgram(t *testing.T) {
	for in, want := range map[string]string{
		"photo\u202egpj.exe": "photo_gpj.exe", // Windows would show "photoexe.jpg"
		"a\u2066b\u2069.txt": "a_b_.txt",
		"\u200b":             "file",
		"\u200b\u2060.txt":   "file.txt",
		"👨‍👩‍👧.jpg":          "👨‍👩‍👧.jpg", // joined with invisible characters, and fine
	} {
		if got := safeName(in); got != want {
			t.Errorf("safeName(%q) = %q, want %q", in, got, want)
		}
	}
	key := linkPhone(t, "192.168.1.61", `Galaxy\u202e`, strings.Repeat("6a", 16))
	defer func() { removePhone(linked(t)["Galaxy"]) }()
	if _, ok := linked(t)["Galaxy"]; !ok || key == "" {
		t.Errorf("phone names keep reversing characters: %q", linked(t))
	}
}

func TestDeletedFolderIsMadeAgain(t *testing.T) {
	old := shareDir()
	defer func() { dirMu.Lock(); shareDirV = old; dirMu.Unlock() }()
	d := filepath.Join(t.TempDir(), "PhoneDrop")
	dirMu.Lock()
	shareDirV = d // doesn't exist
	dirMu.Unlock()
	for _, q := range []string{"/api/upload?name=a.txt", "/api/upload?name=b.txt&offset=0&total=2&rid=" + strings.Repeat("3c", 16)} {
		os.RemoveAll(d)
		if w := do("POST", q, []byte("hi"), fromPhone("192.168.1.9"), withKey(token)); w.Code != 200 {
			t.Errorf("%s: %d %s", q, w.Code, w.Body)
		}
	}
	os.RemoveAll(d)
	os.WriteFile(d, nil, 0o600) // a file in its place: can't be fixed
	w := do("POST", "/api/upload?name=a.txt", []byte("hi"), fromPhone("192.168.1.9"), withKey(token))
	if w.Code != 500 || strings.Contains(w.Body.String(), d) {
		t.Errorf("the phone should get a plain refusal without the PC's folder names: %d %s", w.Code, w.Body)
	}
}

// The PC refuses a big file while the phone is still sending; the phone usually sees only a
// broken connection. When it asks how far it got, it must hear why, or it tries forever.
func TestRefusalIsRememberedForThePhone(t *testing.T) {
	defer func(f func(string) (int64, error)) { freeSpaceFn = f }(freeSpaceFn)
	freeSpaceFn = func(string) (int64, error) { return minFreeBytes + 10, nil }
	for i, q := range []string{"/api/upload?name=x&offset=0&total=5000&rid=", "/api/upload?name=x&ask="} {
		rid := strings.Repeat(fmt.Sprint(i+7), 32)
		if c := do("POST", q+rid, make([]byte, 5000), fromPhone("192.168.1.9"), withKey(token)).Code; c != 507 {
			t.Fatalf("upload: %d", c)
		}
		if c := do("GET", "/api/upload/status?rid="+rid, nil, fromPhone("192.168.1.9"), withKey(token)).Code; c != 507 {
			t.Errorf("%s: asked afterwards: %d, want 507", q, c)
		}
	}
	freeSpaceFn = func(string) (int64, error) { return minFreeBytes * 2, nil }
	rid := strings.Repeat("7", 32)
	if c := do("POST", "/api/upload?name=freed.bin&offset=0&total=5000&rid="+rid, make([]byte, 5000), fromPhone("192.168.1.9"), withKey(token)).Code; c != 200 {
		t.Errorf("after making room: %d", c)
	}
	os.Remove(filepath.Join(shareDir(), "freed.bin"))
}

// Files that arrive at the same time must not share the same free space.
func TestReserveHoldsWithSeveralFiles(t *testing.T) {
	defer func(f func(string) (int64, error)) { freeSpaceFn = f }(freeSpaceFn)
	freeSpaceFn = func(string) (int64, error) { return minFreeBytes + 25<<20, nil } // room for two of 10 MB
	ln, _ := net.Listen("tcp", "127.0.0.1:0")
	srv := newServer()
	go srv.Serve(newMuxListener(ln, loadOrCreateCert()))
	defer srv.Close()
	c := &http.Client{Transport: &http.Transport{Proxy: nil, TLSClientConfig: &tls.Config{InsecureSkipVerify: true}}}
	hold := make(chan struct{})
	var wg sync.WaitGroup
	codes := make(chan int, 6)
	for i := range 6 {
		wg.Go(func() {
			pr, pw := io.Pipe()
			go func() { pw.Write([]byte("x")); <-hold; pw.Close() }()
			req, _ := http.NewRequest("POST", fmt.Sprintf("https://%s/api/upload?name=r%d.bin", ln.Addr(), i), pr)
			req.ContentLength = 10 << 20
			req.Header.Set("X-Key", token)
			if r, err := c.Do(req); err == nil {
				codes <- r.StatusCode
				r.Body.Close()
			} else {
				codes <- 0
			}
		})
	}
	time.Sleep(700 * time.Millisecond)
	refused := len(codes)
	close(hold)
	wg.Wait()
	if refused != 4 {
		t.Errorf("%d of 6 refused at once, want 4", refused)
	}
	for i := 0; i < 100 && reserved() != 0; i++ {
		time.Sleep(20 * time.Millisecond)
	}
	if reserved() != 0 {
		t.Errorf("%d bytes stay reserved after the uploads ended", reserved())
	}
}

func TestAbandonedFolderUploadIsCleared(t *testing.T) {
	id := jsonOf(t, do("POST", "/api/bundle/start", []byte(`{"name":"F"}`), fromPC(), hdr("X-PD", "1")))["id"].(string)
	do("POST", "/api/upload?bundle="+id+"&path=a.txt", []byte("a"), fromPC(), hdr("X-PD", "1"))
	cleanLeftovers()
	if _, err := os.Stat(bundleDir(id)); err != nil {
		t.Fatal("a running folder upload was cleared")
	}
	b, _ := getBundle(id)
	b.mu.Lock()
	b.last = time.Now().Add(-2 * abandonedAfter)
	b.mu.Unlock()
	cleanLeftovers()
	if _, err := os.Stat(bundleDir(id)); err == nil {
		t.Error("a folder upload whose window was closed stays on the disk")
	}
}

// Cancelling uses a second connection, which can overtake the upload it cancels.
func TestCancelThatArrivesBeforeTheUpload(t *testing.T) {
	rid := strings.Repeat("5d", 16)
	ph := []reqOpt{fromPhone("192.168.1.9"), withKey(token), hdr("X-PD", "1")}
	do("DELETE", "/api/upload/status?rid="+rid, nil, ph...)
	w := do("POST", "/api/upload?name=late.bin&offset=0&total=10&rid="+rid, []byte("12345"), ph...)
	if _, err := os.Stat(filepath.Join(shareDir(), partialName(rid))); err == nil || w.Code != http.StatusGone {
		t.Errorf("a cancelled upload came back: %d, left on disk: %v", w.Code, err == nil)
	}
}
