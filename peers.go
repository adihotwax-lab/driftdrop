package main

import (
	"bufio"
	"cmp"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"math/big"
	"net"
	"net/http"
	"net/url"
	"path"
	"regexp"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
)

// Installs of Driftdrop find each other on the local network and talk directly.
// Each has a lasting key. Connections use TLS with both keys, and a device's ID
// is the fingerprint of its key, so a name or an address proves nothing.

const (
	peerTimeout  = 5 * time.Second
	peerRest     = 8 * time.Second // between checks while nobody is looking
	peerActive   = 2 * time.Second
	peerOnline   = 20 * time.Second
	announceEach = 5 * time.Second
	maxPeers     = 64
	maxPeerJSON  = 16 << 20

	forHeader     = "Driftdrop-For"      // the browser device a request is for
	forNameHeader = "Driftdrop-For-Name" // its name
	nameHeader    = "Driftdrop-Name"     // the name of the install that asks
	portHeader    = "Driftdrop-Port"     // where to reach that install
)

var (
	discoveryPort = 47600

	// socketControl lets a platform prepare the sockets used on the local
	// network. Android needs it to keep them off mobile data.
	socketControl func(network, address string, c syscall.RawConn) error

	hexID = regexp.MustCompile(`^[0-9a-f]{32}$`)
)

type peer struct {
	id     string
	name   string
	addr   string
	failed bool // the last try at addr got no answer
	met    bool // answered at least once, with the key that belongs to id
	seen   time.Time
	tried  time.Time
	client *http.Client

	views map[string]*peerView // what it offers, by who is asking from here
}

type peerView struct {
	devices []deviceView
	asked   time.Time
	busy    bool
}

type peers struct {
	s    *server
	id   string
	cert tls.Certificate

	mu     sync.Mutex
	all    map[string]*peer
	active time.Time // when someone here last looked at the list of devices
	udp    *net.UDPConn
	stop   context.CancelFunc
}

func keyID(cert *x509.Certificate) string {
	h := sha256.Sum256(cert.RawSubjectPublicKeyInfo)
	return hex.EncodeToString(h[:16])
}

func newPeers(s *server) (*peers, error) {
	d := s.devices
	if len(d.Key) != ed25519.SeedSize {
		d.Key = make([]byte, ed25519.SeedSize)
		rand.Read(d.Key)
	}
	key := ed25519.NewKeyFromSeed(d.Key)
	// The certificate only carries the key. Nobody checks its name or dates.
	tmpl := &x509.Certificate{
		SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "driftdrop"},
		NotBefore: time.Unix(0, 0), NotAfter: time.Date(2100, 1, 1, 0, 0, 0, 0, time.UTC),
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, key.Public(), key)
	if err != nil {
		return nil, err
	}
	leaf, err := x509.ParseCertificate(der)
	if err != nil {
		return nil, err
	}
	return &peers{
		s: s, id: keyID(leaf), all: map[string]*peer{}, stop: func() {},
		cert: tls.Certificate{Certificate: [][]byte{der}, PrivateKey: key, Leaf: leaf},
	}, nil
}

func (p *peers) serverTLS() *tls.Config {
	return &tls.Config{
		MinVersion: tls.VersionTLS13, Certificates: []tls.Certificate{p.cert},
		// Any key may connect. What it may see depends on the owner's answer.
		ClientAuth: tls.RequireAnyClientCert,
	}
}

// client connects only to the holder of id's key. With no id it accepts any
// key and reports it through learned.
func (p *peers) client(id string, learned *string) *http.Client {
	dialer := &net.Dialer{Timeout: peerTimeout, Control: socketControl}
	return &http.Client{
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		Transport: &http.Transport{
			DialContext: dialer.DialContext,
			TLSClientConfig: &tls.Config{
				MinVersion: tls.VersionTLS13, Certificates: []tls.Certificate{p.cert},
				InsecureSkipVerify: true, // replaced by the check of the key below
				VerifyConnection: func(cs tls.ConnectionState) error {
					got := keyID(cs.PeerCertificates[0])
					if learned != nil {
						*learned = got
					}
					if id != "" && got != id {
						return errors.New("a different device answered")
					}
					return nil
				},
			},
			TLSHandshakeTimeout:   peerTimeout,
			ResponseHeaderTimeout: pieceTimeout + 10*time.Second,
			IdleConnTimeout:       30 * time.Second,
			MaxIdleConnsPerHost:   wideLanes,
		},
	}
}

func (p *peers) request(ctx context.Context, c *http.Client, addr, method, target, from string) (*http.Request, error) {
	req, err := http.NewRequestWithContext(ctx, method, "https://"+addr+target, nil)
	if err != nil {
		return nil, err
	}
	p.s.devices.mu.Lock()
	req.Header.Set(nameHeader, url.QueryEscape(p.s.devices.Devices[computerID].Name))
	if from != computerID {
		req.Header.Set(forHeader, from)
		if dev := p.s.devices.Devices[from]; dev != nil {
			req.Header.Set(forNameHeader, url.QueryEscape(dev.Name))
		}
	}
	p.s.devices.mu.Unlock()
	req.Header.Set(portHeader, strconv.Itoa(p.s.cfg.Port))
	return req, nil
}

type peerShare struct {
	Name    string       `json:"name"`
	Devices []deviceView `json:"devices"`
}

func (p *peers) getShare(ctx context.Context, c *http.Client, addr, from string) (peerShare, error) {
	var out peerShare
	ctx, cancel := context.WithTimeout(ctx, peerTimeout)
	defer cancel()
	req, err := p.request(ctx, c, addr, "GET", "/api/share", from)
	if err != nil {
		return out, err
	}
	res, err := c.Do(req)
	if err != nil {
		return out, err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return out, errors.New(res.Status)
	}
	return out, json.NewDecoder(io.LimitReader(res.Body, 1<<20)).Decode(&out)
}

// meet records where an install may be. It is listed once it has proved its key.
func (p *peers) meet(id, addr string) {
	if id == p.id || !hexID.MatchString(id) {
		return
	}
	p.mu.Lock()
	n := p.all[id]
	if n == nil {
		if len(p.all) >= maxPeers {
			for k, o := range p.all {
				if !o.met && time.Since(o.tried) > peerRest {
					delete(p.all, k)
				}
			}
			if len(p.all) >= maxPeers {
				p.mu.Unlock()
				return
			}
		}
		n = &peer{id: id, addr: addr, client: p.client(id, nil), views: map[string]*peerView{}}
		p.all[id] = n
	} else if n.addr != addr && (n.failed || !n.met) {
		// It may have moved. An address that works stays, because the new one can
		// be of use only to the other side, for example behind a router.
		n.addr, n.failed, n.tried = addr, false, time.Time{}
	}
	due := !n.met && time.Since(n.tried) > peerActive
	p.mu.Unlock()
	if due {
		p.refresh(n, computerID)
	}
}

// refresh asks a peer what it offers to one of the devices here.
func (p *peers) refresh(n *peer, from string) {
	p.mu.Lock()
	v := n.views[from]
	if v == nil {
		v = &peerView{}
		n.views[from] = v
	}
	if v.busy {
		p.mu.Unlock()
		return
	}
	v.busy, v.asked, n.tried = true, time.Now(), time.Now()
	addr := n.addr
	p.mu.Unlock()
	go func() {
		got, err := p.getShare(context.Background(), n.client, addr, from)
		p.mu.Lock()
		defer p.mu.Unlock()
		v.busy = false
		if n.addr == addr {
			n.failed = err != nil
		}
		if err != nil {
			return
		}
		if len(got.Devices) > maxDevices {
			got.Devices = got.Devices[:maxDevices]
		}
		n.met, n.seen, n.name = true, time.Now(), cmp.Or(cleanDeviceName(got.Name), "Device")
		v.devices = got.Devices
	}()
}

// add connects to an address the owner typed or scanned.
func (p *peers) add(ctx context.Context, address string) error {
	address = strings.TrimSpace(address)
	if u, err := url.Parse(address); err == nil && u.Host != "" {
		address = u.Host
	}
	if _, _, err := net.SplitHostPort(address); err != nil {
		address = net.JoinHostPort(address, strconv.Itoa(defaultPort))
	}
	var id string
	c := p.client("", &id)
	defer c.CloseIdleConnections()
	if _, err := p.getShare(ctx, c, address, computerID); err != nil {
		return errors.New("no Driftdrop app answered at that address")
	}
	if id == p.id {
		return errors.New("that is this device")
	}
	p.mu.Lock()
	if n := p.all[id]; n != nil {
		n.addr, n.failed = address, false
	}
	p.mu.Unlock()
	p.meet(id, address)
	d := p.s.devices
	d.mu.Lock()
	defer d.mu.Unlock()
	if !slices.Contains(d.Addresses, address) {
		d.Addresses = append(d.Addresses, address)
		if len(d.Addresses) > 20 {
			d.Addresses = d.Addresses[1:]
		}
	}
	return d.save()
}

// find splits a device's ID into the install that has it and the ID it has
// there. A browser signed in to another install is "install.browser".
func (p *peers) find(owner string) (*peer, string) {
	id, inner, through := strings.Cut(owner, ".")
	if !through {
		inner = computerID
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	n := p.all[id]
	if n == nil || !n.met {
		return nil, ""
	}
	return n, inner
}

// view adds what other installs offer to the devices signed in here.
func (p *peers) view(me string, others []deviceView) []deviceView {
	index := map[string]int{}
	for i, o := range others {
		index[o.ID] = i
	}
	put := func(v deviceView) {
		if i, ok := index[v.ID]; ok {
			v.Theirs = others[i].Theirs
			others[i] = v
		} else {
			index[v.ID] = len(others)
			others = append(others, v)
		}
	}
	var stale []*peer
	p.mu.Lock()
	p.active = time.Now()
	for _, n := range p.all {
		if !n.met || time.Since(n.seen) > peerOnline {
			continue
		}
		v := n.views[me]
		if v == nil || time.Since(v.asked) > peerActive {
			stale = append(stale, n)
		}
		out := deviceView{ID: n.id, Name: n.name, Online: true, Sharing: true, App: true}
		if me == computerID {
			out.Code = matchCode(p.id, n.id)
		}
		if v != nil {
			for _, d := range v.devices {
				if d.ID == computerID {
					out.Access = d.Access
				} else if hexID.MatchString(d.ID) && d.Sharing && n.id+"."+me != d.ID {
					put(deviceView{
						ID: n.id + "." + d.ID, Name: cmp.Or(cleanDeviceName(d.Name), "Device"), Via: n.name,
						Online: d.Online, Sharing: true, Access: d.Access,
					})
				}
			}
		}
		put(out)
	}
	p.mu.Unlock()
	for _, n := range stale {
		p.refresh(n, me)
	}
	return others
}

// matchCode is the same on both devices, so that people can check that the
// device asking is the one in front of them.
func matchCode(a, b string) string {
	h := sha256.Sum256([]byte(min(a, b) + max(a, b)))
	return fmt.Sprintf("%06d", (uint32(h[0])<<16|uint32(h[1])<<8|uint32(h[2]))%1000000)
}

func (p *peers) call(r *http.Request, n *peer, method, target string) (*http.Response, error) {
	h := http.Header{}
	for _, k := range []string{"Range", "If-Range"} {
		if v := r.Header.Get(k); v != "" {
			h.Set(k, v)
		}
	}
	return p.callWith(r.Context(), viewerOf(r).id, n, method, target, h)
}

func (p *peers) callWith(ctx context.Context, from string, n *peer, method, target string, h http.Header) (*http.Response, error) {
	p.mu.Lock()
	addr := n.addr
	p.mu.Unlock()
	req, err := p.request(ctx, n.client, addr, method, target, from)
	if err != nil {
		return nil, err
	}
	maps.Copy(req.Header, h)
	return n.client.Do(req)
}

func (p *peers) ask(r *http.Request, n *peer, inner string) error {
	res, err := p.call(r, n, "POST", "/api/access/"+url.PathEscape(inner))
	if err != nil {
		return errors.New("that device did not answer")
	}
	res.Body.Close()
	if res.StatusCode != http.StatusNoContent {
		return errors.New("that device is not taking requests right now")
	}
	p.refresh(n, viewerOf(r).id)
	return nil
}

// relay passes a request for files on to the install that has them. Nothing in
// the reply decides how a browser treats it, because the other side could be
// anyone: types come from the file name, and lists are read and written anew.
func (p *peers) relay(w http.ResponseWriter, r *http.Request, n *peer, inner, what string) {
	at := r.URL.Query().Get("path")
	q := url.Values{"path": {at}, "device": {inner}}
	if r.URL.Query().Get("view") == "1" {
		q.Set("view", "1")
	}
	target := "/api/" + what + "?" + q.Encode()
	res, err := p.call(r, n, "GET", target)
	if err != nil {
		fail(w, http.StatusServiceUnavailable, "That device is not connected right now.")
		return
	}
	defer res.Body.Close()
	if res.StatusCode >= 400 && res.StatusCode != http.StatusRequestedRangeNotSatisfiable {
		var e struct {
			Error string `json:"error"`
		}
		json.NewDecoder(io.LimitReader(res.Body, 4<<10)).Decode(&e)
		fail(w, res.StatusCode, cmp.Or(e.Error, "That device could not send this."))
		return
	}
	switch what {
	case "files":
		var list struct {
			Files []entry `json:"files"`
		}
		if json.NewDecoder(io.LimitReader(res.Body, maxPeerJSON)).Decode(&list) != nil {
			fail(w, http.StatusBadGateway, "That device sent something unreadable.")
			return
		}
		files := []entry{}
		for _, f := range list.Files {
			if f.Name == "" || strings.Contains(f.Name, "/") || hidden(f.Name) {
				continue
			}
			files = append(files, entry{Name: f.Name, Dir: f.Dir, Size: f.Size, Modified: f.Modified, View: viewKind(f.Name), Thumb: f.Thumb && !f.Dir})
		}
		reply(w, http.StatusOK, map[string]any{"files": files, "canAdd": false})
	case "thumb":
		b, err := io.ReadAll(io.LimitReader(res.Body, maxThumbBytes))
		if err != nil {
			fail(w, http.StatusBadGateway, "there is no preview for that file")
			return
		}
		sendThumb(w, b)
	default:
		if what == "zip" {
			zipHeaders(w, at)
		} else {
			fileHeaders(w, r, path.Base(at))
		}
		for _, h := range []string{"Content-Length", "Content-Range", "Accept-Ranges", "Last-Modified"} {
			if v := res.Header.Get(h); v != "" {
				w.Header().Set(h, v)
			}
		}
		status := http.StatusOK
		if res.StatusCode == http.StatusPartialContent || res.StatusCode == http.StatusRequestedRangeNotSatisfiable {
			status = res.StatusCode
		}
		w.WriteHeader(status)
		if what == "file" && r.URL.Query().Get("view") != "1" {
			err = copyWide(r.Context(), w, res, func(ctx context.Context, byteRange string) (*http.Response, error) {
				return p.callWith(ctx, viewerOf(r).id, n, "GET", target, http.Header{"Range": {byteRange}})
			})
		} else {
			_, err = io.Copy(w, res.Body)
		}
		if err != nil {
			panic(http.ErrAbortHandler) // so that a cut-off file is not kept as whole
		}
	}
}

// identify registers the install behind a TLS connection, and the browser it
// may be asking for, as devices here.
func (p *peers) identify(r *http.Request) string {
	id := keyID(r.TLS.PeerCertificates[0])
	name, _ := url.QueryUnescape(r.Header.Get(nameHeader))
	if port, err := strconv.ParseUint(r.Header.Get(portHeader), 10, 16); err == nil && port > 0 {
		if host, _, err := net.SplitHostPort(r.RemoteAddr); err == nil {
			p.meet(id, net.JoinHostPort(host, strconv.Itoa(int(port))))
		}
	}
	name = cmp.Or(cleanDeviceName(name), "Device")
	d := p.s.devices
	if !d.identifyPeer(id, name, "") {
		return ""
	}
	guest := r.Header.Get(forHeader)
	if guest == "" {
		return id
	}
	if !hexID.MatchString(guest) {
		return ""
	}
	guestName, _ := url.QueryUnescape(r.Header.Get(forNameHeader))
	id += "." + guest
	if !d.identifyPeer(id, guestName, name) {
		return ""
	}
	return id
}

// Finding each other

type announcement struct {
	App   string `json:"app"`
	ID    string `json:"id"`
	Port  int    `json:"port"`
	Reply bool   `json:"reply,omitempty"`
}

func (p *peers) start() {
	ctx, cancel := context.WithCancel(context.Background())
	p.stop = cancel
	lc := net.ListenConfig{Control: socketControl}
	if c, err := lc.ListenPacket(ctx, "udp4", fmt.Sprintf(":%d", discoveryPort)); err == nil {
		p.udp = c.(*net.UDPConn)
		go p.listen()
	}
	go func() {
		<-ctx.Done()
		if p.udp != nil {
			p.udp.Close()
		}
	}()
	go func() {
		var announced, retried time.Time
		for ctx.Err() == nil {
			if time.Since(announced) > announceEach {
				announced = time.Now()
				p.announce(ctx)
			}
			if time.Since(retried) > 3*peerRest {
				retried = time.Now()
				p.retrySaved(ctx)
			}
			p.checkAll()
			select {
			case <-time.After(peerActive):
			case <-ctx.Done():
			}
		}
	}()
}

func (p *peers) checkAll() {
	p.mu.Lock()
	rest := peerRest
	if time.Since(p.active) < peerRest {
		rest = peerActive
	}
	var due []*peer
	for id, n := range p.all {
		if time.Since(n.seen) > 10*time.Minute && !n.seen.IsZero() {
			delete(p.all, id)
			n.client.CloseIdleConnections()
		} else if time.Since(n.tried) > rest-100*time.Millisecond {
			due = append(due, n)
		}
	}
	p.mu.Unlock()
	for _, n := range due {
		p.refresh(n, computerID)
	}
}

func (p *peers) retrySaved(ctx context.Context) {
	d := p.s.devices
	d.mu.Lock()
	saved := slices.Clone(d.Addresses)
	d.mu.Unlock()
	for _, addr := range saved {
		p.mu.Lock()
		known := false
		for _, n := range p.all {
			known = known || n.addr == addr && time.Since(n.seen) < peerOnline
		}
		p.mu.Unlock()
		if known {
			continue
		}
		go func() {
			var id string
			c := p.client("", &id)
			defer c.CloseIdleConnections()
			if _, err := p.getShare(ctx, c, addr, computerID); err == nil {
				p.meet(id, addr)
			}
		}()
	}
}

// canBroadcast is false on iOS, where Apple has to approve each app that does.
var canBroadcast = runtime.GOOS != "ios"

// announceTo lists where to announce this device. Without broadcasts, that is
// each address near our own. It covers a usual home network or hotspot; on a
// larger one, the other device's broadcast can't help either, so the owner may
// have to type an address.
func announceTo(own string, broadcast net.IP) []net.IP {
	if canBroadcast {
		return []net.IP{broadcast}
	}
	ip := net.ParseIP(own).To4()
	if ip == nil {
		return nil
	}
	var out []net.IP
	for last := 1; last < 255; last++ {
		if byte(last) != ip[3] {
			out = append(out, net.IPv4(ip[0], ip[1], ip[2], byte(last)))
		}
	}
	return out
}

func (p *peers) announce(ctx context.Context) {
	lc := net.ListenConfig{Control: socketControl}
	b, _ := json.Marshal(announcement{App: "driftdrop", ID: p.id, Port: p.s.cfg.Port})
	for _, a := range p.s.addresses() {
		ip := net.ParseIP(a.Broadcast)
		if ip == nil {
			continue
		}
		// Sending from the address itself makes the broadcast leave through the
		// right adapter, even when the default route is mobile data or a VPN.
		if c, err := lc.ListenPacket(ctx, "udp4", net.JoinHostPort(a.IP, "0")); err == nil {
			for _, to := range announceTo(a.IP, ip) {
				c.WriteTo(b, &net.UDPAddr{IP: to, Port: discoveryPort})
			}
			c.Close()
		}
	}
}

func (p *peers) listen() {
	buf := make([]byte, 1024)
	for {
		n, from, err := p.udp.ReadFromUDP(buf)
		if errors.Is(err, net.ErrClosed) {
			return
		}
		if err != nil {
			time.Sleep(100 * time.Millisecond)
			continue
		}
		var a announcement
		if json.Unmarshal(buf[:n], &a) != nil || a.App != "driftdrop" || a.ID == p.id || a.Port <= 0 || a.Port > 65535 {
			continue
		}
		p.meet(a.ID, net.JoinHostPort(from.IP.String(), strconv.Itoa(a.Port)))
		if !a.Reply { // some networks carry broadcasts one way only
			b, _ := json.Marshal(announcement{App: "driftdrop", ID: p.id, Port: p.s.cfg.Port, Reply: true})
			p.udp.WriteToUDP(b, &net.UDPAddr{IP: from.IP, Port: discoveryPort})
		}
	}
}

// split serves browsers and other installs on one port, so that a firewall
// needs to allow only one. TLS always starts with the byte 0x16.
func split(ln net.Listener) (plain, secure net.Listener) {
	a, b := &sideListener{Listener: ln, conns: make(chan net.Conn)}, &sideListener{Listener: ln, conns: make(chan net.Conn)}
	done := make(chan struct{})
	a.done, b.done = done, done
	go func() {
		defer close(done)
		for {
			c, err := ln.Accept()
			if err != nil {
				if errors.Is(err, net.ErrClosed) {
					return
				}
				time.Sleep(50 * time.Millisecond)
				continue
			}
			go func() {
				c.SetReadDeadline(time.Now().Add(10 * time.Second))
				pc := &peekedConn{Conn: c, r: bufio.NewReaderSize(c, 4096)}
				first, err := pc.r.Peek(1)
				if err != nil {
					c.Close()
					return
				}
				c.SetReadDeadline(time.Time{})
				side := a
				if first[0] == 0x16 {
					side = b
				}
				select {
				case side.conns <- pc:
				case <-done:
					c.Close()
				}
			}()
		}
	}()
	return a, b
}

type peekedConn struct {
	net.Conn
	r *bufio.Reader
}

func (c *peekedConn) Read(b []byte) (int, error) { return c.r.Read(b) }

type sideListener struct {
	net.Listener
	conns chan net.Conn
	done  chan struct{}
}

func (l *sideListener) Accept() (net.Conn, error) {
	select {
	case c := <-l.conns:
		return c, nil
	case <-l.done:
		return nil, net.ErrClosed
	}
}
