package host

import (
	"crypto/rand"
	"crypto/subtle"
	"encoding/json"
	"math/big"
	"net"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/mday440/averion-p2pool/internal/web"
)

// Pairing lets a worker join with a short code instead of the long fleet
// token. A code works for PairTTL and is thrown away after too many wrong
// guesses.
const (
	PairTTL        = 10 * time.Minute
	maxBadAttempts = 10
	codeAlphabet   = "ABCDEFGHJKMNPQRSTUVWXYZ23456789" // no 0/O, 1/I/L
)

type pairing struct {
	mu      sync.Mutex
	code    string
	expires time.Time
	bad     int
}

// New makes a fresh code like "AV-7K3Q-M9TX".
func (p *pairing) New() (string, time.Time) {
	b := make([]byte, 8)
	for i := range b {
		n, err := rand.Int(rand.Reader, big.NewInt(int64(len(codeAlphabet))))
		if err != nil {
			panic(err)
		}
		b[i] = codeAlphabet[n.Int64()]
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	p.code, p.expires, p.bad = string(b), time.Now().Add(PairTTL), 0
	return Format(p.code), p.expires
}

// Current returns the active code, if any.
func (p *pairing) Current() (string, time.Time) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.code == "" || time.Now().After(p.expires) {
		return "", time.Time{}
	}
	return Format(p.code), p.expires
}

// Check reports whether code matches the active code.
func (p *pairing) Check(code string) bool {
	c := Normalize(code)
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.code == "" || time.Now().After(p.expires) {
		return false
	}
	if subtle.ConstantTimeCompare([]byte(c), []byte(p.code)) == 1 {
		return true
	}
	p.bad++
	if p.bad >= maxBadAttempts {
		p.code = "" // too many guesses: the user makes a new code
	}
	return false
}

func (p *pairing) Cancel() {
	p.mu.Lock()
	p.code = ""
	p.mu.Unlock()
}

// Format shows a code as AV-XXXX-XXXX.
func Format(c string) string { return "AV-" + c[:4] + "-" + c[4:] }

// Normalize accepts "av-7k3q-m9tx", "7K3Q M9TX" and so on.
func Normalize(s string) string {
	s = strings.ToUpper(s)
	var b strings.Builder
	for _, r := range s {
		if (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') {
			b.WriteRune(r)
		}
	}
	out := b.String()
	if len(out) == 10 && strings.HasPrefix(out, "AV") {
		out = out[2:]
	}
	return out
}

// Discovery: workers broadcast this on UDP DiscoveryPort; hosts reply.
const (
	DiscoveryPort  = 18994
	DiscoveryHello = "AVERION-P2POOL-DISCOVER/1"
)

// DiscoveryReply is the host's answer.
type DiscoveryReply struct {
	App       string `json:"app"`
	Name      string `json:"name"`
	FleetPort int    `json:"fleet_port"`
	Version   string `json:"version"`
}

// ServeDiscovery answers worker broadcasts on the local network until the
// listener fails. It only says that a host exists and its fleet port.
func (h *Host) ServeDiscovery() error {
	conn, err := net.ListenUDP("udp4", &net.UDPAddr{Port: DiscoveryPort})
	if err != nil {
		return err
	}
	defer conn.Close()
	buf := make([]byte, 256)
	var window time.Time
	replies := 0
	for {
		n, from, err := conn.ReadFromUDP(buf)
		if err != nil {
			return err
		}
		// Answer only computers on a local network or VPN, and at most 20
		// times a second, so this can't be used to bounce traffic at others.
		if string(buf[:n]) != DiscoveryHello || !web.PrivateSource(from.IP) {
			continue
		}
		if now := time.Now(); now.Sub(window) > time.Second {
			window, replies = now, 0
		}
		if replies++; replies > 20 {
			continue
		}
		name, _ := os.Hostname()
		b, _ := json.Marshal(DiscoveryReply{App: "averion-p2pool", Name: name, FleetPort: h.store.Get().Host.FleetPort, Version: Version})
		conn.WriteToUDP(b, from)
	}
}
