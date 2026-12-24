package main

import (
	"crypto/tls"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// Real sockets: TLS and plain HTTP on one port, the connection cap, and the stall timeout.
func TestLiveServer(t *testing.T) {
	maxConnsPerIP = 20
	stallTimeout = time.Second
	defer func() { maxConnsPerIP = 48; smallBodyTimeout = 15 * time.Second; stallTimeout = 60 * time.Second }()
	cert := loadOrCreateCert()
	ln, _ := net.Listen("tcp", "0.0.0.0:0")
	srv := &http.Server{Handler: mux, ReadHeaderTimeout: 2 * time.Second, IdleTimeout: 5 * time.Second}
	go srv.Serve(newMuxListener(ln, cert))
	defer srv.Close()
	port := ln.Addr().(*net.TCPAddr).Port
	addr := fmt.Sprintf("127.0.0.1:%d", port)
	wifi := net.JoinHostPort(lanIP(), fmt.Sprint(port)) // the same server, reached like a phone would

	if strings.HasPrefix(wifi, "127.") {
		t.Skip("no network address here (Wine), so nothing can connect the way a phone does")
	}

	// TLS works and presents the pinned certificate
	cl := &http.Client{Transport: &http.Transport{Proxy: nil, TLSClientConfig: &tls.Config{InsecureSkipVerify: true}}}
	resp, err := cl.Get("https://" + addr + "/api/ping")
	if err != nil {
		t.Fatal(err)
	}
	if resp.TLS == nil || sha(resp.TLS.PeerCertificates[0].Raw) != certFP {
		t.Fatal("TLS cert mismatch")
	}
	resp.Body.Close()
	// plain HTTP from this PC works too
	pl := &http.Client{Transport: &http.Transport{Proxy: nil}}
	if r, err := pl.Get("http://" + addr + "/api/ping"); err != nil || r.StatusCode != 200 {
		t.Fatalf("plain local: %v", err)
	}

	// connection cap: idle sockets beyond the cap are refused, the server stays usable afterwards
	var conns []net.Conn
	for i := 0; i < 40; i++ {
		c, err := net.Dial("tcp", wifi)
		if err == nil {
			conns = append(conns, c)
		}
	}
	time.Sleep(300 * time.Millisecond)
	if r, err := pl.Get("http://" + addr + "/api/ping"); err != nil || r.StatusCode != 200 {
		t.Errorf("the PC's own window is locked out during a flood: %v", err)
	}
	var closed int32
	for _, c := range conns {
		c.SetReadDeadline(time.Now().Add(200 * time.Millisecond))
		if _, err := c.Read(make([]byte, 1)); err == io.EOF {
			atomic.AddInt32(&closed, 1)
		}
	}
	if closed < 15 {
		t.Errorf("expected ~20 of 40 idle connections refused, got %d", closed)
	}
	for _, c := range conns {
		c.Close()
	}
	time.Sleep(300 * time.Millisecond)
	if r, err := pl.Get("http://" + addr + "/api/ping"); err != nil || r.StatusCode != 200 {
		t.Fatalf("server unusable after flood: %v", err)
	}

	// a device that isn't linked announces data and never sends it: it must be let go
	smallBodyTimeout = time.Second
	for i := 0; i < 20; i++ {
		c, err := tls.Dial("tcp", wifi, &tls.Config{InsecureSkipVerify: true})
		if err != nil {
			t.Fatal(err)
		}
		defer c.Close()
		path := "/api/pair/request" // answered without a key
		if i%2 == 0 {
			path = "/api/note" // refused, but Go still waits for the announced data
		}
		io.WriteString(c, "POST "+path+" HTTP/1.1\r\nHost: x\r\nX-PD: 1\r\nContent-Length: 4000\r\n\r\n{")
	}
	time.Sleep(2500 * time.Millisecond)
	if resp, err := cl.Get("https://" + wifi + "/api/ping"); err != nil {
		t.Errorf("stalled requests still hold every connection: %v", err)
	} else {
		resp.Body.Close()
	}

	// a phone that stops sending mid-upload is dropped and the counter returns to 0
	tc, err := tls.Dial("tcp", addr, &tls.Config{InsecureSkipVerify: true})
	if err != nil {
		t.Fatal(err)
	}
	io.WriteString(tc, "POST /api/upload?name=stuck.bin HTTP/1.1\r\nHost: x\r\nX-Key: "+token+"\r\nContent-Length: 1000000\r\n\r\n"+strings.Repeat("a", 1000))
	time.Sleep(300 * time.Millisecond)
	if atomic.LoadInt64(&activeTransfers) != 1 {
		t.Fatalf("upload not counted: %d", activeTransfers)
	}
	time.Sleep(2 * time.Second) // > stallTimeout
	if n := atomic.LoadInt64(&activeTransfers); n != 0 {
		t.Errorf("stuck upload still holding PhoneDrop open: %d", n)
	}
	tc.Close()

	// Resume after Wi-Fi loss: the old connection is still "open" on the PC (no data, no
	// close). The retry must not wait for the 60 s timeout - it cuts the old one off.
	stallTimeout = 60 * time.Second
	rid := strings.Repeat("cd", 16)
	tc2, _ := tls.Dial("tcp", addr, &tls.Config{InsecureSkipVerify: true})
	io.WriteString(tc2, "POST /api/upload?name=resume.bin&rid="+rid+"&offset=0&total=2000 HTTP/1.1\r\nHost: x\r\nX-Key: "+token+"\r\nContent-Length: 2000\r\n\r\n"+strings.Repeat("a", 800))
	time.Sleep(300 * time.Millisecond) // 800 bytes arrive, then silence
	start := time.Now()
	st, _ := cl.Get("https://" + addr + "/api/upload/status?rid=" + rid + "&k=")
	st.Body.Close()
	req, _ := http.NewRequest("GET", "https://"+addr+"/api/upload/status?rid="+rid, nil)
	req.Header.Set("X-Key", token)
	resp, err = cl.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	var s struct{ Offset int64 }
	json.NewDecoder(resp.Body).Decode(&s)
	resp.Body.Close()
	req, _ = http.NewRequest("POST", fmt.Sprintf("https://%s/api/upload?name=resume.bin&rid=%s&offset=%d&total=2000", addr, rid, s.Offset), strings.NewReader(strings.Repeat("b", int(2000-s.Offset))))
	req.Header.Set("X-Key", token)
	resp, err = cl.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	var done struct {
		Done bool
		Name string
	}
	json.NewDecoder(resp.Body).Decode(&done)
	resp.Body.Close()
	if !done.Done || time.Since(start) > 5*time.Second || s.Offset != 800 {
		t.Errorf("resume: done=%v offset=%d took %v", done.Done, s.Offset, time.Since(start))
	}
	tc2.Close()
}
