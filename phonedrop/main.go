// PhoneDrop — send files and text between your PC and phone over Wi-Fi.
// Run it on the PC, scan the QR code with the phone, done.
package main

import (
	"crypto/sha256"
	"embed"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode"
	"unicode/utf8"
)

//go:embed web/*
var webFS embed.FS

const appName = "PhoneDrop"

var appVersion = "dev" // set by build-all.sh from the VERSION file
const (
	basePort  = 8765
	portTries = 20 // if a port is taken, the next one is tried
)

var (
	shareDirV string
	dirMu     sync.RWMutex
	hostName  string
	notesMu   sync.Mutex
	notes     []note
	noteSeq   int
	uploadMu  sync.Mutex // serialises name picking for uploads
)

type note struct {
	ID   int    `json:"id"`
	Text string `json:"text"`
	From string `json:"from"`
	Time int64  `json:"time"`
}

const maxListed = 500

type fileInfo struct {
	Name  string `json:"name"`
	Size  int64  `json:"size"`
	MTime int64  `json:"mtime"`
	From  string `json:"from,omitempty"` // "phone" for files the phone sent this session
}

func main() {
	// Elevated helper mode (started by the "Allow phone connections" button).
	if len(os.Args) >= 2 && os.Args[1] == "--setup-network" {
		runSetupNetwork(os.Args[2:])
		return
	}
	home, _ := os.UserHomeDir()
	shareDirV = filepath.Join(home, "Downloads", appName)
	if saved := loadSavedFolder(); saved != "" {
		shareDirV = saved
	}
	if err := os.MkdirAll(shareDirV, 0o755); err != nil {
		fail("Could not create folder %s: %v", shareDirV, err)
	}
	hostName, _ = os.Hostname()
	cert := loadOrCreateCert()

	// Already running? Just open the window again.
	if pingExisting(basePort) {
		openWindow(fmt.Sprintf("http://localhost:%d/", basePort))
		return
	}

	loadPhones() // only now: a second start of PhoneDrop must not touch the list
	ln, port := listen()
	serverPort = port
	go beacon()
	go housekeeping()

	fmt.Println("==============================================")
	fmt.Println("  PhoneDrop is running")
	fmt.Println("==============================================")
	fmt.Printf("  Files are saved in: %s\n", shareDir())
	fmt.Println()
	fmt.Println("  Scan the QR code in the PhoneDrop window with")
	fmt.Println("  your phone's camera. Keep this window open;")
	fmt.Println("  close it to stop PhoneDrop.")
	fmt.Println("==============================================")

	go func() {
		time.Sleep(300 * time.Millisecond)
		start := time.Now()
		if openWindow(fmt.Sprintf("http://localhost:%d/", port)) && time.Since(start) > 5*time.Second {
			// The app window was closed: stop once no phone is mid-transfer.
			exitWhenIdle(time.Now())
		}
	}()

	srv := newServer()
	if err := srv.Serve(newMuxListener(ln, cert)); err != nil {
		fail("Server stopped: %v", err)
	}
}

func newServer() *http.Server {
	mux := http.NewServeMux()
	mux.HandleFunc("/api/ping", func(w http.ResponseWriter, r *http.Request) { io.WriteString(w, "phonedrop") })
	mux.HandleFunc("/", handleIndex)
	mux.HandleFunc("/qrcode.js", handleStatic("web/qrcode.js", "application/javascript"))
	mux.HandleFunc("/PhoneDrop.apk", handleAPK)
	mux.HandleFunc("/fonts/", handleFont)
	mux.HandleFunc("/api/info", handleInfo)
	mux.HandleFunc("/api/state", handleState)
	mux.HandleFunc("/api/upload", handleUpload)
	mux.HandleFunc("/api/space", handleSpace)
	mux.HandleFunc("/api/upload/status", handleUploadStatus)
	mux.HandleFunc("/api/bundle/start", handleBundleStart)
	mux.HandleFunc("/api/bundle/finish", handleBundleFinish)
	mux.HandleFunc("/api/bundle/cancel", handleBundleCancel)
	mux.HandleFunc("/api/open", handleOpen)
	mux.HandleFunc("/api/file", handleDeleteFile)
	mux.HandleFunc("/api/note", handleNote)
	mux.HandleFunc("/api/open-folder", handleOpenFolder)
	mux.HandleFunc("/api/bye", handleBye)
	mux.HandleFunc("/api/show", handleShow)
	mux.HandleFunc("/api/pair/request", handlePairRequest)
	mux.HandleFunc("/api/pair/status", handlePairStatus)
	mux.HandleFunc("/api/pair/nonce", handlePairNonce)
	mux.HandleFunc("/api/pair/answer", handlePairAnswer)
	mux.HandleFunc("/api/phone/remove", handlePhoneRemove)
	mux.HandleFunc("/api/key/renew", handleKeyRenew)
	mux.HandleFunc("/api/firewall", handleFirewall)
	mux.HandleFunc("/api/folder", handleFolder)
	mux.HandleFunc("/f/", handleFile)
	return &http.Server{
		Handler:           auth(mux),
		ReadHeaderTimeout: 20 * time.Second, // also bounds the TLS handshake
		IdleTimeout:       90 * time.Second,
		MaxHeaderBytes:    32 << 10,
		ConnContext:       rememberConn,
	}
}

// ---------- setup helpers ----------

func fail(format string, a ...any) {
	showError(fmt.Sprintf(format, a...))
	os.Exit(1)
}

// shareURL is worked out each time, because the PC's address changes when it joins
// another Wi-Fi or a phone hotspot while PhoneDrop is open.
func shareURL() string {
	return fmt.Sprintf("https://%s:%d/?k=%s", lanIP(), serverPort, linkCode())
}

func pingExisting(port int) bool {
	c := http.Client{Timeout: 700 * time.Millisecond}
	resp, err := c.Get(fmt.Sprintf("http://127.0.0.1:%d/api/ping", port))
	if err != nil {
		return false
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	return string(b) == "phonedrop"
}

func listen() (net.Listener, int) {
	for p := basePort; p < basePort+portTries; p++ {
		ln, err := net.Listen("tcp", fmt.Sprintf("0.0.0.0:%d", p))
		if err == nil {
			return ln, p
		}
	}
	fail("No free network port found between %d and %d.", basePort, basePort+portTries-1)
	return nil, 0
}

// lanIP finds the address the PC uses on the local network (no packets are sent).
func lanIP() string {
	if c, err := net.Dial("udp", "192.168.1.1:9"); err == nil {
		defer c.Close()
		if a, ok := c.LocalAddr().(*net.UDPAddr); ok && !a.IP.IsLoopback() {
			return a.IP.String()
		}
	}
	addrs, _ := net.InterfaceAddrs()
	for _, a := range addrs {
		if n, ok := a.(*net.IPNet); ok && n.IP.To4() != nil && n.IP.IsPrivate() {
			return n.IP.String()
		}
	}
	return "127.0.0.1"
}

func openFolder(p string) {
	switch runtime.GOOS {
	case "windows":
		exec.Command("explorer", p).Start()
	case "darwin":
		exec.Command("open", p).Start()
	default:
		exec.Command("xdg-open", p).Start()
	}
}

// ---------- auth ----------

func isLocal(r *http.Request) bool {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return false
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

// ownAddress is the address the request really arrived at. The Host header is whatever the
// other side wrote in it.
func ownAddress(r *http.Request) string {
	if a, ok := r.Context().Value(http.LocalAddrContextKey).(net.Addr); ok {
		return a.String()
	}
	return net.JoinHostPort(lanIP(), strconv.Itoa(serverPort))
}

// localHost guards against DNS-rebinding: the PC's own browser must use localhost.
func localHost(h string) bool {
	if hh, _, err := net.SplitHostPort(h); err == nil {
		h = hh
	}
	h = strings.Trim(h, "[]")
	return h == "localhost" || h == "127.0.0.1" || h == "::1"
}

var smallBodyTimeout = 15 * time.Second

func auth(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("Referrer-Policy", "no-referrer")
		h.Set("X-Frame-Options", "DENY") // no other site may embed PhoneDrop (clickjacking "Allow")
		h.Set("Cross-Origin-Resource-Policy", "same-origin")
		h.Set("Cross-Origin-Opener-Policy", "same-origin")
		// Go only limits how long the request headers may take. Without these, any device on
		// the Wi-Fi could announce a body, never send it, and hold a connection forever.
		// File transfers extend both limits themselves for as long as data keeps moving.
		rc := http.NewResponseController(w)
		if r.ContentLength != 0 {
			rc.SetReadDeadline(time.Now().Add(smallBodyTimeout))
		}
		if !isLocal(r) {
			rc.SetWriteDeadline(time.Now().Add(stallTimeout))
		}
		// Nothing is served unencrypted over the network: send it to HTTPS (without the query).
		if r.TLS == nil && !isLocal(r) {
			http.Redirect(w, r, "https://"+ownAddress(r)+r.URL.EscapedPath(), http.StatusPermanentRedirect)
			return
		}
		if r.TLS != nil {
			h.Set("Strict-Transport-Security", "max-age=31536000")
		}
		// A browser tells us when another website triggered the request; PhoneDrop never needs that.
		if sfs := r.Header.Get("Sec-Fetch-Site"); sfs == "cross-site" || sfs == "same-site" {
			http.Error(w, "forbidden", http.StatusForbidden)
			return
		}
		if r.URL.Path == "/api/ping" || r.URL.Path == "/PhoneDrop.apk" {
			next.ServeHTTP(w, r)
			return
		}
		// The phone app asks to pair; the PC user must approve it in the window.
		if r.URL.Path == "/api/pair/request" || r.URL.Path == "/api/pair/status" || r.URL.Path == "/api/pair/nonce" {
			if r.Method == http.MethodPost && r.Header.Get("X-PD") != "1" {
				http.Error(w, "forbidden", http.StatusForbidden)
				return
			}
			next.ServeHTTP(w, r)
			return
		}
		// The phone app sends its key in a header.
		if _, leave, ok := enter(r.Header.Get("X-Key"), connOf(r)); ok {
			defer leave()
			next.ServeHTTP(w, r)
			return
		}
		// Changes must come from our own page (a custom header can't be sent cross-site).
		if r.Method != http.MethodGet && r.Method != http.MethodHead && r.Header.Get("X-PD") != "1" {
			http.Error(w, "forbidden", http.StatusForbidden)
			return
		}
		if isLocal(r) && localHost(r.Host) {
			next.ServeHTTP(w, r)
			return
		}
		k := r.URL.Query().Get("k")
		if c, err := r.Cookie("pd"); err == nil {
			if _, leave, ok := enter(c.Value, connOf(r)); ok {
				defer leave()
				if k != "" { // scanned again: already linked, so the code isn't used up
					http.Redirect(w, r, "/", http.StatusFound)
					return
				}
				next.ServeHTTP(w, r)
				return
			}
		}
		if k != "" && r.URL.Path == "/" && r.Method == http.MethodGet {
			if key, ok := useLinkCode(k, r.UserAgent()); ok {
				http.SetCookie(w, &http.Cookie{Name: "pd", Value: key, Path: "/",
					MaxAge: 60 * 60 * 24 * 400, HttpOnly: true, Secure: r.TLS != nil, SameSite: http.SameSiteLaxMode})
				http.Redirect(w, r, "/", http.StatusFound)
				return
			}
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.WriteHeader(http.StatusForbidden)
		io.WriteString(w, `<meta name="viewport" content="width=device-width,initial-scale=1">
<body style="font-family:system-ui;padding:32px;line-height:1.5;max-width:420px;margin:auto">
<h2>Scan the QR code first</h2><p>Open PhoneDrop on your PC and scan the QR code it shows with this phone's camera. That links this phone securely.</p></body>`)
	})
}

// ---------- handlers ----------

func handleStatic(name, ctype string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		b, _ := webFS.ReadFile(name)
		w.Header().Set("Content-Type", ctype)
		w.Header().Set("Cache-Control", "max-age=3600")
		w.Write(b)
	}
}

// handleFont serves the embedded Montserrat files (SIL Open Font License, see web/fonts/OFL.txt).
func handleFont(w http.ResponseWriter, r *http.Request) {
	name := strings.TrimPrefix(r.URL.Path, "/fonts/")
	if strings.ContainsAny(name, "/\\") || !strings.HasSuffix(name, ".woff2") {
		http.NotFound(w, r)
		return
	}
	b, err := webFS.ReadFile("web/fonts/" + name)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Content-Type", "font/woff2")
	w.Header().Set("Cache-Control", "max-age=86400")
	w.Write(b)
}

func handleAPK(w http.ResponseWriter, r *http.Request) {
	b, _ := webFS.ReadFile("web/PhoneDrop.apk")
	w.Header().Set("Content-Type", "application/vnd.android.package-archive")
	w.Header().Set("Content-Disposition", `attachment; filename="PhoneDrop.apk"`)
	w.Header().Set("Content-Length", strconv.Itoa(len(b)))
	w.Write(b)
}

// pageCSP allows exactly the script that ships inside PhoneDrop (by its hash), so even if
// a file name or a note ever slipped past escaping, it could not run as code.
var pageCSP = sync.OnceValue(func() string {
	b, _ := webFS.ReadFile("web/index.html")
	hashes := ""
	for rest := string(b); ; {
		_, after, ok := strings.Cut(rest, "<script>")
		if !ok {
			break
		}
		body, tail, _ := strings.Cut(after, "</script>")
		h := sha256.Sum256([]byte(body))
		hashes += " 'sha256-" + base64.StdEncoding.EncodeToString(h[:]) + "'"
		rest = tail
	}
	return "default-src 'self'; script-src 'self'" + hashes + "; style-src 'self' 'unsafe-inline'; img-src 'self' data:; connect-src 'self'; frame-ancestors 'none'; base-uri 'none'; form-action 'none'; object-src 'none'"
})

func handleIndex(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path != "/" {
		http.NotFound(w, r)
		return
	}
	b, _ := webFS.ReadFile("web/index.html")
	w.Header().Set("Content-Security-Policy", pageCSP())
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.Write(b)
}

func writeJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	json.NewEncoder(w).Encode(v)
}

func handleInfo(w http.ResponseWriter, r *http.Request) {
	if isLocal(r) {
		touchPC()
	}
	info := map[string]any{"host": hostName, "isPC": isLocal(r), "version": appVersion}
	if isLocal(r) {
		// Only for the PC's own window. The link contains the code that links another
		// browser, which only someone at the PC may see.
		info["url"] = shareURL()
		info["folder"] = shareDir()
		info["ips"] = allLANIPs()
		info["port"] = serverPort
	}
	writeJSON(w, info)
}

func listFiles() []fileInfo {
	out := []fileInfo{}
	entries, err := os.ReadDir(shareDir())
	if err != nil {
		return out
	}
	for _, e := range entries {
		n := e.Name()
		if e.IsDir() || hiddenName(n) || !e.Type().IsRegular() {
			continue
		}
		info, err := e.Info()
		if err != nil {
			continue
		}
		out = append(out, fileInfo{n, info.Size(), info.ModTime().UnixMilli(), originOf(n)})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].MTime > out[j].MTime })
	if len(out) > maxListed {
		out = out[:maxListed] // newest first; keeps polling cheap if a big folder is chosen
	}
	return out
}

func handleState(w http.ResponseWriter, r *http.Request) {
	if isLocal(r) {
		touchPC()
	}
	notesMu.Lock()
	ns := make([]note, len(notes))
	copy(ns, notes)
	notesMu.Unlock()
	st := map[string]any{"files": listFiles(), "notes": ns}
	if isLocal(r) {
		st["pairs"] = pendingPairs()
		st["phones"] = phoneList()
	}
	writeJSON(w, st)
}

// reversing: characters that turn the direction of text around. With one of them Windows
// shows the program "photo<U+202E>gpj.exe" as "photoexe.jpg".
func reversing(r rune) bool {
	return (r >= 0x202a && r <= 0x202e) || (r >= 0x2066 && r <= 0x2069)
}

// directionMark: legitimate in Hebrew and Arabic names, but nobody misses them in a file name.
func directionMark(r rune) bool { return r == 0x200e || r == 0x200f || r == 0x061c }

func invisible(r rune) bool {
	return unicode.IsSpace(r) || unicode.Is(unicode.Cf, r) || r == 0x3164
}

// safeName turns any incoming file name into a plain, Windows-safe file name.
func safeName(n string) string {
	n = strings.ToValidUTF8(n, "_")
	n = strings.ReplaceAll(n, "\\", "/")
	if i := strings.LastIndex(n, "/"); i >= 0 {
		n = n[i+1:]
	}
	n = strings.Map(func(r rune) rune {
		if directionMark(r) {
			return -1
		}
		if r < 32 || r == 0x7f || reversing(r) || strings.ContainsRune(`<>:"/\|?*`, r) {
			return '_'
		}
		return r
	}, n)
	n = strings.Trim(n, " .")
	if ext := filepath.Ext(n); strings.TrimFunc(strings.TrimSuffix(n, ext), invisible) == "" {
		n = "file" + ext
	}
	if reservedName(n) || strings.EqualFold(n, "desktop.ini") || strings.EqualFold(n, "thumbs.db") {
		n = "_" + n // desktop.ini would also let a sender change how Windows shows the folder
	}
	if strings.HasSuffix(strings.ToLower(n), ".part") {
		n += "_" // .part files are hidden from the list as unfinished
	}
	if len(n) > 180 {
		ext := filepath.Ext(n)
		if len(ext) > 20 || !utf8.ValidString(ext) {
			ext = ""
		}
		n = truncUTF8(n[:len(n)-len(ext)], 180-len(ext)) + ext
		n = strings.Trim(n, " .")
	}
	return n
}

// truncUTF8 cuts s to at most max bytes without splitting a character.
func truncUTF8(s string, max int) string {
	if len(s) <= max {
		return s
	}
	for max > 0 && !utf8.RuneStart(s[max]) {
		max--
	}
	return s[:max]
}

// reservedName: Windows device names (CON, NUL, COM1…, LPT1…) — also with any extension.
func reservedName(n string) bool {
	stem := strings.ToUpper(n)
	if i := strings.IndexByte(stem, '.'); i >= 0 {
		stem = stem[:i]
	}
	stem = strings.TrimRight(stem, " ")
	switch stem {
	case "CON", "PRN", "AUX", "NUL", "CONIN$", "CONOUT$":
		return true
	}
	if len(stem) == 4 && (strings.HasPrefix(stem, "COM") || strings.HasPrefix(stem, "LPT")) && stem[3] >= '0' && stem[3] <= '9' {
		return true
	}
	if strings.HasPrefix(stem, "COM") || strings.HasPrefix(stem, "LPT") {
		switch stem[3:] {
		case "¹", "²", "³":
			return true
		}
	}
	return false
}

// hiddenName: things listFiles doesn't show, so they can't be fetched or deleted either.
func hiddenName(n string) bool {
	return strings.HasPrefix(n, ".") || strings.HasSuffix(strings.ToLower(n), ".part") ||
		strings.EqualFold(n, "desktop.ini") || strings.EqualFold(n, "thumbs.db")
}

func uniquePath(dir, name string) string {
	ext := filepath.Ext(name)
	stem := strings.TrimSuffix(name, ext)
	p := filepath.Join(dir, name)
	for i := 1; ; i++ {
		if _, err := os.Lstat(p); os.IsNotExist(err) {
			return p
		}
		p = filepath.Join(dir, fmt.Sprintf("%s (%d)%s", stem, i, ext))
	}
}

// publish moves a finished temporary file to its real name, never over an existing file.
func publish(tmp, dir, name string, fromPhone bool) (string, error) {
	if fromPhone {
		markDownloaded(tmp) // before it becomes visible under its real name
	}
	uploadMu.Lock()
	defer uploadMu.Unlock()
	final := uniquePath(dir, name)
	if err := os.Rename(tmp, final); err != nil {
		return "", err
	}
	setOrigin(filepath.Base(final), fromPhone)
	return filepath.Base(final), nil
}

func handleUpload(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "POST only", http.StatusMethodNotAllowed)
		return
	}
	if rid := r.URL.Query().Get("rid"); rid != "" {
		handleResumableUpload(w, r, rid)
		return
	}
	if id := r.URL.Query().Get("bundle"); id != "" {
		handleBundleFile(w, r, id)
		return
	}
	name := safeName(r.URL.Query().Get("name"))
	transferStart()
	defer transferEnd()
	need := r.ContentLength // -1 when not announced; then the 64 MB re-checks protect us
	if need < 0 {
		need = 0
	}
	ask := r.URL.Query().Get("ask") // see remember
	room, free := claimSpace(need)
	if room == nil {
		refuse(w, ask, http.StatusInsufficientStorage, noSpaceMessage(free))
		return
	}
	defer room.release()

	dir := shareDir()
	os.MkdirAll(dir, 0o755) // it may have been deleted meanwhile
	tmp := filepath.Join(dir, ".pd-up-"+randomHex(16)+".part")
	f, err := os.Create(tmp)
	if err != nil {
		saveFailed(w, r, ask, err)
		return
	}
	sw := &spaceWriter{w: f, room: room}
	_, err = io.Copy(sw, &stallReader{r: r.Body, rc: http.NewResponseController(w)})
	if cerr := f.Close(); cerr != nil && sw.err == nil {
		sw.err = cerr
	}
	if sw.err != nil {
		os.Remove(tmp)
		saveFailed(w, r, ask, sw.err)
		return
	}
	if err != nil {
		os.Remove(tmp)
		http.Error(w, "upload interrupted", http.StatusBadRequest)
		return
	}
	saved, err := publish(tmp, dir, name, !isLocal(r))
	if err != nil {
		os.Remove(tmp)
		saveFailed(w, r, ask, err)
		return
	}
	writeJSON(w, map[string]string{"name": saved})
}

// resolveExisting accepts any file that sits directly in the shared folder and is listed
// (also ones you copied in yourself with names PhoneDrop wouldn't create), but never a path,
// a Windows stream (name:stream), a device name, a link or a hidden/partial file.
func resolveExisting(name string) (string, bool) {
	if name == "" || name == "." || name == ".." || !utf8.ValidString(name) ||
		strings.ContainsAny(name, "/\\:\x00") || hiddenName(name) || reservedName(name) {
		return "", false
	}
	p := filepath.Join(shareDir(), name)
	if filepath.Dir(p) != filepath.Clean(shareDir()) {
		return "", false
	}
	st, err := os.Lstat(p)
	if err != nil || !st.Mode().IsRegular() {
		return "", false
	}
	return p, true
}

func handleFile(w http.ResponseWriter, r *http.Request) {
	name, err := url.PathUnescape(strings.TrimPrefix(r.URL.EscapedPath(), "/f/"))
	if err != nil {
		http.NotFound(w, r)
		return
	}
	p, ok := resolveExisting(name)
	if !ok {
		http.NotFound(w, r)
		return
	}
	f, err := os.Open(p)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	defer f.Close()
	st, _ := f.Stat()
	transferStart()
	defer transferEnd()
	// Files come from other devices, so never let one run as a web page here:
	// sandbox everything, and only show plain images/audio/video inline.
	w.Header().Set("Content-Security-Policy", "sandbox; default-src 'none'; img-src 'self'; media-src 'self'")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Cache-Control", "no-store")
	ctype, inline := safeInlineType(name)
	if r.URL.Query().Get("dl") == "1" || !inline {
		ctype = "application/octet-stream"
		w.Header().Set("Content-Disposition", contentDisposition(name))
	}
	w.Header().Set("Content-Type", ctype)
	http.ServeContent(&stallWriter{ResponseWriter: w, rc: http.NewResponseController(w)}, r, name, st.ModTime(), f)
}

// stallReader/stallWriter: a transfer may take as long as it needs, but if no data
// moves for 60 s the connection is dropped (so a stuck phone can't hold PhoneDrop open).
var stallTimeout = 60 * time.Second

type stallReader struct {
	r   io.Reader
	rc  *http.ResponseController
	cut *atomic.Bool // set when a newer request takes over this upload (may be nil)
}

var errCut = errors.New("replaced by a newer request")

func (s *stallReader) Read(p []byte) (int, error) {
	t := time.Now().Add(stallTimeout)
	s.rc.SetReadDeadline(t)
	s.rc.SetWriteDeadline(t) // the answer is sent after the last byte arrives
	// Checked after setting the deadline: whoever cuts us off sets the flag first and the
	// deadline second, so one of the two always stops us.
	if s.cut != nil && s.cut.Load() {
		return 0, errCut
	}
	return s.r.Read(p)
}

type stallWriter struct {
	http.ResponseWriter
	rc *http.ResponseController
}

func (s *stallWriter) Write(p []byte) (int, error) {
	s.rc.SetWriteDeadline(time.Now().Add(stallTimeout))
	return s.ResponseWriter.Write(p)
}

// contentDisposition builds a download header that is valid for any file name (RFC 6266/5987).
func contentDisposition(name string) string {
	var enc, ascii strings.Builder
	for _, b := range []byte(name) {
		c := rune(b)
		if (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') || strings.ContainsRune("!#$&+-.^_`|~", c) {
			enc.WriteByte(b)
		} else {
			fmt.Fprintf(&enc, "%%%02X", b)
		}
	}
	for _, r := range name {
		if r >= 0x20 && r < 0x7f && r != '"' && r != '\\' && r != ';' {
			ascii.WriteRune(r)
		} else {
			ascii.WriteByte('_')
		}
	}
	return `attachment; filename="` + ascii.String() + `"; filename*=UTF-8''` + enc.String()
}

// safeInlineType allows only passive media to be displayed; HTML, SVG, XML,
// scripts, PDFs and everything else are always downloaded instead.
func safeInlineType(name string) (string, bool) {
	switch strings.ToLower(filepath.Ext(name)) {
	case ".jpg", ".jpeg":
		return "image/jpeg", true
	case ".png":
		return "image/png", true
	case ".gif":
		return "image/gif", true
	case ".webp":
		return "image/webp", true
	case ".avif":
		return "image/avif", true
	case ".bmp":
		return "image/bmp", true
	case ".mp4", ".m4v":
		return "video/mp4", true
	case ".webm":
		return "video/webm", true
	case ".mp3":
		return "audio/mpeg", true
	case ".m4a":
		return "audio/mp4", true
	case ".ogg", ".opus":
		return "audio/ogg", true
	case ".wav":
		return "audio/wav", true
	}
	return "application/octet-stream", false
}

func handleDeleteFile(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodDelete {
		http.Error(w, "DELETE only", http.StatusMethodNotAllowed)
		return
	}
	p, ok := resolveExisting(r.URL.Query().Get("name"))
	if !ok {
		http.NotFound(w, r)
		return
	}
	if err := os.Remove(p); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	setOrigin(filepath.Base(p), false)
	writeJSON(w, map[string]bool{"ok": true})
}

func handleNote(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodPost:
		var in struct {
			Text string `json:"text"`
		}
		if err := json.NewDecoder(io.LimitReader(r.Body, 128<<10)).Decode(&in); err != nil || strings.TrimSpace(in.Text) == "" {
			http.Error(w, "empty or too long", http.StatusBadRequest)
			return
		}
		if len(in.Text) > 64<<10 {
			http.Error(w, "text too long (max 64 KB) — send it as a file instead", http.StatusRequestEntityTooLarge)
			return
		}
		from := "Phone"
		if isLocal(r) {
			from = "PC"
		}
		notesMu.Lock()
		noteSeq++
		notes = append([]note{{noteSeq, in.Text, from, time.Now().UnixMilli()}}, notes...)
		if len(notes) > 50 {
			notes = notes[:50]
		}
		notesMu.Unlock()
		writeJSON(w, map[string]bool{"ok": true})
	case http.MethodDelete:
		id, _ := strconv.Atoi(r.URL.Query().Get("id"))
		notesMu.Lock()
		for i, n := range notes {
			if n.ID == id {
				notes = append(notes[:i], notes[i+1:]...)
				break
			}
		}
		notesMu.Unlock()
		writeJSON(w, map[string]bool{"ok": true})
	default:
		http.Error(w, "bad method", http.StatusMethodNotAllowed)
	}
}

func handleShow(w http.ResponseWriter, r *http.Request) {
	if !isLocal(r) || r.Method != http.MethodPost {
		http.Error(w, "PC only", http.StatusForbidden)
		return
	}
	p, ok := resolveExisting(r.URL.Query().Get("name"))
	if !ok {
		http.NotFound(w, r)
		return
	}
	if runtime.GOOS == "windows" {
		showInExplorer(p)
	} else {
		openFolder(shareDir())
	}
	writeJSON(w, map[string]bool{"ok": true})
}

func handleOpenFolder(w http.ResponseWriter, r *http.Request) {
	if !isLocal(r) || r.Method != http.MethodPost {
		http.Error(w, "PC only", http.StatusForbidden)
		return
	}
	openFolder(shareDir())
	writeJSON(w, map[string]bool{"ok": true})
}

// ---------- closing the PC window stops the app ----------

var lastPCSeen = time.Now()
var pcMu sync.Mutex

func touchPC() {
	pcMu.Lock()
	lastPCSeen = time.Now()
	pcMu.Unlock()
}

func handleBye(w http.ResponseWriter, r *http.Request) {
	if !isLocal(r) {
		http.Error(w, "PC only", http.StatusForbidden)
		return
	}
	if r.Method != http.MethodPost {
		http.Error(w, "POST only", http.StatusMethodNotAllowed)
		return
	}
	go exitWhenIdle(time.Now())
	w.WriteHeader(http.StatusNoContent)
}

var exitFn = os.Exit // replaced in tests
var reloadGrace = 4 * time.Second

// exitWhenIdle quits unless the window comes back (a reload) — but never while a phone
// is mid-transfer. Transfers can't hang forever: each one has a 60 s no-progress timeout.
func exitWhenIdle(at time.Time) {
	time.Sleep(reloadGrace) // a reload comes back within this time
	for {
		pcMu.Lock()
		reopened := lastPCSeen.After(at)
		pcMu.Unlock()
		if reopened {
			return
		}
		if atomic.LoadInt64(&activeTransfers) == 0 {
			exitFn(0)
			return
		}
		time.Sleep(time.Second)
	}
}
