package main

// HTTPS for everything that crosses the Wi-Fi.
//  - The PC creates its own certificate once and keeps it.
//  - One port serves both: TLS connections (phone) and plain HTTP, which is only
//    honoured for the PC's own window on localhost. Plain HTTP from the network
//    is redirected to HTTPS without being served.

import (
	"bufio"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/binary"
	"encoding/hex"
	"encoding/pem"
	"errors"
	"fmt"
	"math/big"
	"net"
	"os"
	"path/filepath"
	"sync"
	"time"
)

var certFP string // SHA-256 of the certificate (hex), what the phone pins

func configDir() string {
	cfg, err := os.UserConfigDir()
	if err != nil {
		cfg = os.TempDir()
	}
	d := filepath.Join(cfg, appName)
	os.MkdirAll(d, 0o700)
	return d
}

func loadOrCreateCert() tls.Certificate {
	dir := configDir()
	cp, kp := filepath.Join(dir, "cert.pem"), filepath.Join(dir, "cert-key.pem")
	if c, err := tls.LoadX509KeyPair(cp, kp); err == nil && len(c.Certificate) > 0 {
		setFP(c.Certificate[0])
		return c
	}
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		fail("Could not create a security certificate: %v", err)
	}
	serial, _ := rand.Int(rand.Reader, new(big.Int).Lsh(big.NewInt(1), 127))
	tmpl := x509.Certificate{
		SerialNumber:          serial,
		Subject:               pkix.Name{CommonName: "PhoneDrop " + hostName},
		NotBefore:             time.Now().Add(-time.Hour),
		NotAfter:              time.Now().AddDate(20, 0, 0),
		KeyUsage:              x509.KeyUsageDigitalSignature,
		ExtKeyUsage:           []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		BasicConstraintsValid: true,
		DNSNames:              []string{"phonedrop.local"},
	}
	der, err := x509.CreateCertificate(rand.Reader, &tmpl, &tmpl, &key.PublicKey, key)
	if err != nil {
		fail("Could not create a security certificate: %v", err)
	}
	kd, _ := x509.MarshalECPrivateKey(key)
	os.WriteFile(cp, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}), 0o600)
	os.WriteFile(kp, pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: kd}), 0o600)
	setFP(der)
	return tls.Certificate{Certificate: [][]byte{der}, PrivateKey: key}
}

func setFP(der []byte) {
	h := sha256.Sum256(der)
	certFP = hex.EncodeToString(h[:])
}

// sasCode is the 6-digit code shown on both PC and phone while linking.
// It mixes the certificate the phone actually received with a nonce from each side
// (the PC's was committed before the phone chose its own), so a device in the middle
// can't make the two screens agree except by a one-in-a-million guess.
func sasCode(fp, phoneNonce, pcNonce string) string {
	h := sha256.Sum256([]byte("phonedrop-sas:" + fp + ":" + phoneNonce + ":" + pcNonce))
	n := binary.BigEndian.Uint32(h[:4]) % 1000000
	return fmt.Sprintf("%03d %03d", n/1000, n%1000)
}

// ---- one port, TLS or plain ----

type peekConn struct {
	net.Conn
	r       *bufio.Reader
	release func()
	once    sync.Once
}

func (p *peekConn) Read(b []byte) (int, error) { return p.r.Read(b) }
func (p *peekConn) Close() error {
	p.once.Do(p.release)
	return p.Conn.Close()
}

// Connection caps, so a device on the Wi-Fi can't exhaust the PC by opening thousands of
// connections: a total, and a share per device, so one device can't use up everyone's.
// The PC's own window doesn't count and always gets through.
var (
	maxConns      = 256
	maxConnsPerIP = 48
)

type muxListener struct {
	inner net.Listener
	cfg   *tls.Config
	ch    chan net.Conn
	done  chan struct{}
	err   error // why done was closed

	mu    sync.Mutex
	total int
	perIP map[string]int
}

func newMuxListener(inner net.Listener, cert tls.Certificate) net.Listener {
	m := &muxListener{
		inner: inner,
		cfg:   &tls.Config{Certificates: []tls.Certificate{cert}, MinVersion: tls.VersionTLS12},
		ch:    make(chan net.Conn, 16),
		done:  make(chan struct{}),
		perIP: map[string]int{},
	}
	go m.loop()
	return m
}

// admit reserves a slot for a connection; the returned func gives it back.
func (m *muxListener) admit(c net.Conn) (release func(), ok bool) {
	host, _, _ := net.SplitHostPort(c.RemoteAddr().String())
	if ip := net.ParseIP(host); ip != nil && ip.IsLoopback() {
		return func() {}, true
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.total >= maxConns || m.perIP[host] >= maxConnsPerIP {
		return nil, false
	}
	m.total++
	m.perIP[host]++
	return func() {
		m.mu.Lock()
		defer m.mu.Unlock()
		m.total--
		if m.perIP[host]--; m.perIP[host] <= 0 {
			delete(m.perIP, host)
		}
	}, true
}

func (m *muxListener) loop() {
	delay := time.Duration(0)
	for {
		c, err := m.inner.Accept()
		if errors.Is(err, net.ErrClosed) {
			m.err = err
			close(m.done)
			return
		}
		if err != nil {
			// A passing problem (for example, the network adapter restarting): keep serving.
			delay = min(max(2*delay, 20*time.Millisecond), time.Second)
			time.Sleep(delay)
			continue
		}
		delay = 0
		release, ok := m.admit(c)
		if !ok {
			c.Close() // full: refuse rather than queue
			continue
		}
		go func(c net.Conn) {
			pc := &peekConn{Conn: c, r: bufio.NewReader(c), release: release}
			c.SetReadDeadline(time.Now().Add(10 * time.Second))
			b, err := pc.r.Peek(1)
			c.SetReadDeadline(time.Time{})
			if err != nil {
				pc.Close()
				return
			}
			var out net.Conn = pc
			if b[0] == 0x16 { // TLS handshake record
				out = tls.Server(pc, m.cfg)
			}
			select {
			case m.ch <- out:
			case <-m.done:
				pc.Close()
			}
		}(c)
	}
}

func (m *muxListener) Accept() (net.Conn, error) {
	select {
	case c := <-m.ch:
		return c, nil
	case <-m.done:
		return nil, m.err
	}
}

func (m *muxListener) Close() error   { return m.inner.Close() }
func (m *muxListener) Addr() net.Addr { return m.inner.Addr() }
