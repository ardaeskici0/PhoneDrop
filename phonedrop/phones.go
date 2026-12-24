package main

// The phones and browsers linked to this PC. Each has its own key, so one can be removed
// (lost, sold) without touching the others. Only a fingerprint of each key is stored.

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"
)

type phone struct {
	ID     string `json:"id"`
	Name   string `json:"name"`
	Hash   string `json:"hash"`            // SHA-256 of its key
	Device string `json:"phone,omitempty"` // random number the app keeps, so linking again replaces the entry
	Seen   int64  `json:"seen"`            // last contact, ms
	// Until 2.1 all phones shared one key. That key is one entry here (Shared). When an updated
	// phone starts using its own key instead (Swapped), the shared one ends at SharedUntil.
	Shared      bool  `json:"shared,omitempty"`
	SharedUntil int64 `json:"sharedUntil,omitempty"`
	Swapped     bool  `json:"swapped,omitempty"`

	conns map[net.Conn]int // connections in use right now
}

type phoneBook struct {
	PC     string   `json:"pc"` // how linked phones recognise this PC in its announcements
	Phones []*phone `json:"phones"`
}

var (
	phonesMu sync.Mutex
	book     phoneBook
	savedAt  time.Time
	linkOnce string // secret in the "without the app" QR code; works once

	// How long transfers that still use the shared key may go on after a phone swapped it.
	sharedKeyGrace = time.Hour
)

const (
	activeFor  = 12 * time.Second // the page asks for news every 1.5 s
	saveSeenAt = 10 * time.Minute
)

func randomKey() string { return randomHex(16) }

func hashKey(k string) string {
	h := sha256.Sum256([]byte("phonedrop-key:" + k))
	return hex.EncodeToString(h[:])
}

func settingsDir() string {
	cfg, err := os.UserConfigDir()
	if err != nil {
		cfg = shareDir()
	}
	dir := filepath.Join(cfg, appName)
	os.MkdirAll(dir, 0o700)
	return dir
}

func loadPhones() {
	phonesMu.Lock()
	defer phonesMu.Unlock()
	dir := settingsDir()
	file, oldKey := filepath.Join(dir, "phones.json"), filepath.Join(dir, "key-v2.txt")
	book, linkOnce = phoneBook{}, randomKey()
	b, err := os.ReadFile(file)
	switch {
	case err == nil:
		if json.Unmarshal(b, &book) == nil && book.PC != "" {
			book.Phones = slices.DeleteFunc(book.Phones, func(p *phone) bool { return p == nil || p.Hash == "" })
			for _, p := range book.Phones {
				if p.ID == "" { // without one, Remove couldn't tell which phone is meant
					p.ID = randomHex(8)
				}
			}
			os.Remove(oldKey)
			return
		}
		os.Rename(file, file+".damaged") // phones have to be linked again
		book = phoneBook{}
	case !errors.Is(err, os.ErrNotExist):
		// It is there but can't be read. Starting anyway would overwrite it and unlink every phone.
		fail("Could not read %s: %v", file, err)
	default:
		// First start of 2.2: phones linked with an older version keep working.
		if b, err := os.ReadFile(oldKey); err == nil {
			if k := strings.TrimSpace(string(b)); len(k) >= 16 {
				book.PC = oldPCID(k)
				book.Phones = []*phone{{ID: randomHex(8), Name: "Phone linked earlier", Hash: hashKey(k), Shared: true}}
			}
		}
	}
	if book.PC == "" {
		book.PC = randomHex(6)
	}
	if savePhones() == nil {
		os.Remove(oldKey)
	}
}

func oldPCID(key string) string {
	h := sha256.Sum256([]byte("phonedrop:" + key))
	return hex.EncodeToString(h[:])[:12]
}

// pcID lets the app recognise "its" PC in announcements without revealing anything secret.
func pcID() string {
	phonesMu.Lock()
	defer phonesMu.Unlock()
	return book.PC
}

// savePhones never leaves half a file behind. Call with phonesMu held.
func savePhones() error {
	b, _ := json.MarshalIndent(book, "", " ")
	file := filepath.Join(settingsDir(), "phones.json")
	if err := writeSynced(file+".new", b); err != nil {
		return err
	}
	savedAt = time.Now()
	return os.Rename(file+".new", file)
}

// writeSynced returns once the data is really on the disk, so a power cut can't leave an empty file.
func writeSynced(file string, b []byte) error {
	f, err := os.OpenFile(file, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	_, err = f.Write(b)
	if err == nil {
		err = f.Sync()
	}
	return errors.Join(err, f.Close())
}

// addPhone links a phone and returns its new key. An earlier link of the same phone ends.
func addPhone(name, device string) (key string, err error) {
	phonesMu.Lock()
	defer phonesMu.Unlock()
	return addPhoneLocked(name, device, false)
}

func addPhoneLocked(name, device string, swapped bool) (string, error) {
	if device != "" {
		dropPhones(func(p *phone) bool {
			if p.Device == device {
				swapped = swapped || p.Swapped
				return true
			}
			return false
		})
	}
	key := randomKey()
	book.Phones = append(book.Phones, &phone{ID: randomHex(8), Name: name, Hash: hashKey(key),
		Device: device, Seen: time.Now().UnixMilli(), Swapped: swapped})
	return key, savePhones()
}

// dropPhones removes the matching phones and ends whatever they are doing. Call with phonesMu held.
func dropPhones(match func(*phone) bool) (n int) {
	keep := []*phone{}
	for _, p := range book.Phones {
		if !match(p) {
			keep = append(keep, p)
			continue
		}
		n++
		for c := range p.conns {
			go c.Close() // closing TLS may wait for the other side
		}
	}
	book.Phones = keep
	return n
}

// enter checks a key. While the request runs, its connection is remembered, so that removing
// the phone can cut it off; call leave when the request is done.
func enter(key string, c net.Conn) (p *phone, leave func(), ok bool) {
	if key == "" {
		return nil, nil, false
	}
	hash, now := hashKey(key), time.Now()
	phonesMu.Lock()
	defer phonesMu.Unlock()
	for _, x := range book.Phones {
		if x.Hash == hash {
			p = x
		}
	}
	if p == nil {
		return nil, nil, false
	}
	if p.SharedUntil != 0 && now.UnixMilli() > p.SharedUntil {
		dropPhones(func(x *phone) bool { return x == p })
		savePhones()
		return nil, nil, false
	}
	p.Seen = now.UnixMilli()
	if p.Swapped { // it has its own key now, so the shared one isn't needed much longer
		for _, x := range book.Phones {
			if x.Shared && x.SharedUntil == 0 {
				x.SharedUntil = now.Add(sharedKeyGrace).UnixMilli()
				savedAt = time.Time{}
			}
		}
	}
	if now.Sub(savedAt) > saveSeenAt {
		savePhones()
	}
	if c != nil {
		if p.conns == nil {
			p.conns = map[net.Conn]int{}
		}
		p.conns[c]++
	}
	return p, func() {
		if c == nil {
			return
		}
		phonesMu.Lock()
		defer phonesMu.Unlock()
		if p.conns[c]--; p.conns[c] <= 0 {
			delete(p.conns, c)
		}
	}, true
}

type connKey struct{}

func rememberConn(ctx context.Context, c net.Conn) context.Context {
	return context.WithValue(ctx, connKey{}, c)
}

func connOf(r *http.Request) net.Conn {
	c, _ := r.Context().Value(connKey{}).(net.Conn)
	return c
}

type phoneRow struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	Now  bool   `json:"now,omitempty"`  // connected right now
	Seen int64  `json:"seen,omitempty"` // otherwise: last contact, to the minute
}

// phoneList is what the PC window shows. It only changes when there is something new to show.
func phoneList() []phoneRow {
	phonesMu.Lock()
	defer phonesMu.Unlock()
	out := []phoneRow{}
	now := time.Now()
	for _, p := range book.Phones {
		if p.SharedUntil != 0 {
			continue // its phone is listed with its own key; removing that ends this one too
		}
		r := phoneRow{ID: p.ID, Name: p.Name}
		seen := time.UnixMilli(p.Seen)
		if len(p.conns) > 0 || now.Sub(seen) < activeFor {
			r.Now = true
		} else if p.Seen != 0 {
			r.Seen = seen.Truncate(time.Minute).UnixMilli()
		}
		out = append(out, r)
	}
	sort.SliceStable(out, func(i, j int) bool { return strings.ToLower(out[i].Name) < strings.ToLower(out[j].Name) })
	return out
}

// POST /api/phone/remove?id= — only from the PC window.
func handlePhoneRemove(w http.ResponseWriter, r *http.Request) {
	if !isLocal(r) || r.Method != http.MethodPost {
		http.Error(w, "PC only", http.StatusForbidden)
		return
	}
	id := r.URL.Query().Get("id")
	phonesMu.Lock()
	swapped := false
	n := dropPhones(func(p *phone) bool {
		swapped = swapped || (p.ID == id && p.Swapped)
		return p.ID == id
	})
	if swapped {
		// This phone also knew the shared key.
		dropPhones(func(p *phone) bool { return p.SharedUntil != 0 })
	}
	var err error
	if n > 0 {
		err = savePhones()
	}
	phonesMu.Unlock()
	if n == 0 {
		http.NotFound(w, r)
		return
	}
	if err != nil {
		http.Error(w, "Removed, but only until PhoneDrop closes: the settings can't be saved", http.StatusInternalServerError)
		return
	}
	writeJSON(w, map[string]bool{"ok": true})
}

// POST /api/key/renew — a phone linked before 2.2 swaps the shared key for one of its own.
func handleKeyRenew(w http.ResponseWriter, r *http.Request) {
	if r.TLS == nil || r.Method != http.MethodPost {
		http.Error(w, "HTTPS POST only", http.StatusForbidden)
		return
	}
	name, device := readPhoneName(r)
	hash := hashKey(r.Header.Get("X-Key"))
	phonesMu.Lock()
	defer phonesMu.Unlock()
	for _, p := range book.Phones {
		if p.Hash == hash && p.Shared {
			key, err := addPhoneLocked(name, device, true)
			if err != nil {
				http.Error(w, "can't save", http.StatusInternalServerError)
				return
			}
			writeJSON(w, map[string]any{"key": key, "pcid": book.PC})
			return
		}
	}
	http.Error(w, "this phone already has its own key", http.StatusConflict)
}

// readPhoneName reads {"name":…,"phone":…} as sent by the app.
func readPhoneName(r *http.Request) (name, device string) {
	var in struct {
		Name  string `json:"name"`
		Phone string `json:"phone"`
	}
	json.NewDecoder(io.LimitReader(r.Body, 4096)).Decode(&in)
	name = strings.Map(func(r rune) rune {
		if r < 32 || r == 0x7f || reversing(r) || directionMark(r) {
			return -1
		}
		return r
	}, strings.ToValidUTF8(in.Name, ""))
	name = strings.TrimSpace(truncUTF8(name, 60))
	if name == "" {
		name = "A phone"
	}
	if b, err := hex.DecodeString(in.Phone); err == nil && len(b) == 16 {
		device = in.Phone
	}
	return name, device
}

// ---- the QR code for using PhoneDrop without the app ----

func linkCode() string {
	phonesMu.Lock()
	defer phonesMu.Unlock()
	return linkOnce
}

// useLinkCode links a browser with the code from the QR picture. A new code replaces it at once.
func useLinkCode(code, userAgent string) (key string, ok bool) {
	phonesMu.Lock()
	defer phonesMu.Unlock()
	if hashKey(code) != hashKey(linkOnce) {
		return "", false
	}
	linkOnce = randomKey()
	key, _ = addPhoneLocked(browserName(userAgent), "", false)
	return key, true
}

func browserName(ua string) string {
	for _, k := range []string{"iPhone", "iPad", "Android", "Windows", "Macintosh", "Linux"} {
		if strings.Contains(ua, k) {
			return strings.Replace(k, "Macintosh", "Mac", 1) + " browser"
		}
	}
	return "Browser"
}
