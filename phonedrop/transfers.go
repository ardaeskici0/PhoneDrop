package main

// Transfers added in 2.0:
//   - resumable uploads: if the Wi-Fi drops, the phone continues where it stopped
//   - folder bundles: a folder dragged onto the PC window arrives as one .zip
//   - "open" for notifications, and remembering which files came from the phone

import (
	"archive/zip"
	"compress/flate"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"io"
	"math"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// ---------- where a file came from ----------

var (
	originMu sync.Mutex
	origins  = map[string]string{} // file name -> "phone"
)

func setOrigin(name string, fromPhone bool) {
	originMu.Lock()
	defer originMu.Unlock()
	if !fromPhone {
		delete(origins, name)
		return
	}
	if len(origins) > 1000 {
		origins = map[string]string{}
	}
	origins[name] = "phone"
}

func originOf(name string) string {
	originMu.Lock()
	defer originMu.Unlock()
	return origins[name]
}

// ---------- resumable uploads ----------
//
// POST   /api/upload?name=&rid=<32 hex>&offset=<bytes already sent>&total=<file size>
// GET    /api/upload/status?rid=   -> {"offset": n}  (plus "done" and "name" once finished)
// DELETE /api/upload/status?rid=   -> forget it and delete what arrived (cancelled)
//
// The partial file is kept (hidden) until it is complete, cancelled or abandoned, so a
// phone whose Wi-Fi drops can ask how far it got and send only the rest.

const maxSlots = 2000 // uploads remembered at once

const abandonedAfter = 30 * time.Minute // far longer than any phone keeps retrying

type upSlot struct {
	mu sync.Mutex // held by the one request that is writing

	// The rest is guarded by slotsMu.
	users int
	last  time.Time
	dir   string // where the upload started, even if the shared folder is changed meanwhile
	rc    *http.ResponseController
	cut   *atomic.Bool
	saved string // final name once complete
	total int64

	refused int // HTTP status, if the last attempt was turned down (see refuse)
	why     string

	cancelled bool // stays set: the cancel can overtake the upload it belongs to
}

var (
	slotsMu sync.Mutex
	slots   = map[string]*upSlot{}
)

func validRID(rid string) bool {
	b, err := hex.DecodeString(rid)
	return err == nil && len(b) == 16 && rid == strings.ToLower(rid)
}

func partialName(rid string) string { return ".pd-up-" + rid + ".part" }

// slotFor finds or adds an upload. Call with slotsMu held. A linked phone could make up any number
// of ids, so beyond maxSlots the one that has been idle longest is forgotten. Its partial file
// stays, so even then an upload can continue.
func slotFor(rid string) *upSlot {
	if s := slots[rid]; s != nil {
		return s
	}
	if len(slots) >= maxSlots {
		oldest := ""
		for id, s := range slots {
			if s.users == 0 && (oldest == "" || s.last.Before(slots[oldest].last)) {
				oldest = id
			}
		}
		delete(slots, oldest)
	}
	s := &upSlot{dir: shareDir(), last: time.Now()}
	slots[rid] = s
	return s
}

// takeSlot interrupts whoever is still writing this upload (an old connection that the
// phone has already given up on), then waits until it is ours.
func takeSlot(rid string, rc *http.ResponseController) (s *upSlot, cut *atomic.Bool) {
	cut = new(atomic.Bool)
	slotsMu.Lock()
	s = slotFor(rid)
	s.users++
	if s.cut != nil {
		s.cut.Store(true)
		s.rc.SetReadDeadline(time.Now())
	}
	s.cut, s.rc = cut, rc
	slotsMu.Unlock()
	s.mu.Lock()
	return s, cut
}

func (s *upSlot) release(cut *atomic.Bool) {
	slotsMu.Lock()
	s.users--
	s.last = time.Now()
	if s.cut == cut {
		s.cut, s.rc = nil, nil
	}
	slotsMu.Unlock()
	s.mu.Unlock()
}

func handleUploadStatus(w http.ResponseWriter, r *http.Request) {
	rid := r.URL.Query().Get("rid")
	if !validRID(rid) {
		http.Error(w, "bad id", http.StatusBadRequest)
		return
	}
	if r.Method == http.MethodDelete {
		s, cut := takeSlot(rid, http.NewResponseController(w))
		slotsMu.Lock()
		s.cancelled = true
		slotsMu.Unlock()
		os.Remove(filepath.Join(s.dir, partialName(rid)))
		s.release(cut)
		writeJSON(w, map[string]bool{"ok": true})
		return
	}
	slotsMu.Lock()
	dir, saved, total := shareDir(), "", int64(0)
	refused, why := 0, ""
	if s, ok := slots[rid]; ok {
		dir, saved, total, refused, why = s.dir, s.saved, s.total, s.refused, s.why
	}
	slotsMu.Unlock()
	if refused != 0 {
		http.Error(w, why, refused)
		return
	}
	if saved != "" {
		writeJSON(w, map[string]any{"offset": total, "done": true, "name": saved})
		return
	}
	var off int64
	if st, err := os.Stat(filepath.Join(dir, partialName(rid))); err == nil {
		off = st.Size()
	}
	writeJSON(w, map[string]int64{"offset": off})
}

func handleResumableUpload(w http.ResponseWriter, r *http.Request, rid string) {
	q := r.URL.Query()
	offset, err1 := strconv.ParseInt(q.Get("offset"), 10, 64)
	total, err2 := strconv.ParseInt(q.Get("total"), 10, 64)
	if !validRID(rid) || err1 != nil || err2 != nil || offset < 0 || total < 0 || offset > total {
		http.Error(w, "bad upload parameters", http.StatusBadRequest)
		return
	}
	name := safeName(q.Get("name"))
	rc := http.NewResponseController(w)
	transferStart()
	defer transferEnd()
	slot, cut := takeSlot(rid, rc)
	defer slot.release(cut)

	if slot.saved != "" {
		// Already complete: the Wi-Fi dropped just before our answer got through.
		// Say so again instead of saving the file twice.
		writeJSON(w, map[string]any{"done": true, "name": slot.saved})
		return
	}
	slotsMu.Lock()
	slot.refused, slot.why = 0, ""
	cancelled := slot.cancelled
	slotsMu.Unlock()
	if cancelled {
		http.Error(w, "cancelled", http.StatusGone)
		return
	}
	os.MkdirAll(slot.dir, 0o755) // it may have been deleted meanwhile
	pp := filepath.Join(slot.dir, partialName(rid))
	var have int64
	if st, err := os.Stat(pp); err == nil {
		have = st.Size()
	}
	if offset != have {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusConflict)
		json.NewEncoder(w).Encode(map[string]int64{"offset": have})
		return
	}
	room, free := claimSpace(total - have)
	if room == nil {
		refuse(w, rid, http.StatusInsufficientStorage, noSpaceMessage(free))
		return
	}
	defer room.release()
	f, err := os.OpenFile(pp, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
	if err != nil {
		saveFailed(w, r, rid, err)
		return
	}
	sw := &spaceWriter{w: f, room: room}
	n, _ := io.Copy(sw, io.LimitReader(&stallReader{r: r.Body, rc: rc, cut: cut}, total-have))
	if cerr := f.Close(); cerr != nil && sw.err == nil {
		sw.err = cerr
	}
	if sw.err != nil {
		os.Remove(pp)
		saveFailed(w, r, rid, sw.err)
		return
	}
	if have+n < total {
		// Interrupted, or the client sends in pieces: keep what we have.
		writeJSON(w, map[string]any{"done": false, "offset": have + n})
		return
	}
	saved, err := publish(pp, slot.dir, name, !isLocal(r))
	if err != nil {
		os.Remove(pp)
		saveFailed(w, r, rid, err)
		return
	}
	slotsMu.Lock()
	slot.saved, slot.total = saved, total
	slotsMu.Unlock()
	writeJSON(w, map[string]any{"done": true, "name": saved})
}

// ---------- folders: sent file by file, zipped on arrival ----------
//
// POST /api/bundle/start   {"name":"Holiday photos"}  -> {"id"}
// POST /api/upload?bundle=<id>&path=<relative/path>&mtime=<ms>   (each file)
// POST /api/bundle/finish?id=                          -> {"name":"Holiday photos.zip"}
// POST /api/bundle/cancel?id=
//
// While they wait, files are stored under plain numbers. Their real names only exist inside
// the zip, so names Windows or PhoneDrop would change (".env", very long paths) stay intact.

type bundleFile struct {
	rel   string // name inside the zip
	tmp   string
	mtime time.Time
}

type bundle struct {
	name string
	dir  string

	mu    sync.Mutex
	files []bundleFile
	seq   int
	busy  int       // files arriving right now
	last  time.Time // when something last arrived
}

var (
	bundlesMu sync.Mutex
	bundles   = map[string]*bundle{}
)

const bundlePrefix = ".pd-bundle-"

func bundleDir(id string) string { return filepath.Join(shareDir(), bundlePrefix+id) }

func handleBundleStart(w http.ResponseWriter, r *http.Request) {
	if !isLocal(r) || r.Method != http.MethodPost {
		http.Error(w, "PC only", http.StatusForbidden)
		return
	}
	var in struct {
		Name string `json:"name"`
	}
	json.NewDecoder(io.LimitReader(r.Body, 4096)).Decode(&in)
	name := "Folder"
	if strings.TrimSpace(in.Name) != "" {
		name = safeName(in.Name)
	}
	id := randomHex(16)
	d := bundleDir(id)
	if err := os.MkdirAll(d, 0o755); err != nil {
		http.Error(w, "cannot start: "+err.Error(), http.StatusInternalServerError)
		return
	}
	hideOnWindows(d)
	bundlesMu.Lock()
	bundles[id] = &bundle{name: name, dir: d, last: time.Now()}
	bundlesMu.Unlock()
	writeJSON(w, map[string]string{"id": id})
}

func getBundle(id string) (*bundle, bool) {
	bundlesMu.Lock()
	defer bundlesMu.Unlock()
	b, ok := bundles[id]
	return b, ok
}

// zipPath checks "a/b/c.txt" and keeps every name as it is, but refuses anything that could
// land outside the folder when the zip is unpacked.
func zipPath(p string) (string, bool) {
	p = strings.ReplaceAll(strings.ToValidUTF8(p, "_"), "\\", "/")
	var parts []string
	for _, seg := range strings.Split(p, "/") {
		if seg == "" || seg == "." {
			continue
		}
		if seg == ".." {
			return "", false
		}
		parts = append(parts, strings.Map(func(r rune) rune {
			if r < 32 || r == 0x7f || r == ':' {
				return '_'
			}
			return r
		}, seg))
	}
	out := strings.Join(parts, "/")
	return out, out != "" && len(out) <= 4096
}

func handleBundleFile(w http.ResponseWriter, r *http.Request, id string) {
	if !isLocal(r) {
		http.Error(w, "PC only", http.StatusForbidden)
		return
	}
	b, ok := getBundle(id)
	if !ok {
		http.Error(w, "unknown folder upload", http.StatusBadRequest)
		return
	}
	rel, ok := zipPath(r.URL.Query().Get("path"))
	if !ok {
		http.Error(w, "bad path", http.StatusBadRequest)
		return
	}
	need := max(r.ContentLength, 0)
	room, free := claimSpace(min(need, math.MaxInt64/2) * 2) // the zip needs the same space again
	if room == nil {
		refuse(w, "", http.StatusInsufficientStorage, noSpaceMessage(free))
		return
	}
	defer room.release()
	transferStart()
	defer transferEnd()
	b.mu.Lock()
	b.seq++
	b.busy++
	tmp := filepath.Join(b.dir, strconv.Itoa(b.seq))
	b.mu.Unlock()
	defer func() {
		b.mu.Lock()
		b.busy--
		b.last = time.Now()
		b.mu.Unlock()
	}()
	f, err := os.Create(tmp)
	if err != nil {
		http.Error(w, "cannot save: "+err.Error(), http.StatusInternalServerError)
		return
	}
	sw := &spaceWriter{w: f, room: room}
	_, err = io.Copy(sw, &stallReader{r: r.Body, rc: http.NewResponseController(w)})
	if cerr := f.Close(); cerr != nil && sw.err == nil {
		sw.err = cerr
	}
	if sw.err != nil {
		os.Remove(tmp)
		saveFailed(w, r, "", sw.err)
		return
	}
	if err != nil {
		os.Remove(tmp)
		http.Error(w, "upload interrupted", http.StatusBadRequest)
		return
	}
	mtime := time.Now()
	if ms, err := strconv.ParseInt(r.URL.Query().Get("mtime"), 10, 64); err == nil && ms > 0 {
		mtime = time.UnixMilli(ms)
	}
	b.mu.Lock()
	if i := slices.IndexFunc(b.files, func(f bundleFile) bool { return f.rel == rel }); i >= 0 { // sent again
		os.Remove(b.files[i].tmp)
		b.files[i] = bundleFile{rel, tmp, mtime}
	} else {
		b.files = append(b.files, bundleFile{rel, tmp, mtime})
	}
	b.mu.Unlock()
	writeJSON(w, map[string]bool{"ok": true})
}

// alreadyCompressed: photos, videos and archives gain nothing from compressing again.
func alreadyCompressed(name string) bool {
	switch strings.ToLower(path.Ext(name)) {
	case ".jpg", ".jpeg", ".png", ".gif", ".webp", ".heic", ".avif", ".mp4", ".mov", ".m4v", ".mkv", ".webm",
		".mp3", ".m4a", ".aac", ".ogg", ".opus", ".zip", ".7z", ".rar", ".gz", ".xz", ".bz2", ".docx", ".xlsx", ".pptx", ".apk":
		return true
	}
	return false
}

func zipFiles(files []bundleFile, dst string, room *claim) error {
	out, err := os.Create(dst)
	if err != nil {
		return err
	}
	sw := &spaceWriter{w: out, room: room}
	zw := zip.NewWriter(sw)
	// Every entry uses the Deflate format, at level 0 for files that are compressed already:
	// some phone unzip apps can't read "stored" entries written as a stream.
	level := flate.DefaultCompression
	zw.RegisterCompressor(zip.Deflate, func(w io.Writer) (io.WriteCloser, error) {
		return flate.NewWriter(w, level)
	})
	add := func(bf bundleFile) error {
		in, err := os.Open(bf.tmp)
		if err != nil {
			return err
		}
		defer in.Close()
		level = flate.DefaultCompression
		if alreadyCompressed(bf.rel) {
			level = flate.NoCompression
		}
		fw, err := zw.CreateHeader(&zip.FileHeader{Name: bf.rel, Method: zip.Deflate, Modified: bf.mtime})
		if err != nil {
			return err
		}
		_, err = io.Copy(fw, in)
		return err
	}
	for _, bf := range files {
		if err = add(bf); err != nil {
			break
		}
	}
	if cerr := zw.Close(); err == nil {
		err = cerr
	}
	if cerr := out.Close(); err == nil {
		err = cerr
	}
	if sw.err != nil {
		return sw.err
	}
	return err
}

func handleBundleFinish(w http.ResponseWriter, r *http.Request) {
	if !isLocal(r) || r.Method != http.MethodPost {
		http.Error(w, "PC only", http.StatusForbidden)
		return
	}
	transferStart()
	defer transferEnd()
	b := removeBundle(r.URL.Query().Get("id"))
	if b == nil {
		http.Error(w, "unknown folder upload", http.StatusBadRequest)
		return
	}
	defer os.RemoveAll(b.dir)
	b.mu.Lock()
	files := b.files
	b.mu.Unlock()
	if len(files) == 0 {
		http.Error(w, "the folder is empty", http.StatusBadRequest)
		return
	}
	dir := filepath.Dir(b.dir)
	tmp := filepath.Join(dir, ".pd-up-"+randomHex(16)+".part")
	// Photos and videos don't get smaller in a zip, so that much room is needed for certain.
	// Other files may shrink a lot: for those zipFiles checks while it writes.
	var sure int64
	for _, bf := range files {
		if st, err := os.Stat(bf.tmp); err == nil && alreadyCompressed(bf.rel) {
			sure += st.Size()
		}
	}
	room, free := claimSpace(sure)
	if room == nil {
		refuse(w, "", http.StatusInsufficientStorage, noSpaceMessage(free))
		return
	}
	defer room.release()
	if err := zipFiles(files, tmp, room); err != nil {
		os.Remove(tmp)
		saveFailed(w, r, "", err)
		return
	}
	saved, err := publish(tmp, dir, b.name+".zip", false)
	if err != nil {
		os.Remove(tmp)
		saveFailed(w, r, "", err)
		return
	}
	writeJSON(w, map[string]any{"name": saved, "files": len(files)})
}

func removeBundle(id string) *bundle {
	bundlesMu.Lock()
	defer bundlesMu.Unlock()
	b := bundles[id]
	delete(bundles, id)
	return b
}

func handleBundleCancel(w http.ResponseWriter, r *http.Request) {
	if !isLocal(r) || r.Method != http.MethodPost {
		http.Error(w, "PC only", http.StatusForbidden)
		return
	}
	if b := removeBundle(r.URL.Query().Get("id")); b != nil {
		os.RemoveAll(b.dir)
	}
	writeJSON(w, map[string]bool{"ok": true})
}

// ---------- open a file (from a notification) ----------

// safeToOpen lists the kinds of file that opening only displays. Anything else (programs,
// scripts such as .py, shortcuts, disk images, Office files with macros, and types nobody
// thought of) is shown in its folder instead, so a click never runs a received file.
func safeToOpen(name string) bool {
	if _, media := safeInlineType(name); media {
		return true
	}
	switch strings.ToLower(filepath.Ext(name)) {
	case ".heic", ".heif", ".tif", ".tiff", ".mov", ".mkv", ".avi", ".3gp", ".aac", ".flac",
		".pdf", ".txt", ".md", ".csv", ".docx", ".xlsx", ".pptx", ".odt", ".ods", ".odp", ".epub", ".zip":
		return true
	}
	return false
}

func handleOpen(w http.ResponseWriter, r *http.Request) {
	if !isLocal(r) || r.Method != http.MethodPost {
		http.Error(w, "PC only", http.StatusForbidden)
		return
	}
	p, ok := resolveExisting(r.URL.Query().Get("name"))
	if !ok {
		http.NotFound(w, r)
		return
	}
	if !safeToOpen(p) {
		showInExplorer(p)
		writeJSON(w, map[string]string{"did": "shown"})
		return
	}
	openWithDefaultApp(p)
	writeJSON(w, map[string]string{"did": "opened"})
}

// ---------- housekeeping ----------

// cleanLeftovers removes abandoned uploads, and folder uploads that nobody is working on
// (for example, if the PC was switched off mid-transfer).
func cleanLeftovers() {
	slotsMu.Lock()
	busy := map[string]bool{}
	for rid, s := range slots {
		if s.users == 0 && time.Since(s.last) > abandonedAfter {
			delete(slots, rid)
			os.Remove(filepath.Join(s.dir, partialName(rid)))
		} else {
			busy[partialName(rid)] = true
		}
	}
	slotsMu.Unlock()
	bundlesMu.Lock()
	for id, b := range bundles { // the window was closed or reloaded half-way
		b.mu.Lock()
		if b.busy == 0 && time.Since(b.last) > abandonedAfter {
			delete(bundles, id)
			os.RemoveAll(b.dir)
		}
		b.mu.Unlock()
	}
	bundlesMu.Unlock()
	entries, err := os.ReadDir(shareDir())
	if err != nil {
		return
	}
	for _, e := range entries {
		n := e.Name()
		p := filepath.Join(shareDir(), n)
		switch {
		case strings.HasPrefix(n, ".pd-up-") && strings.HasSuffix(n, ".part") && !busy[n]:
			if info, err := e.Info(); err == nil && time.Since(info.ModTime()) > abandonedAfter {
				os.Remove(p)
			}
		case strings.HasPrefix(n, bundlePrefix) && e.IsDir():
			if _, active := getBundle(strings.TrimPrefix(n, bundlePrefix)); !active {
				if info, err := e.Info(); err == nil && time.Since(info.ModTime()) > abandonedAfter {
					os.RemoveAll(p)
				}
			}
		}
	}
}

func housekeeping() {
	for {
		cleanLeftovers()
		time.Sleep(10 * time.Minute)
	}
}

func randomHex(n int) string {
	b := make([]byte, n)
	rand.Read(b) // never fails (Go 1.24+)
	return hex.EncodeToString(b)
}
