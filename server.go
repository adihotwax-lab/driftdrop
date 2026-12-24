package main

import (
	"cmp"
	"context"
	"crypto/rand"
	"embed"
	"encoding/json"
	"fmt"
	"io/fs"
	"net/http"
	"os"
	"runtime"
	"strings"
)

//go:embed web
var webFiles embed.FS

type config struct {
	Folder      string
	Password    string // empty uses the remembered one, or makes a new one
	Name        string
	Port        int
	ReadOnly    bool
	AllowDelete bool
	SharesFile  string // remembers items shared in place; empty for none
	DevicesFile string // remembers devices and permissions; empty for none
	HostKey     string // set by an app that wraps this program
	AddressFile string // this device's addresses, where the system hides them
	NoAsk       bool   // the password alone opens this computer's files
}

type server struct {
	cfg     config
	root    *os.Root
	auth    *auth
	uploads *uploads
	shares  *sharedItems
	devices *devices
	peers   *peers
	tunnel  *tunnel

	thumbing chan struct{} // limits previews being made at once
}

func newServer(cfg config) (*server, error) {
	root, err := os.OpenRoot(cfg.Folder)
	if err != nil {
		return nil, fmt.Errorf("cannot share that folder: %w", err)
	}
	s := &server{
		root: root, auth: &auth{failed: map[string]failures{}}, shares: loadShares(cfg.SharesFile),
		devices: loadDevices(cfg.DevicesFile), thumbing: make(chan struct{}, 2),
	}
	d := s.devices
	if s.peers, err = newPeers(s); err != nil {
		root.Close()
		return nil, err
	}
	d.NodeID, d.Port = s.peers.id, cfg.Port
	d.HostKey = cmp.Or(cfg.HostKey, d.HostKey)
	d.Password = cmp.Or(cfg.Password, d.Password, randomPassword())
	cfg.Password = d.Password
	d.Devices[computerID].Name = cmp.Or(cleanDeviceName(cfg.Name), "This computer")
	if cfg.NoAsk {
		d.Devices[computerID].Anyone = true
	}
	s.cfg = cfg
	if err := d.save(); err != nil {
		root.Close()
		return nil, fmt.Errorf("cannot save settings: %w", err)
	}
	s.uploads = newUploads(root, func(n string) bool { _, ok := s.shares.find(n); return ok })
	s.tunnel = newTunnel(s.handler(fromInternet))
	return s, nil
}

func (s *server) Close() {
	s.peers.stop()
	s.tunnel.stop()
	s.uploads.close()
	s.root.Close()
}

func (s *server) deviceURL(addr string) string { return fmt.Sprintf("http://%s:%d", addr, s.cfg.Port) }

func (s *server) hostURL() string { return s.deviceURL("localhost") + "/#h=" + s.devices.HostKey }

type origin int

const (
	fromNetwork  origin = iota // a browser nearby
	fromInternet               // a browser that uses the internet link
	fromPeer                   // another install, known by its key
)

// handler serves the app to one kind of caller.
func (s *server) handler(from origin) http.Handler {
	mux := http.NewServeMux()
	static, _ := fs.Sub(webFiles, "web")
	tunnel := from == fromInternet

	member := func(pattern string, h http.HandlerFunc) {
		mux.HandleFunc(pattern, func(w http.ResponseWriter, r *http.Request) {
			if v, ok := s.signedIn(w, r, from); ok {
				h(w, r.WithContext(context.WithValue(r.Context(), viewerKey{}, v)))
			}
		})
	}
	// Files need the permission of the device they are on.
	reader := func(pattern string, own http.HandlerFunc, peer func(http.ResponseWriter, *http.Request, string)) {
		member(pattern, func(w http.ResponseWriter, r *http.Request) {
			owner := cmp.Or(r.URL.Query().Get("device"), computerID)
			if n, inner := s.peers.find(owner); n != nil && !viewerOf(r).peer {
				s.peers.relay(w, r, n, inner, strings.TrimPrefix(r.URL.Path, "/api/")) // it checks permission itself
				return
			}
			if !s.devices.allowed(owner, viewerOf(r).id) {
				fail(w, http.StatusForbidden, "The owner of that device has not allowed you to see its files.")
				return
			}
			if owner == computerID {
				own(w, r)
			} else {
				peer(w, r, owner)
			}
		})
	}
	reader("GET /api/files", s.listFiles, s.listPeerFiles)
	reader("GET /api/file", s.getFile, s.getPeerFile)
	reader("GET /api/thumb", s.getThumb, s.getPeerThumb)
	reader("GET /api/zip", s.getZip, func(w http.ResponseWriter, r *http.Request, _ string) {
		fail(w, http.StatusNotImplemented, "Files on that device can only be downloaded one by one.")
	})
	if from == fromPeer {
		// Another install may look, ask and download. Nothing else.
		member("GET /api/share", s.shareWithPeer)
		member("POST /api/access/{id}", s.askAccess)
		return secured(mux)
	}

	mux.HandleFunc("GET /api/hello", func(w http.ResponseWriter, r *http.Request) {
		s.devices.mu.Lock()
		name := s.devices.Devices[computerID].Name
		s.devices.mu.Unlock()
		reply(w, http.StatusOK, map[string]string{"app": "driftdrop", "version": version, "id": s.peers.id, "name": name})
	})
	mux.Handle("GET /", http.FileServerFS(static))
	mux.HandleFunc("POST /api/login", func(w http.ResponseWriter, r *http.Request) { s.login(w, r, tunnel) })

	computer := func(pattern string, h http.HandlerFunc) {
		member(pattern, func(w http.ResponseWriter, r *http.Request) {
			if !s.devices.allowed(computerID, viewerOf(r).id) {
				fail(w, http.StatusForbidden, "The owner of the sharing computer has not allowed you in.")
				return
			}
			h(w, r)
		})
	}
	writer := func(pattern string, h http.HandlerFunc) {
		computer(pattern, func(w http.ResponseWriter, r *http.Request) {
			if s.cfg.ReadOnly {
				fail(w, http.StatusForbidden, "this share is download only")
				return
			}
			h(w, r)
		})
	}
	writer("DELETE /api/file", s.deleteFile)
	writer("POST /api/uploads", s.createUpload)
	writer("GET /api/uploads/{id}", s.uploadStatus)
	writer("PUT /api/uploads/{id}", s.uploadChunk)
	writer("DELETE /api/uploads/{id}", s.cancelUpload)

	// Everything below acts for one device, so other apps can't use it.
	person := func(pattern string, h http.HandlerFunc) {
		member(pattern, func(w http.ResponseWriter, r *http.Request) {
			v := viewerOf(r)
			if v.id == appID || v.host && tunnel {
				fail(w, http.StatusForbidden, "sign in as a device first")
				return
			}
			h(w, r)
		})
	}
	person("GET /api/share", s.share)
	person("POST /api/logout", s.logout)
	person("PUT /api/device", s.updateDevice)
	person("POST /api/access/{id}", s.askAccess)
	person("PUT /api/access/{id}", s.answerAccess)
	guest := func(pattern string, h http.HandlerFunc) {
		person(pattern, func(w http.ResponseWriter, r *http.Request) {
			if viewerOf(r).host {
				fail(w, http.StatusForbidden, "the sharing computer shares its files directly")
				return
			}
			h(w, r)
		})
	}
	guest("PUT /api/device/files", s.setCatalogue)
	guest("GET /api/device/jobs", s.nextJobs)
	guest("POST /api/device/jobs/{id}", s.answerJob)
	guest("DELETE /api/device/jobs/{id}", s.answerJob)

	// The owner's controls work only on the owner's page, never over the internet.
	host := func(pattern string, h http.HandlerFunc) {
		member(pattern, func(w http.ResponseWriter, r *http.Request) {
			if !viewerOf(r).host || tunnel {
				fail(w, http.StatusForbidden, "only the sharing computer can do that")
				return
			}
			h(w, r)
		})
	}
	host("POST /api/internet", s.setInternet)
	host("GET /api/computer", s.computer)
	host("GET /api/events", s.events)
	host("POST /api/peers", s.addPeer)
	host("POST /api/shares", s.addShare)
	host("DELETE /api/shares", s.removeShare)

	return secured(mux)
}

func secured(mux http.Handler) http.Handler {
	safe := http.NewCrossOriginProtection().Handler(mux)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("Content-Security-Policy", "default-src 'self'; img-src 'self' data:; object-src 'none'; base-uri 'none'; form-action 'self'; frame-ancestors 'none'")
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("Referrer-Policy", "no-referrer")
		if strings.HasPrefix(r.URL.Path, "/api/") {
			h.Set("Cache-Control", "no-store")
		} else {
			h.Set("Cache-Control", "no-cache")
		}
		safe.ServeHTTP(w, r)
	})
}

// viewer is whoever makes a request.
type viewer struct {
	id   string
	host bool
	peer bool
}

type viewerKey struct{}

func viewerOf(r *http.Request) viewer {
	v, _ := r.Context().Value(viewerKey{}).(viewer)
	return v
}

// signedIn accepts the owner's page, a device that has signed in, or HTTP Basic
// with any user name so that curl and other apps can fetch files too.
func (s *server) signedIn(w http.ResponseWriter, r *http.Request, from origin) (viewer, bool) {
	if from == fromPeer {
		id := s.peers.identify(r)
		if id == "" {
			fail(w, http.StatusServiceUnavailable, "too many devices are connected")
		}
		return viewer{id: id, peer: true}, id != ""
	}
	tunnel := from == fromInternet
	if key, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer "); ok {
		return viewer{id: computerID, host: true}, s.checkSecret(w, r, tunnel, key, s.devices.HostKey)
	}
	if c, err := r.Cookie(hostCookie); err == nil && sameSecret(c.Value, s.devices.HostKey) {
		return viewer{id: computerID, host: true}, true
	}
	if c, err := r.Cookie(deviceCookie); err == nil {
		if id := s.devices.identify(c.Value, s.cfg.Password, tunnel); id != "" {
			return viewer{id: id}, true
		}
	}
	if _, pw, ok := r.BasicAuth(); ok {
		return viewer{id: appID}, s.checkSecret(w, r, tunnel, pw, s.cfg.Password)
	}
	fail(w, http.StatusUnauthorized, "sign in first")
	return viewer{}, false
}

func (s *server) checkSecret(w http.ResponseWriter, r *http.Request, tunnel bool, got, want string) bool {
	client := clientKey(r, tunnel)
	if s.auth.blocked(client) {
		w.Header().Set("Retry-After", "300")
		fail(w, http.StatusTooManyRequests, "Too many wrong passwords. Wait five minutes, then try again.")
		return false
	}
	if !sameSecret(got, want) {
		s.auth.recordFailure(client)
		fail(w, http.StatusUnauthorized, "That password is not right.")
		return false
	}
	return true
}

func (s *server) login(w http.ResponseWriter, r *http.Request, tunnel bool) {
	var req struct {
		Password string `json:"password"`
		HostKey  string `json:"hostKey"`
		Name     string `json:"name"`
	}
	if !readJSON(w, r, &req) {
		return
	}
	host := req.HostKey != ""
	got, want := req.Password, s.cfg.Password
	if host {
		got, want = req.HostKey, s.devices.HostKey
	}
	if !s.checkSecret(w, r, tunnel, got, want) {
		return
	}
	name, secret := hostCookie, s.devices.HostKey
	if !host {
		name, secret = deviceCookie, rand.Text()
		if c, err := r.Cookie(deviceCookie); err == nil && len(c.Value) >= 26 {
			secret = c.Value // the same device again, so its permissions still hold
		}
		if err := s.devices.signIn(secret, req.Name, s.cfg.Password); err != nil {
			fail(w, http.StatusServiceUnavailable, sentence(err))
			return
		}
	}
	http.SetCookie(w, &http.Cookie{
		Name: name, Value: secret, Path: "/", MaxAge: int(cookieLife.Seconds()),
		HttpOnly: true, SameSite: http.SameSiteStrictMode, Secure: tunnel,
	})
	w.WriteHeader(http.StatusNoContent)
}

// logout keeps the device's secret, so signing in again needs no new answer.
func (s *server) logout(w http.ResponseWriter, r *http.Request) {
	s.devices.signOut(viewerOf(r).id)
	w.WriteHeader(http.StatusNoContent)
}

func (s *server) addPeer(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Address string `json:"address"`
	}
	if !readJSON(w, r, &req) {
		return
	}
	if err := s.peers.add(r.Context(), req.Address); err != nil {
		fail(w, http.StatusBadGateway, sentence(err))
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// shareWithPeer tells another install only what this one is called and which
// devices here share files. The password and addresses stay out.
func (s *server) shareWithPeer(w http.ResponseWriter, r *http.Request) {
	_, others := s.devices.view(viewerOf(r).id)
	s.devices.mu.Lock()
	name := s.devices.Devices[computerID].Name
	s.devices.mu.Unlock()
	reply(w, http.StatusOK, peerShare{Name: name, Devices: others})
}

type link struct {
	Kind string `json:"kind"` // nearby or internet
	URL  string `json:"url"`
	QR   string `json:"qr"`
}

// share describes this share, with the links that bring in another device.
func (s *server) share(w http.ResponseWriter, r *http.Request) {
	links := []link{}
	add := func(kind, u string) {
		links = append(links, link{kind, u, qrSVG(u + "/#p=" + urlFragment(s.cfg.Password))})
	}
	for _, a := range s.addresses() {
		add("nearby", s.deviceURL(a.IP))
	}
	st := s.tunnel.status()
	if st.State == "on" {
		add("internet", st.URL)
	}
	v := viewerOf(r)
	me, others := s.devices.view(v.id)
	others = s.peers.view(v.id, others)
	out := map[string]any{
		"me": me, "devices": others, "host": v.host, "activity": s.devices.recent(v.id), "links": links, "password": s.cfg.Password,
		"platform": runtime.GOOS, "readOnly": s.cfg.ReadOnly, "allowDelete": s.cfg.AllowDelete, "internet": st,
	}
	if v.host {
		out["folder"] = s.cfg.Folder
	}
	reply(w, http.StatusOK, out)
}

func (s *server) setInternet(w http.ResponseWriter, r *http.Request) {
	var req struct {
		On bool `json:"on"`
	}
	if !readJSON(w, r, &req) {
		return
	}
	if req.On && runtime.GOOS == "ios" {
		fail(w, http.StatusNotImplemented, "An iPhone or iPad can't open an internet link.")
		return
	}
	if req.On {
		s.tunnel.start()
	} else {
		s.tunnel.stop()
	}
	reply(w, http.StatusOK, s.tunnel.status())
}

func readJSON(w http.ResponseWriter, r *http.Request, v any) bool {
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64<<10)).Decode(v); err != nil {
		fail(w, http.StatusBadRequest, "that request could not be read")
		return false
	}
	return true
}

func reply(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	json.NewEncoder(w).Encode(v)
}

func fail(w http.ResponseWriter, status int, msg string) {
	reply(w, status, map[string]string{"error": msg})
}
