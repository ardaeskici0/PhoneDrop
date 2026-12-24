package main

import (
	"archive/zip"
	"bytes"
	"crypto/sha256"
	"crypto/tls"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
	"unicode/utf8"
)

var mux http.Handler
var token string // a linked phone's key

func TestMain(m *testing.M) {
	tmp, _ := os.MkdirTemp("", "pdtest")
	os.Setenv("HOME", tmp)
	setConfigDir(filepath.Join(tmp, ".config"))
	shareDirV = filepath.Join(tmp, "share")
	os.MkdirAll(shareDirV, 0o755)
	hostName = "test-pc"
	loadPhones()
	token, _ = addPhone("Test phone", "")
	loadOrCreateCert()
	serverPort = 8765
	mux = newServer().Handler
	code := m.Run()
	os.RemoveAll(tmp)
	os.Exit(code)
}

// ---------- helpers ----------

type reqOpt func(*http.Request)

func fromPC() reqOpt {
	return func(r *http.Request) { r.RemoteAddr = "127.0.0.1:5000"; r.Host = "localhost:8765" }
}
func fromPhone(ip string) reqOpt {
	return func(r *http.Request) {
		r.RemoteAddr = ip + ":40000"
		r.Host = "192.168.1.2:8765"
		r.TLS = &tls.ConnectionState{}
	}
}
func withKey(k string) reqOpt { return func(r *http.Request) { r.Header.Set("X-Key", k) } }
func hdr(k, v string) reqOpt  { return func(r *http.Request) { r.Header.Set(k, v) } }

func do(method, target string, body []byte, opts ...reqOpt) *httptest.ResponseRecorder {
	r := httptest.NewRequest(method, target, bytes.NewReader(body))
	for _, o := range opts {
		o(r)
	}
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, r)
	return w
}

func jsonOf(t *testing.T, w *httptest.ResponseRecorder) map[string]any {
	t.Helper()
	var m map[string]any
	if err := json.Unmarshal(w.Body.Bytes(), &m); err != nil {
		t.Fatalf("bad json %q: %v", w.Body.String(), err)
	}
	return m
}

func phoneSAS(fp, np, ns string) string {
	h := sha256.Sum256([]byte("phonedrop-sas:" + fp + ":" + np + ":" + ns))
	n := binary.BigEndian.Uint32(h[:4]) % 1000000
	return fmt.Sprintf("%03d %03d", n/1000, n%1000)
}

func resetPairs() { pairMu.Lock(); pairReqs, linkTries = map[string]*pairReq{}, nil; pairMu.Unlock() }

// ---------- file names ----------

func TestSafeName(t *testing.T) {
	cases := map[string]string{
		"../../evil.txt":   "evil.txt",
		`C:\Users\x\a.txt`: "a.txt",
		"CON":              "_CON",
		"con.tar.gz":       "_con.tar.gz",
		"COM5.txt":         "_COM5.txt",
		"LPT¹.txt":         "_LPT¹.txt",
		"file:stream":      "file_stream",
		" .hidden. ":       "hidden",
		"":                 "file",
		"a\x00b.txt":       "a_b.txt",
		"photo (1).jpg":    "photo (1).jpg",
		"résumé ✓.pdf":     "résumé ✓.pdf",
	}
	for in, want := range cases {
		if got := safeName(in); got != want {
			t.Errorf("safeName(%q) = %q, want %q", in, got, want)
		}
	}
	long := strings.Repeat("😀", 80) + ".jpg" // 320+ bytes
	got := safeName(long)
	if !utf8.ValidString(got) || len(got) > 180 || !strings.HasSuffix(got, ".jpg") {
		t.Errorf("long emoji name broken: valid=%v len=%d %q", utf8.ValidString(got), len(got), got[len(got)-8:])
	}
	if got := safeName("\xff\xfebad.txt"); !utf8.ValidString(got) {
		t.Errorf("invalid UTF-8 kept: %q", got)
	}
}

func TestResolveExisting(t *testing.T) {
	d := shareDir()
	ok := []string{"normal.txt", "weird name (1) ✓.txt", strings.Repeat("x", 200) + ".txt", "zero.bin"}
	for _, n := range ok {
		os.WriteFile(filepath.Join(d, n), []byte("hi"), 0o644)
	}
	os.WriteFile(filepath.Join(d, ".hidden"), nil, 0o644)
	os.WriteFile(filepath.Join(d, "busy.part"), nil, 0o644)
	os.Mkdir(filepath.Join(d, "sub"), 0o755)
	os.Symlink("/etc/passwd", filepath.Join(d, "link.txt"))
	for _, n := range ok {
		if _, found := resolveExisting(n); !found {
			t.Errorf("should be reachable: %q", n)
		}
	}
	for _, n := range []string{"", ".", "..", "../normal.txt", "sub", "sub/x", `a\b`, "normal.txt:ads", ".hidden", "busy.part", "CON", "link.txt", "missing.txt"} {
		if _, found := resolveExisting(n); found {
			t.Errorf("should be refused: %q", n)
		}
	}
}

// ---------- /f/ ----------

func TestFileHeadersAndRanges(t *testing.T) {
	d := shareDir()
	os.WriteFile(filepath.Join(d, "evil.html"), []byte("<script>alert(1)</script>"), 0o644)
	os.WriteFile(filepath.Join(d, "evil.svg"), []byte("<svg/>"), 0o644)
	os.WriteFile(filepath.Join(d, "pic.jpg"), []byte("0123456789"), 0o644)
	os.WriteFile(filepath.Join(d, "empty.txt"), nil, 0o644)
	k := withKey(token)
	for _, n := range []string{"evil.html", "evil.svg"} {
		for _, who := range []reqOpt{fromPC(), fromPhone("192.168.1.9")} {
			w := do("GET", "/f/"+n, nil, who, k)
			h := w.Header()
			if h.Get("Content-Type") != "application/octet-stream" || !strings.HasPrefix(h.Get("Content-Disposition"), "attachment") ||
				!strings.Contains(h.Get("Content-Security-Policy"), "sandbox") || h.Get("X-Content-Type-Options") != "nosniff" {
				t.Errorf("%s served unsafely: %v", n, h)
			}
		}
	}
	w := do("GET", "/f/pic.jpg", nil, fromPC())
	if w.Header().Get("Content-Type") != "image/jpeg" || w.Header().Get("Content-Disposition") != "" {
		t.Errorf("jpg should preview inline: %v", w.Header())
	}
	w = do("GET", "/f/pic.jpg", nil, fromPC(), hdr("Range", "bytes=2-5"))
	if w.Code != 206 || w.Body.String() != "2345" {
		t.Errorf("range: %d %q", w.Code, w.Body.String())
	}
	w = do("GET", "/f/empty.txt", nil, fromPC())
	if w.Code != 200 || w.Body.Len() != 0 {
		t.Errorf("zero-byte: %d len %d", w.Code, w.Body.Len())
	}
	cd := contentDisposition("a;b\"c ✓.jpg") // checked directly: Windows can't store a name with a quote
	if !strings.Contains(cd, "filename*=UTF-8''a%3Bb%22c%20%E2%9C%93.jpg") || strings.Count(cd, `"`) != 2 {
		t.Errorf("content-disposition not safely encoded: %s", cd)
	}
	if w := do("GET", "/f/..%2Fetc%2Fpasswd", nil, fromPC()); w.Code != 404 {
		t.Errorf("traversal: %d", w.Code)
	}
}

func urlPath(s string) string {
	var b strings.Builder
	for _, c := range []byte(s) {
		if (c >= 'a' && c <= 'z') || (c >= '0' && c <= '9') || c == '.' {
			b.WriteByte(c)
		} else {
			fmt.Fprintf(&b, "%%%02X", c)
		}
	}
	return b.String()
}

// ---------- auth ----------

func TestAuth(t *testing.T) {
	cases := []struct {
		name string
		w    *httptest.ResponseRecorder
		want int
	}{
		{"plain HTTP from Wi-Fi is redirected", do("GET", "/api/state", nil, func(r *http.Request) { r.RemoteAddr = "192.168.1.9:1"; r.Host = "192.168.1.2:8765" }, withKey(token)), 308},
		{"HTTPS, no key", do("GET", "/api/state", nil, fromPhone("192.168.1.9")), 403},
		{"HTTPS, wrong key", do("GET", "/api/state", nil, fromPhone("192.168.1.9"), withKey("nope")), 403},
		{"HTTPS, right key", do("GET", "/api/state", nil, fromPhone("192.168.1.9"), withKey(token)), 200},
		{"HTTPS, cookie", do("GET", "/api/state", nil, fromPhone("192.168.1.9"), hdr("Cookie", "pd="+token)), 200},
		{"PC window", do("GET", "/api/state", nil, fromPC()), 200},
		{"DNS rebinding (loopback, foreign Host)", do("GET", "/api/state", nil, fromPC(), func(r *http.Request) { r.Host = "evil.example:8765" }), 403},
		{"PC POST without X-PD (CSRF)", do("POST", "/api/note", []byte(`{"text":"x"}`), fromPC()), 403},
		{"PC POST with X-PD", do("POST", "/api/note", []byte(`{"text":"x"}`), fromPC(), hdr("X-PD", "1")), 200},
		{"cross-site request to PC", do("GET", "/api/state", nil, fromPC(), hdr("Sec-Fetch-Site", "cross-site")), 403},
		{"phone can't approve pairing", do("POST", "/api/pair/answer?id=x&allow=1", nil, fromPhone("192.168.1.9"), withKey(token), hdr("X-PD", "1")), 403},
		{"phone can't change folder", do("POST", "/api/folder", []byte(`{"reset":true}`), fromPhone("192.168.1.9"), withKey(token), hdr("X-PD", "1")), 403},
		{"APK is public", do("GET", "/api/ping", nil, fromPhone("192.168.1.9")), 200},
	}
	for _, c := range cases {
		if c.w.Code != c.want {
			t.Errorf("%s: got %d want %d", c.name, c.w.Code, c.want)
		}
		if c.w.Header().Get("X-Frame-Options") != "DENY" {
			t.Errorf("%s: missing X-Frame-Options", c.name)
		}
	}
	w := do("GET", "/?k="+linkCode(), nil, fromPhone("192.168.1.9"))
	ck := w.Header().Get("Set-Cookie")
	if w.Code != 302 || !strings.Contains(ck, "HttpOnly") || !strings.Contains(ck, "Secure") || !strings.Contains(ck, "SameSite=Lax") {
		t.Errorf("browser link: %d %q", w.Code, ck)
	}
	if csp := do("GET", "/", nil, fromPC()).Header().Get("Content-Security-Policy"); !strings.Contains(csp, "frame-ancestors 'none'") {
		t.Errorf("page CSP missing: %q", csp)
	}
}

// ---------- pairing ----------

func pairStart(t *testing.T, ip string) (id, commit string) {
	t.Helper()
	w := do("POST", "/api/pair/request", []byte(`{"name":"Galaxy A52"}`), fromPhone(ip), hdr("X-PD", "1"))
	if w.Code != 200 {
		t.Fatalf("request: %d %s", w.Code, w.Body.String())
	}
	m := jsonOf(t, w)
	return m["id"].(string), m["commit"].(string)
}

func TestPairingHappyPath(t *testing.T) {
	resetPairs()
	id, commit := pairStart(t, "192.168.1.20")
	if len(pendingPairs()) != 0 {
		t.Fatal("request shown on PC before the phone sent its nonce")
	}
	np := strings.Repeat("ab", 16)
	w := do("POST", "/api/pair/nonce?id="+id, []byte(`{"nonce":"`+np+`"}`), fromPhone("192.168.1.20"), hdr("X-PD", "1"))
	ns := jsonOf(t, w)["reveal"].(string)
	if commitFor(certFP, ns) != commit {
		t.Fatal("reveal doesn't match commitment")
	}
	pp := pendingPairs()
	if len(pp) != 1 || pp[0].Code != phoneSAS(certFP, np, ns) {
		t.Fatalf("PC code %v != phone code %s", pp, phoneSAS(certFP, np, ns))
	}
	if w := do("POST", "/api/pair/nonce?id="+id, []byte(`{"nonce":"`+strings.Repeat("cd", 16)+`"}`), fromPhone("192.168.1.20"), hdr("X-PD", "1")); w.Code != 400 {
		t.Errorf("nonce reuse accepted: %d", w.Code)
	}
	do("POST", "/api/pair/answer?id="+id+"&allow=1", nil, fromPC(), hdr("X-PD", "1"))
	m := jsonOf(t, do("GET", "/api/pair/status?id="+id, nil, fromPhone("192.168.1.20")))
	if m["status"] != "allowed" || m["key"] == nil || m["fp"] != certFP {
		t.Fatalf("status: %v", m)
	}
	if m := jsonOf(t, do("GET", "/api/pair/status?id="+id, nil, fromPhone("192.168.1.20"))); m["status"] != "expired" || m["key"] != nil {
		t.Errorf("key handed out twice: %v", m)
	}
}

func TestPairingRejections(t *testing.T) {
	resetPairs()
	id, _ := pairStart(t, "192.168.1.21")
	for _, bad := range []string{`{"nonce":"abcd"}`, `{"nonce":"` + strings.Repeat("zz", 16) + `"}`, `{}`, `not json`} {
		if w := do("POST", "/api/pair/nonce?id="+id, []byte(bad), fromPhone("192.168.1.21"), hdr("X-PD", "1")); w.Code != 400 {
			t.Errorf("bad nonce %s accepted: %d", bad, w.Code)
		}
	}
	if w := do("POST", "/api/pair/nonce?id=unknown", []byte(`{"nonce":"`+strings.Repeat("ab", 16)+`"}`), fromPhone("192.168.1.21"), hdr("X-PD", "1")); w.Code != 400 {
		t.Errorf("unknown id accepted: %d", w.Code)
	}
	r := httptest.NewRequest("POST", "/api/pair/request", strings.NewReader("{}"))
	r.RemoteAddr = "127.0.0.1:1"
	r.Host = "localhost:8765"
	r.Header.Set("X-PD", "1")
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, r)
	if w.Code != 403 {
		t.Errorf("pairing over plain HTTP: %d", w.Code)
	}
	// denied
	resetPairs()
	id, _ = pairStart(t, "192.168.1.22")
	do("POST", "/api/pair/nonce?id="+id, []byte(`{"nonce":"`+strings.Repeat("ab", 16)+`"}`), fromPhone("192.168.1.22"), hdr("X-PD", "1"))
	do("POST", "/api/pair/answer?id="+id+"&allow=0", nil, fromPC(), hdr("X-PD", "1"))
	if m := jsonOf(t, do("GET", "/api/pair/status?id="+id, nil, fromPhone("192.168.1.22"))); m["status"] != "denied" || m["key"] != nil {
		t.Errorf("denied: %v", m)
	}
}

func TestPairingLimitsAndExpiry(t *testing.T) {
	resetPairs()
	// cancelling and trying again replaces the old request instead of using up the limit
	for i := 0; i < 5; i++ {
		pairStart(t, "192.168.1.30")
	}
	if n := len(pairReqs); n != 1 {
		t.Errorf("one device holds %d open requests", n)
	}
	forgetTries := func() { pairMu.Lock(); linkTries = nil; pairMu.Unlock() } // as if a minute had passed
	forgetTries()
	for i := 31; i < 38; i++ {
		pairStart(t, fmt.Sprintf("192.168.1.%d", i))
	}
	if w := do("POST", "/api/pair/request", []byte(`{}`), fromPhone("192.168.1.99"), hdr("X-PD", "1")); w.Code != 429 {
		t.Errorf("global cap: %d", w.Code)
	}
	pairMu.Lock()
	for _, p := range pairReqs {
		p.Created = time.Now().Add(-31 * time.Second).UnixMilli() // unfinished for 30 s+
	}
	pairMu.Unlock()
	forgetTries()
	pairStart(t, "192.168.1.99") // junk expired, so linking works again
	// name sanitising
	resetPairs()
	w := do("POST", "/api/pair/request", []byte(`{"name":"`+strings.Repeat("é", 50)+`\u0007"}`), fromPhone("192.168.1.40"), hdr("X-PD", "1"))
	id := jsonOf(t, w)["id"].(string)
	pairMu.Lock()
	n := pairReqs[id].Name
	pairMu.Unlock()
	if !utf8.ValidString(n) || len(n) > 60 || strings.ContainsRune(n, 7) {
		t.Errorf("phone name not sanitised: %q", n)
	}
}

// The attack this guards against: a device in the middle picks values for the phone.
// With commit-reveal it must fix its nonce before seeing the phone's, so its code is random.
func TestMITMCannotSteerCode(t *testing.T) {
	resetPairs()
	id, _ := pairStart(t, "192.168.1.50")
	do("POST", "/api/pair/nonce?id="+id, []byte(`{"nonce":"`+strings.Repeat("11", 16)+`"}`), fromPhone("192.168.1.50"), hdr("X-PD", "1"))
	target := pendingPairs()[0].Code
	fpMITM := strings.Repeat("ab", 32)
	nsMITM := strings.Repeat("cd", 16) // committed before the phone picks its nonce
	hits := 0
	for i := 0; i < 300000; i++ {
		var b [16]byte
		binary.BigEndian.PutUint64(b[:], uint64(i)*2654435761)
		if phoneSAS(fpMITM, hex.EncodeToString(b[:]), nsMITM) == target {
			hits++
		}
	}
	if hits > 5 { // expected ≈0.3
		t.Errorf("MITM matched the code %d times in 300k phone nonces", hits)
	}
}

// ---------- uploads, notes, limits ----------

type failingReader struct{ n int }

func (f *failingReader) Read(p []byte) (int, error) {
	if f.n > 3 {
		return 0, errors.New("connection lost")
	}
	f.n++
	return copy(p, "data"), nil
}

func TestUploads(t *testing.T) {
	k := withKey(token)
	w1 := jsonOf(t, do("POST", "/api/upload?name=same.txt", []byte("1"), fromPhone("192.168.1.9"), k))
	w2 := jsonOf(t, do("POST", "/api/upload?name=same.txt", []byte("2"), fromPhone("192.168.1.9"), k))
	if w1["name"] != "same.txt" || w2["name"] != "same (1).txt" {
		t.Errorf("dedupe: %v %v", w1, w2)
	}
	r := httptest.NewRequest("POST", "/api/upload?name=broken.bin", &failingReader{})
	fromPhone("192.168.1.9")(r)
	r.Header.Set("X-Key", token)
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, r)
	if _, err := os.Stat(filepath.Join(shareDir(), "broken.bin")); err == nil || w.Code != 400 {
		t.Errorf("interrupted upload left a file (code %d)", w.Code)
	}
	if m, _ := filepath.Glob(filepath.Join(shareDir(), "*.part")); len(m) > 1 {
		t.Errorf("partial files left: %v", m)
	}
	if atomic.LoadInt64(&activeTransfers) != 0 {
		t.Errorf("transfer counter leaked: %d", activeTransfers)
	}
	big := `{"text":"` + strings.Repeat("a", 70<<10) + `"}`
	if w := do("POST", "/api/note", []byte(big), fromPhone("192.168.1.9"), k); w.Code != 413 {
		t.Errorf("huge note: %d", w.Code)
	}
}

func TestFolderTooBroad(t *testing.T) {
	home, _ := os.UserHomeDir()
	if err := setShareDir(home); err == nil {
		t.Error("home folder accepted")
	}
	if err := setShareDir("/"); err == nil {
		t.Error("drive root accepted")
	}
	if w := do("POST", "/api/folder", []byte(`{"path":"/tmp"}`), fromPC(), hdr("X-PD", "1")); strings.Contains(w.Body.String(), `"/tmp"`) {
		t.Error("folder set from request body")
	}
}

func TestExitWaitsForTransfers(t *testing.T) {
	var exited atomic.Bool
	exitFn = func(int) { exited.Store(true) }
	reloadGrace = 50 * time.Millisecond
	defer func() { exitFn = os.Exit; reloadGrace = 4 * time.Second }()
	transferStart()
	done := make(chan struct{})
	go func() { exitWhenIdle(time.Now()); close(done) }()
	time.Sleep(1500 * time.Millisecond)
	if exited.Load() {
		t.Fatal("exited during a transfer")
	}
	transferEnd()
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("didn't exit after transfer finished")
	}
	if !exited.Load() {
		t.Fatal("didn't exit")
	}
}

// Hammer the shared state from many goroutines; run with -race.
func TestConcurrentUse(t *testing.T) {
	resetPairs()
	var wg sync.WaitGroup
	for i := 0; i < 40; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			k := withKey(token)
			ip := fmt.Sprintf("192.168.2.%d", i)
			do("POST", fmt.Sprintf("/api/upload?name=c%d.txt", i%5), []byte("x"), fromPhone(ip), k)
			do("GET", "/api/state", nil, fromPC())
			do("POST", "/api/note", []byte(`{"text":"hi"}`), fromPhone(ip), k)
			do("DELETE", "/api/note?id=1", nil, fromPhone(ip), k)
			do("POST", "/api/pair/request", []byte(`{}`), fromPhone(ip), hdr("X-PD", "1"))
			pendingPairs()
			touchPC()
			onPrivateNetwork()
		}(i)
	}
	wg.Wait()
}

func sha(b []byte) string { h := sha256.Sum256(b); return hex.EncodeToString(h[:]) }

// ---------- free-space floor ----------

type chunkedBody struct{ left int }

func (c *chunkedBody) Read(p []byte) (int, error) {
	if c.left <= 0 {
		return 0, io.EOF
	}
	n := len(p)
	if n > c.left {
		n = c.left
	}
	c.left -= n
	return n, nil
}

func TestDiskSpaceFloor(t *testing.T) {
	var free atomic.Int64
	freeSpaceFn = func(string) (int64, error) { return free.Load(), nil }
	oldEvery := spaceCheckEvery
	spaceCheckEvery = 1 << 20 // re-check every 1 MB in the test
	defer func() { freeSpaceFn = freeSpace; spaceCheckEvery = oldEvery }()
	k := withKey(token)
	phone := fromPhone("192.168.1.9")
	parts := func() []string { m, _ := filepath.Glob(filepath.Join(shareDir(), "stream*.part")); return m }

	// 1. plenty of space: accepted
	free.Store(5 << 30)
	if w := do("POST", "/api/upload?name=ok.bin", bytes.Repeat([]byte("a"), 2<<20), phone, k); w.Code != 200 {
		t.Fatalf("normal upload: %d %s", w.Code, w.Body.String())
	}
	// 2. announced size would cross the 1 GB floor: refused up front, nothing written
	free.Store(1<<30 + 1<<20) // 1 GB + 1 MB free
	w := do("POST", "/api/upload?name=too-big.bin", bytes.Repeat([]byte("a"), 2<<20), phone, k)
	if w.Code != 507 || !strings.Contains(w.Body.String(), "Not enough free space") {
		t.Fatalf("over the floor: %d %s", w.Code, w.Body.String())
	}
	if _, err := os.Stat(filepath.Join(shareDir(), "too-big.bin")); err == nil {
		t.Error("refused upload left a file")
	}
	// 3. size not announced (chunked) and the disk fills up while writing: aborted, .part deleted
	free.Store(3 << 30)
	r := httptest.NewRequest("POST", "/api/upload?name=stream.bin", &chunkedBody{left: 8 << 20})
	r.ContentLength = -1
	phone(r)
	r.Header.Set("X-Key", token)
	go func() { time.Sleep(5 * time.Millisecond); free.Store(1 << 29) }() // drops to 0.5 GB mid-upload
	rec := httptest.NewRecorder()
	// slow the body down a little so the drop happens mid-stream
	r.Body = io.NopCloser(&slowReader{r: r.Body, d: time.Millisecond})
	mux.ServeHTTP(rec, r)
	if rec.Code != 507 {
		t.Fatalf("mid-stream: %d %s", rec.Code, rec.Body.String())
	}
	if _, err := os.Stat(filepath.Join(shareDir(), "stream.bin")); err == nil || len(parts()) != 0 {
		t.Errorf("mid-stream abort left files: %v", parts())
	}
	// 4. the space endpoint tells clients the numbers (needs the key)
	free.Store(7 << 30)
	m := jsonOf(t, do("GET", "/api/space", nil, phone, k))
	if int64(m["free"].(float64)) != 7<<30 || int64(m["floor"].(float64)) != minFreeBytes {
		t.Errorf("space endpoint: %v", m)
	}
	if w := do("GET", "/api/space", nil, phone); w.Code != 403 {
		t.Errorf("space endpoint without key: %d", w.Code)
	}
	// 5. free space can't be read (unusual): don't block uploads
	freeSpaceFn = func(string) (int64, error) { return 0, errors.New("no info") }
	if w := do("POST", "/api/upload?name=unknown-space.bin", []byte("x"), phone, k); w.Code != 200 {
		t.Errorf("unknown free space should allow: %d", w.Code)
	}
	if atomic.LoadInt64(&activeTransfers) != 0 {
		t.Errorf("transfer counter leaked: %d", activeTransfers)
	}
}

type slowReader struct {
	r io.Reader
	d time.Duration
}

func (s *slowReader) Read(p []byte) (int, error) {
	time.Sleep(s.d)
	if len(p) > 64<<10 {
		p = p[:64<<10]
	}
	return s.r.Read(p)
}

func TestRealFreeSpaceReadable(t *testing.T) {
	if f, err := freeSpace(shareDir()); err != nil || f <= 0 {
		t.Errorf("freeSpace: %d %v", f, err)
	}
}

// ---------- resumable uploads ----------

func TestResumableUpload(t *testing.T) {
	k, phone := withKey(token), fromPhone("192.168.1.9")
	data := bytes.Repeat([]byte("0123456789"), 300_000) // 3 MB
	rid := strings.Repeat("ab", 16)
	url := func(off int) string {
		return fmt.Sprintf("/api/upload?name=video.mp4&rid=%s&offset=%d&total=%d", rid, off, len(data))
	}
	// Wi-Fi drops after 1.2 MB: the server keeps what arrived
	m := jsonOf(t, do("POST", url(0), data[:1_200_000], phone, k))
	if m["done"] != false || int(m["offset"].(float64)) != 1_200_000 {
		t.Fatalf("first part: %v", m)
	}
	if _, err := os.Stat(filepath.Join(shareDir(), "video.mp4")); err == nil {
		t.Fatal("unfinished upload visible as a file")
	}
	for _, f := range listFiles() {
		if strings.Contains(f.Name, rid) {
			t.Fatal("partial upload listed")
		}
	}
	// the phone asks how far it got
	if off := jsonOf(t, do("GET", "/api/upload/status?rid="+rid, nil, phone, k))["offset"].(float64); int(off) != 1_200_000 {
		t.Fatalf("status: %v", off)
	}
	// a wrong offset is refused with the right one
	w := do("POST", url(1000), data[1000:], phone, k)
	if w.Code != 409 || int(jsonOf(t, w)["offset"].(float64)) != 1_200_000 {
		t.Fatalf("wrong offset: %d %s", w.Code, w.Body.String())
	}
	// the rest
	m = jsonOf(t, do("POST", url(1_200_000), data[1_200_000:], phone, k))
	if m["done"] != true || m["name"] != "video.mp4" {
		t.Fatalf("finish: %v", m)
	}
	got, _ := os.ReadFile(filepath.Join(shareDir(), "video.mp4"))
	if !bytes.Equal(got, data) {
		t.Fatal("resumed file differs from the original")
	}
	if _, err := os.Stat(filepath.Join(shareDir(), partialName(rid))); err == nil {
		t.Error("partial file left behind")
	}
	if originOf("video.mp4") != "phone" {
		t.Error("file not marked as coming from the phone")
	}
	// bad parameters
	for _, q := range []string{"rid=zz&offset=0&total=1", "rid=" + rid + "&offset=5&total=1", "rid=" + rid + "&offset=-1&total=1"} {
		if w := do("POST", "/api/upload?name=x&"+q, []byte("x"), phone, k); w.Code != 400 {
			t.Errorf("%s accepted: %d", q, w.Code)
		}
	}
	if atomic.LoadInt64(&activeTransfers) != 0 {
		t.Errorf("transfer counter leaked: %d", activeTransfers)
	}
}

// ---------- folders ----------

func TestFolderBundle(t *testing.T) {
	pc := []reqOpt{fromPC(), hdr("X-PD", "1")}
	if w := do("POST", "/api/bundle/start", []byte(`{"name":"x"}`), fromPhone("192.168.1.9"), withKey(token), hdr("X-PD", "1")); w.Code != 403 {
		t.Errorf("phone started a folder upload: %d", w.Code)
	}
	id := jsonOf(t, do("POST", "/api/bundle/start", []byte(`{"name":"Holiday 2026"}`), pc...))["id"].(string)
	files := map[string]string{"a.txt": "hello", "pics/beach.jpg": "JPEGDATA", "pics/deep/notes.md": "# hi"}
	for p, c := range files {
		if w := do("POST", "/api/upload?bundle="+id+"&path="+urlPath(p), []byte(c), pc...); w.Code != 200 {
			t.Fatalf("%s: %d %s", p, w.Code, w.Body.String())
		}
	}
	for _, bad := range []string{"../escape.txt", "pics/../../x", "", "/"} {
		if w := do("POST", "/api/upload?bundle="+id+"&path="+urlPath(bad), []byte("x"), pc...); w.Code != 400 {
			t.Errorf("path %q accepted: %d", bad, w.Code)
		}
	}
	m := jsonOf(t, do("POST", "/api/bundle/finish?id="+id, nil, pc...))
	if m["name"] != "Holiday 2026.zip" || int(m["files"].(float64)) != 3 {
		t.Fatalf("finish: %v", m)
	}
	zr, err := zip.OpenReader(filepath.Join(shareDir(), "Holiday 2026.zip"))
	if err != nil {
		t.Fatal(err)
	}
	seen := map[string]string{}
	for _, f := range zr.File {
		rc, _ := f.Open()
		b, _ := io.ReadAll(rc)
		rc.Close()
		seen[f.Name] = string(b)
	}
	zr.Close()
	for p, c := range files {
		if seen[p] != c {
			t.Errorf("zip entry %s = %q, want %q", p, seen[p], c)
		}
	}
	if m, _ := filepath.Glob(filepath.Join(shareDir(), ".pd-bundle-*")); len(m) != 0 {
		t.Errorf("staging folder left: %v", m)
	}
	// empty folder
	id = jsonOf(t, do("POST", "/api/bundle/start", []byte(`{"name":"Empty"}`), pc...))["id"].(string)
	if w := do("POST", "/api/bundle/finish?id="+id, nil, pc...); w.Code != 400 || !strings.Contains(w.Body.String(), "empty") {
		t.Errorf("empty folder: %d %s", w.Code, w.Body.String())
	}
	// cancel
	id = jsonOf(t, do("POST", "/api/bundle/start", []byte(`{"name":"Later"}`), pc...))["id"].(string)
	do("POST", "/api/upload?bundle="+id+"&path=a.txt", []byte("x"), pc...)
	do("POST", "/api/bundle/cancel?id="+id, nil, pc...)
	if _, err := os.Stat(bundleDir(id)); err == nil {
		t.Error("cancelled folder upload left files")
	}
}

// ---------- open from a notification ----------

func TestOpenGuard(t *testing.T) {
	os.WriteFile(filepath.Join(shareDir(), "setup.exe"), []byte("MZ"), 0o644)
	os.WriteFile(filepath.Join(shareDir(), "report.docm"), []byte("x"), 0o644)
	os.WriteFile(filepath.Join(shareDir(), "photo.png"), []byte("x"), 0o644)
	os.WriteFile(filepath.Join(shareDir(), "script.py"), []byte("x"), 0o644)
	os.WriteFile(filepath.Join(shareDir(), "new.zzz"), []byte("x"), 0o644)
	pc := []reqOpt{fromPC(), hdr("X-PD", "1")}
	for name, want := range map[string]string{"setup.exe": "shown", "report.docm": "shown", "script.py": "shown", "new.zzz": "shown", "photo.png": "opened"} {
		if m := jsonOf(t, do("POST", "/api/open?name="+urlPath(name), nil, pc...)); m["did"] != want {
			t.Errorf("%s: %v, want %s", name, m, want)
		}
	}
	if w := do("POST", "/api/open?name=photo.png", nil, fromPhone("192.168.1.9"), withKey(token), hdr("X-PD", "1")); w.Code != 403 {
		t.Errorf("phone could open files on the PC: %d", w.Code)
	}
}

func TestCleanLeftovers(t *testing.T) {
	d := shareDir()
	old, fresh := filepath.Join(d, ".pd-up-"+strings.Repeat("11", 16)+".part"), filepath.Join(d, ".pd-up-"+strings.Repeat("22", 16)+".part")
	os.WriteFile(old, []byte("x"), 0o644)
	os.WriteFile(fresh, []byte("x"), 0o644)
	ob := filepath.Join(d, ".pd-bundle-"+strings.Repeat("33", 16))
	os.MkdirAll(ob, 0o755)
	past := time.Now().Add(-48 * time.Hour)
	os.Chtimes(old, past, past)
	os.Chtimes(ob, past, past)
	cleanLeftovers()
	if _, err := os.Stat(old); err == nil {
		t.Error("day-old partial upload kept")
	}
	if _, err := os.Stat(ob); err == nil {
		t.Error("old folder upload kept")
	}
	if _, err := os.Stat(fresh); err != nil {
		t.Error("recent partial upload removed (it may still be resumed)")
	}
	os.Remove(fresh)
}

// ---------- regressions ----------

func TestKeyStaysOutOfThePhonePage(t *testing.T) {
	b := do("GET", "/api/info", nil, fromPhone("192.168.1.9"), withKey(token)).Body.String()
	if strings.Contains(b, token) || strings.Contains(b, "folder") {
		t.Errorf("phone page can read too much: %s", b)
	}
	if b := do("GET", "/api/info", nil, fromPC()).Body.String(); !strings.Contains(b, linkCode()) {
		t.Error("the PC window needs the link for its QR code")
	}
}

func TestPageScriptAllowedByHash(t *testing.T) {
	csp := pageCSP()
	script := csp[strings.Index(csp, "script-src"):]
	script = script[:strings.Index(script, ";")]
	if strings.Contains(script, "unsafe-inline") || strings.Count(script, "sha256-") != 1 {
		t.Errorf("script policy: %s", script)
	}
	page, _ := webFS.ReadFile("web/index.html")
	for _, attr := range []string{" onclick=\"", " onerror=\"", " onload=\""} {
		if strings.Contains(string(page), attr) {
			t.Errorf("inline handler %q would be blocked by the policy", attr)
		}
	}
}

func TestLostFinalAnswer(t *testing.T) {
	k, phone, rid := withKey(token), fromPhone("192.168.1.9"), strings.Repeat("e1", 16)
	u := func(off int) string {
		return fmt.Sprintf("/api/upload?name=once.bin&rid=%s&offset=%d&total=5", rid, off)
	}
	do("POST", u(0), []byte("hello"), phone, k) // arrives completely, but the answer gets lost
	st := jsonOf(t, do("GET", "/api/upload/status?rid="+rid, nil, phone, k))
	if st["done"] != true || st["offset"].(float64) != 5 {
		t.Fatalf("status: %v", st)
	}
	for _, off := range []int{0, 5} {
		if m := jsonOf(t, do("POST", u(off), []byte("hello")[off:], phone, k)); m["done"] != true || m["name"] != "once.bin" {
			t.Errorf("retry at %d: %v", off, m)
		}
	}
	if _, err := os.Stat(filepath.Join(shareDir(), "once (1).bin")); err == nil {
		t.Error("the file was saved twice")
	}
}

func TestCancelledUploadLeavesNothing(t *testing.T) {
	k, phone, rid := withKey(token), fromPhone("192.168.1.9"), strings.Repeat("e2", 16)
	do("POST", "/api/upload?name=big.bin&offset=0&total=1000&rid="+rid, bytes.Repeat([]byte("a"), 600), phone, k)
	pp := filepath.Join(shareDir(), partialName(rid))
	if _, err := os.Stat(pp); err != nil {
		t.Fatal("nothing to cancel")
	}
	if w := do("DELETE", "/api/upload/status?rid="+rid, nil, phone, k); w.Code != 200 {
		t.Fatal(w.Code)
	}
	if _, err := os.Stat(pp); err == nil {
		t.Error("cancelled upload still takes up space")
	}
}

func TestFolderChangedMidUpload(t *testing.T) {
	k, phone, rid := withKey(token), fromPhone("192.168.1.9"), strings.Repeat("e3", 16)
	old, other := shareDir(), t.TempDir()
	defer setShareDir(old)
	u := func(off int) string {
		return fmt.Sprintf("/api/upload?name=moved.bin&rid=%s&offset=%d&total=10", rid, off)
	}
	do("POST", u(0), []byte("01234"), phone, k)
	if err := setShareDir(other); err != nil {
		t.Fatal(err)
	}
	if st := jsonOf(t, do("GET", "/api/upload/status?rid="+rid, nil, phone, k)); st["offset"].(float64) != 5 {
		t.Fatalf("progress forgotten: %v", st)
	}
	if m := jsonOf(t, do("POST", u(5), []byte("56789"), phone, k)); m["done"] != true {
		t.Fatalf("finish: %v", m)
	}
	if b, _ := os.ReadFile(filepath.Join(old, "moved.bin")); string(b) != "0123456789" {
		t.Errorf("file: %q", b)
	}
}

func TestFolderKeepsRealNames(t *testing.T) {
	pc := []reqOpt{fromPC(), hdr("X-PD", "1")}
	id := jsonOf(t, do("POST", "/api/bundle/start", []byte(`{"name":"proj"}`), pc...))["id"].(string)
	long := "deep/" + strings.Repeat("a", 200)
	want := []string{".env", "env", ".git/HEAD", "x.part", "desktop.ini", long + "1", long + "2", "photo.jpg"}
	for _, p := range want {
		if w := do("POST", "/api/upload?bundle="+id+"&mtime=1700000000000&path="+urlPath(p), []byte("content of "+p), pc...); w.Code != 200 {
			t.Fatalf("%s: %d", p, w.Code)
		}
	}
	name := jsonOf(t, do("POST", "/api/bundle/finish?id="+id, nil, pc...))["name"].(string)
	z, err := zip.OpenReader(filepath.Join(shareDir(), name))
	if err != nil {
		t.Fatal(err)
	}
	defer z.Close()
	if len(z.File) != len(want) {
		t.Fatalf("%d files in, %d out", len(want), len(z.File))
	}
	for i, f := range z.File {
		rc, _ := f.Open()
		b, _ := io.ReadAll(rc)
		rc.Close()
		if f.Name != want[i] || string(b) != "content of "+want[i] || f.Modified.Unix() != 1700000000 || f.Method != zip.Deflate {
			t.Errorf("entry %d: %q %q %v method %d", i, f.Name, b, f.Modified, f.Method)
		}
	}
}

func TestNothingArrivesHidden(t *testing.T) {
	for _, n := range []string{"desktop.ini", "Thumbs.db", "movie.part", "MOVIE.PART", ".env"} {
		got := jsonOf(t, do("POST", "/api/upload?name="+n, []byte("x"), fromPhone("192.168.1.9"), withKey(token)))["name"].(string)
		if _, ok := resolveExisting(got); !ok {
			t.Errorf("%q was saved as %q but can't be reached", n, got)
		}
	}
}

func TestWaitingPhonesKeepTheirOrder(t *testing.T) {
	resetPairs()
	for i := 1; i <= 5; i++ {
		ip := fmt.Sprintf("192.168.7.%d", i)
		id, _ := pairStart(t, ip)
		do("POST", "/api/pair/nonce?id="+id, []byte(`{"nonce":"`+strings.Repeat("ab", 16)+`"}`), fromPhone(ip), hdr("X-PD", "1"))
	}
	first := fmt.Sprint(pendingPairs())
	for i := 0; i < 50; i++ {
		if fmt.Sprint(pendingPairs()) != first {
			t.Fatal("order changed")
		}
	}
	resetPairs()
}

type brokenDisk struct{}

func (brokenDisk) Write(p []byte) (int, error) { return 0, errors.New("disk removed") }

func TestDiskErrorIsNotAWifiDrop(t *testing.T) {
	sw := &spaceWriter{w: brokenDisk{}}
	io.Copy(sw, strings.NewReader("x"))
	w := httptest.NewRecorder()
	saveFailed(w, httptest.NewRequest("POST", "/", nil), "", sw.err)
	if sw.err == nil || w.Code != 500 {
		t.Errorf("err=%v code=%d (the phone would keep retrying)", sw.err, w.Code)
	}
}

func TestFirewallRules(t *testing.T) {
	exe := `C:\Users\Test Çğış Iı\Downloads\PhoneDrop.exe`
	ours := `v2.31|Action=Allow|Active=TRUE|Dir=In|Profile=Domain|Profile=Private|App=c:\users\Test Çğış Iı\downloads\phonedrop.exe|Name=` + fwRule + `|`
	block := `v2.31|Action=Block|Active=TRUE|Dir=In|Protocol=6|Profile=Private|App=` + exe + `|Name=phonedrop.exe|`
	other := `v2.31|Action=Allow|Active=TRUE|Dir=In|App=C:\other.exe|Name=` + fwRule + `|`
	for _, c := range []struct {
		name  string
		rules []string
		want  bool
	}{
		{"our rule, Turkish letters", []string{other, ours}, true},
		{"no rule", []string{other}, false},
		{"switched off", []string{strings.Replace(ours, "TRUE", "FALSE", 1)}, false},
		{"blocked as well", []string{ours, block}, false},
		{"blocked on public only", []string{ours, strings.Replace(block, "Private", "Public", 1)}, true},
	} {
		if got := firewallLetsUsIn(c.rules, exe); got != c.want {
			t.Errorf("%s: %v", c.name, got)
		}
	}
}
