package main

import (
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"net"
	"net/http"
	"net/netip"
	"sync"
	"time"
)

const (
	sessionCookie = "driftdrop_session"
	sessionLife   = 30 * 24 * time.Hour
	maxFailures   = 10
	failureWindow = 5 * time.Minute
)

// randomPassword returns about 50 random bits without look-alike characters.
func randomPassword() string {
	const alphabet = "abcdefghjkmnpqrstuvwxyz23456789"
	var out []byte
	buf := make([]byte, 1)
	for n := 0; n < 10; {
		rand.Read(buf)
		if int(buf[0]) >= 256/len(alphabet)*len(alphabet) {
			continue // keep every character equally likely
		}
		if n == 5 {
			out = append(out, '-')
		}
		out = append(out, alphabet[int(buf[0])%len(alphabet)])
		n++
	}
	return string(out)
}

func sameSecret(a, b string) bool {
	x, y := sha256.Sum256([]byte(a)), sha256.Sum256([]byte(b))
	return subtle.ConstantTimeCompare(x[:], y[:]) == 1
}

type session struct {
	host    bool
	expires time.Time
}

type failures struct {
	count int
	until time.Time
}

type auth struct {
	password string
	hostKey  string // opens the owner's page; never shown to other devices

	mu       sync.Mutex
	sessions map[string]session
	failed   map[string]failures
}

func newAuth(password string) *auth {
	return &auth{password: password, hostKey: rand.Text(), sessions: map[string]session{}, failed: map[string]failures{}}
}

func (a *auth) blocked(client string) bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	f := a.failed[client]
	return f.count >= maxFailures && time.Now().Before(f.until)
}

func (a *auth) recordFailure(client string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	now := time.Now()
	for k, f := range a.failed {
		if now.After(f.until) {
			delete(a.failed, k)
		}
	}
	f := a.failed[client]
	a.failed[client] = failures{f.count + 1, now.Add(failureWindow)}
}

func (a *auth) newSession(host bool) string {
	a.mu.Lock()
	defer a.mu.Unlock()
	now := time.Now()
	for k, s := range a.sessions {
		if now.After(s.expires) {
			delete(a.sessions, k)
		}
	}
	token := rand.Text()
	a.sessions[token] = session{host, now.Add(sessionLife)}
	return token
}

func (a *auth) endSession(r *http.Request) {
	if c, err := r.Cookie(sessionCookie); err == nil {
		a.mu.Lock()
		delete(a.sessions, c.Value)
		a.mu.Unlock()
	}
}

func (a *auth) session(r *http.Request) (session, bool) {
	c, err := r.Cookie(sessionCookie)
	if err != nil {
		return session{}, false
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	s, ok := a.sessions[c.Value]
	return s, ok && time.Now().Before(s.expires)
}

// clientKey identifies who is guessing passwords. Only our own tunnel listener
// may name the client in a header; anyone on the local network could forge it.
func clientKey(r *http.Request, tunnel bool) string {
	host, _, _ := net.SplitHostPort(r.RemoteAddr)
	if tunnel {
		if h := r.Header.Get("CF-Connecting-IP"); h != "" {
			host = h
		}
	}
	ip, err := netip.ParseAddr(host)
	if err != nil {
		return host
	}
	ip = ip.Unmap().WithZone("")
	if ip.Is6() { // one household usually holds a whole /64
		p, _ := ip.Prefix(64)
		return p.String()
	}
	return ip.String()
}
