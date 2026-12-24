package main

// Pairing for the Android app (approve on the PC, no QR needed),
// a UDP "I'm here" beacon so the app can find the PC, and firewall endpoints.

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"slices"
	"sort"
	"sync"
	"sync/atomic"
	"time"
)

const beaconPort = 8766

var serverPort int

var activeTransfers int64

func transferStart() { atomic.AddInt64(&activeTransfers, 1) }
func transferEnd()   { atomic.AddInt64(&activeTransfers, -1) }

type pairReq struct {
	ID      string `json:"id"`
	Name    string `json:"name"`
	Status  string `json:"status"` // committed | pending | allowed | denied
	Code    string `json:"code"`   // 6 digits shown on PC and phone
	ns      string // PC's secret nonce, revealed only after the phone sends its own
	Created int64  `json:"created"`
	from    string // requesting IP
	device  string // the app's own random number, see phone.Device
}

var (
	pairMu   sync.Mutex
	pairReqs = map[string]*pairReq{}
)

// How often phones may ask to be linked. The 6-digit code protects against a device in the middle
// only if that device gets few tries: it knows the code your phone shows, and every new request
// makes the PC pick another code, one of which will match in the end. Without a limit it could
// try thousands a second. Refused requests don't count and don't replace a waiting one.
const (
	linkTriesPerDevice = 5
	linkTriesTotal     = 10 // an attacker can use many addresses
	linkTriesWithin    = time.Minute
)

type linkTry struct {
	from string
	at   time.Time
}

var linkTries []linkTry // guarded by pairMu

func mayTryLink(from string) bool {
	now, mine := time.Now(), 0
	linkTries = slices.DeleteFunc(linkTries, func(t linkTry) bool { return now.Sub(t.at) >= linkTriesWithin })
	for _, t := range linkTries {
		if t.from == from {
			mine++
		}
	}
	if mine >= linkTriesPerDevice || len(linkTries) >= linkTriesTotal {
		return false
	}
	linkTries = append(linkTries, linkTry{from, now})
	return true
}

// cleanPairs drops requests that never finished the code exchange (30 s) and all
// others after 3 minutes, so junk requests can't block linking for long.
func cleanPairs() {
	now := time.Now()
	for id, p := range pairReqs {
		age := now.Sub(time.UnixMilli(p.Created))
		if (p.Status == "committed" && age > 30*time.Second) || age > 3*time.Minute {
			delete(pairReqs, id)
		}
	}
}

// replaceFrom drops this device's earlier unanswered request: someone who cancels on the
// phone and taps the PC again must not be locked out by their own old request.
func replaceFrom(from string) (othersOpen int) {
	for id, p := range pairReqs {
		if p.Status != "committed" && p.Status != "pending" {
			continue
		}
		if p.from == from {
			delete(pairReqs, id)
		} else {
			othersOpen++
		}
	}
	return
}

func pendingPairs() []pairReq {
	pairMu.Lock()
	defer pairMu.Unlock()
	cleanPairs()
	out := []pairReq{}
	for _, p := range pairReqs {
		if p.Status == "pending" {
			out = append(out, *p)
		}
	}
	// Always the same order. Otherwise, with two phones waiting, their Allow buttons
	// could swap places just as you click.
	sort.Slice(out, func(i, j int) bool {
		if out[i].Created != out[j].Created {
			return out[i].Created < out[j].Created
		}
		return out[i].ID < out[j].ID
	})
	return out
}

// POST /api/pair/request  {"name":"Galaxy A52"}  — from a phone, no key yet.
func handlePairRequest(w http.ResponseWriter, r *http.Request) {
	if r.TLS == nil {
		http.Error(w, "HTTPS only", http.StatusForbidden)
		return
	}
	if r.Method != http.MethodPost {
		http.Error(w, "POST only", http.StatusMethodNotAllowed)
		return
	}
	name, device := readPhoneName(r)
	from, _, _ := net.SplitHostPort(r.RemoteAddr)
	b := make([]byte, 9)
	rand.Read(b)
	id := hex.EncodeToString(b)
	pairMu.Lock()
	cleanPairs()
	if !mayTryLink(from) || replaceFrom(from) >= 8 {
		pairMu.Unlock()
		http.Error(w, "busy", http.StatusTooManyRequests)
		return
	}
	nb := make([]byte, 16)
	rand.Read(nb)
	ns := hex.EncodeToString(nb)
	pairReqs[id] = &pairReq{ID: id, Name: name, Status: "committed", ns: ns, Created: time.Now().UnixMilli(), from: from, device: device}
	pairMu.Unlock()
	// Step 1 of 3: commit to our nonce before seeing the phone's, so neither side
	// (nor anyone in the middle) can steer the 6-digit code.
	writeJSON(w, map[string]string{"id": id, "host": hostName, "commit": commitFor(certFP, ns)})
}

func commitFor(fp, ns string) string {
	h := sha256.Sum256([]byte("phonedrop-commit:" + fp + ":" + ns))
	return hex.EncodeToString(h[:])
}

// POST /api/pair/nonce?id=  {"nonce":"<32 hex>"} — step 2: phone sends its nonce,
// step 3: PC reveals its own. Only now does the request (and code) appear on the PC.
func handlePairNonce(w http.ResponseWriter, r *http.Request) {
	if r.TLS == nil || r.Method != http.MethodPost {
		http.Error(w, "HTTPS POST only", http.StatusForbidden)
		return
	}
	var in struct {
		Nonce string `json:"nonce"`
	}
	json.NewDecoder(io.LimitReader(r.Body, 1024)).Decode(&in)
	if b, err := hex.DecodeString(in.Nonce); err != nil || len(b) != 16 {
		http.Error(w, "bad nonce", http.StatusBadRequest)
		return
	}
	pairMu.Lock()
	defer pairMu.Unlock()
	p, ok := pairReqs[r.URL.Query().Get("id")]
	if !ok || p.Status != "committed" {
		http.Error(w, "unknown or used request", http.StatusBadRequest)
		return
	}
	p.Code = sasCode(certFP, in.Nonce, p.ns)
	p.Status = "pending"
	writeJSON(w, map[string]string{"reveal": p.ns})
}

// GET /api/pair/status?id=  — phone polls; gets the key once, after approval.
func handlePairStatus(w http.ResponseWriter, r *http.Request) {
	if r.TLS == nil {
		http.Error(w, "HTTPS only", http.StatusForbidden)
		return
	}
	id := r.URL.Query().Get("id")
	pairMu.Lock()
	defer pairMu.Unlock()
	p, ok := pairReqs[id]
	if !ok {
		writeJSON(w, map[string]string{"status": "expired"})
		return
	}
	switch p.Status {
	case "allowed":
		delete(pairReqs, id)                 // the key is handed out exactly once
		key, _ := addPhone(p.Name, p.device) // if it can't be saved, it works until PhoneDrop closes
		writeJSON(w, map[string]any{"status": "allowed", "key": key, "own": true, "pcid": pcID(), "host": hostName, "fp": certFP})
	case "denied":
		delete(pairReqs, id)
		writeJSON(w, map[string]string{"status": "denied"})
	default:
		writeJSON(w, map[string]string{"status": p.Status})
	}
}

// POST /api/pair/answer?id=&allow=1 — only from the PC window.
func handlePairAnswer(w http.ResponseWriter, r *http.Request) {
	if !isLocal(r) || r.Method != http.MethodPost {
		http.Error(w, "PC only", http.StatusForbidden)
		return
	}
	id := r.URL.Query().Get("id")
	pairMu.Lock()
	if p, ok := pairReqs[id]; ok && p.Status == "pending" {
		if r.URL.Query().Get("allow") == "1" {
			p.Status = "allowed"
		} else {
			p.Status = "denied"
		}
	}
	pairMu.Unlock()
	writeJSON(w, map[string]bool{"ok": true})
}

func handleFirewall(w http.ResponseWriter, r *http.Request) {
	if !isLocal(r) {
		http.Error(w, "PC only", http.StatusForbidden)
		return
	}
	if r.Method == http.MethodPost {
		var in struct {
			MakePrivate bool `json:"makePrivate"`
		}
		json.NewDecoder(io.LimitReader(r.Body, 1024)).Decode(&in)
		if err := fixFirewall(in.MakePrivate); err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		writeJSON(w, map[string]bool{"ok": true})
		return
	}
	if r.URL.Query().Get("fresh") == "1" {
		forgetNetwork()
	}
	missing, private := firewallRuleMissing(), onPrivateNetwork()
	writeJSON(w, map[string]bool{"needsFix": missing || !private, "ruleMissing": missing, "publicNetwork": !private, "workNetwork": currentNetwork() == "DomainAuthenticated"})
}

// onPrivateNetwork: only there does PhoneDrop announce itself, and only there does its firewall
// rule let phones in. Not on public networks, and not on the managed network of a company or
// school. If Windows can't tell, it counts as private.
func onPrivateNetwork() bool {
	k := currentNetwork()
	return k == "" || k == "Private"
}

// currentNetwork remembers Windows' answer, because asking means starting PowerShell.
// It asks again when the PC's address changes, after sleep, or every 10 minutes.
var (
	netMu    sync.Mutex
	netKnown bool
	netKind  string
	netAddr  string
	netAt    time.Time
)

const netRecheck = 10 * time.Minute

func currentNetwork() string {
	netMu.Lock()
	defer netMu.Unlock()
	addr := lanIP()
	now := time.Now().Round(0) // wall clock, so time spent asleep counts
	if !netKnown || addr != netAddr || now.Sub(netAt) > netRecheck || now.Before(netAt) {
		netKind, netAddr, netAt, netKnown = networkKind(), addr, now, true
	}
	return netKind
}

func forgetNetwork() {
	netMu.Lock()
	netKnown = false
	netMu.Unlock()
}

// beacon broadcasts "PHONEDROP1 <pcid> <port> <hostname>" every 2 s on the LAN —
// but only on private networks (not in cafés, hotels, at work or school), so the PC doesn't
// announce its name there. Phones can't connect on those networks anyway.
func beacon() {
	for {
		if onPrivateNetwork() {
			sendBeacon()
		}
		before := time.Now().Round(0)
		time.Sleep(2 * time.Second)
		if time.Now().Round(0).Sub(before) > 15*time.Second {
			forgetNetwork() // the PC was asleep and may have woken up somewhere else
		}
	}
}

func sendBeacon() {
	msg := []byte(fmt.Sprintf("PHONEDROP1 %s %d %s", pcID(), serverPort, hostName))
	targets := map[string]bool{"255.255.255.255": true}
	ifs, _ := net.Interfaces()
	for _, ifc := range ifs {
		if ifc.Flags&net.FlagUp == 0 || ifc.Flags&net.FlagBroadcast == 0 || ifc.Flags&net.FlagLoopback != 0 {
			continue
		}
		addrs, _ := ifc.Addrs()
		for _, a := range addrs {
			n, ok := a.(*net.IPNet)
			if !ok || n.IP.To4() == nil {
				continue
			}
			ip := n.IP.To4()
			bc := make(net.IP, 4)
			for i := range ip {
				bc[i] = ip[i] | ^n.Mask[len(n.Mask)-4+i]
			}
			targets[bc.String()] = true
		}
	}
	c, err := net.ListenPacket("udp4", ":0")
	if err != nil {
		return
	}
	defer c.Close()
	for t := range targets {
		c.WriteTo(msg, &net.UDPAddr{IP: net.ParseIP(t), Port: beaconPort})
	}
}

// allLANIPs lists addresses the phone could use, for showing on the PC.
func allLANIPs() []string {
	first := lanIP()
	out := []string{first}
	ifs, _ := net.Interfaces()
	for _, ifc := range ifs {
		if ifc.Flags&net.FlagUp == 0 || ifc.Flags&net.FlagLoopback != 0 {
			continue
		}
		addrs, _ := ifc.Addrs()
		for _, a := range addrs {
			if n, ok := a.(*net.IPNet); ok && n.IP.To4() != nil && n.IP.IsPrivate() && n.IP.String() != first {
				out = append(out, n.IP.String())
			}
		}
	}
	return out
}
