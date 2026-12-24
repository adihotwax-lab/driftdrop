package main

import (
	"embed"
	"encoding/json"
	"fmt"
	"io/fs"
	"net/http"
	"os"
	"strings"
)

//go:embed web
var webFiles embed.FS

type config struct {
	Folder      string
	Password    string
	Name        string
	Port        int
	ReadOnly    bool
	AllowDelete bool
}

type server struct {
	cfg     config
	root    *os.Root
	auth    *auth
	uploads *uploads
	tunnel  *tunnel
}

func newServer(cfg config) (*server, error) {
	root, err := os.OpenRoot(cfg.Folder)
	if err != nil {
		return nil, fmt.Errorf("cannot share that folder: %w", err)
	}
	s := &server{cfg: cfg, root: root, auth: newAuth(cfg.Password), uploads: newUploads(root)}
	s.tunnel = newTunnel(s.handler(true))
	return s, nil
}

func (s *server) Close() {
	s.tunnel.stop()
	s.uploads.close()
	s.root.Close()
}

func (s *server) deviceURL(addr string) string { return fmt.Sprintf("http://%s:%d", addr, s.cfg.Port) }

func (s *server) hostURL() string { return s.deviceURL("localhost") + "/#h=" + s.auth.hostKey }

// handler serves the app. tunnel marks requests that came over the internet.
func (s *server) handler(tunnel bool) http.Handler {
	mux := http.NewServeMux()
	static, _ := fs.Sub(webFiles, "web")
	mux.Handle("GET /", http.FileServerFS(static))
	mux.HandleFunc("POST /api/login", func(w http.ResponseWriter, r *http.Request) { s.login(w, r, tunnel) })
	mux.HandleFunc("POST /api/logout", func(w http.ResponseWriter, r *http.Request) {
		s.auth.endSession(r)
		http.SetCookie(w, &http.Cookie{Name: sessionCookie, Path: "/", MaxAge: -1})
		w.WriteHeader(http.StatusNoContent)
	})

	member := func(pattern string, h http.HandlerFunc) {
		mux.HandleFunc(pattern, func(w http.ResponseWriter, r *http.Request) {
			if s.signedIn(w, r, tunnel) {
				h(w, r)
			}
		})
	}
	writer := func(pattern string, h http.HandlerFunc) {
		member(pattern, func(w http.ResponseWriter, r *http.Request) {
			if s.cfg.ReadOnly {
				fail(w, http.StatusForbidden, "this share is download only")
				return
			}
			h(w, r)
		})
	}
	member("GET /api/share", s.share)
	member("GET /api/files", s.listFiles)
	member("GET /api/file", s.getFile)
	member("GET /api/zip", s.getZip)
	writer("DELETE /api/file", s.deleteFile)
	writer("POST /api/uploads", s.createUpload)
	writer("GET /api/uploads/{id}", s.uploadStatus)
	writer("PUT /api/uploads/{id}", s.uploadChunk)
	writer("DELETE /api/uploads/{id}", s.cancelUpload)
	member("POST /api/internet", s.setInternet)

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

// signedIn accepts the app's session cookie, or HTTP Basic with any user name
// so that curl and other apps can fetch files too.
func (s *server) signedIn(w http.ResponseWriter, r *http.Request, tunnel bool) bool {
	if _, ok := s.auth.session(r); ok {
		return true
	}
	if _, pw, ok := r.BasicAuth(); ok {
		return s.checkSecret(w, r, tunnel, pw, s.cfg.Password)
	}
	fail(w, http.StatusUnauthorized, "sign in first")
	return false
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
	}
	if !readJSON(w, r, &req) {
		return
	}
	host := req.HostKey != ""
	got, want := req.Password, s.cfg.Password
	if host {
		got, want = req.HostKey, s.auth.hostKey
	}
	if !s.checkSecret(w, r, tunnel, got, want) {
		return
	}
	http.SetCookie(w, &http.Cookie{
		Name: sessionCookie, Value: s.auth.newSession(host), Path: "/", MaxAge: int(sessionLife.Seconds()),
		HttpOnly: true, SameSite: http.SameSiteStrictMode, Secure: tunnel,
	})
	w.WriteHeader(http.StatusNoContent)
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
	for _, a := range localAddresses() {
		add("nearby", s.deviceURL(a))
	}
	st := s.tunnel.status()
	if st.State == "on" {
		add("internet", st.URL)
	}
	sess, _ := s.auth.session(r)
	out := map[string]any{
		"name": s.cfg.Name, "host": sess.host, "links": links, "password": s.cfg.Password,
		"readOnly": s.cfg.ReadOnly, "allowDelete": s.cfg.AllowDelete, "internet": st,
	}
	if sess.host {
		out["folder"] = s.cfg.Folder
	}
	reply(w, http.StatusOK, out)
}

func (s *server) setInternet(w http.ResponseWriter, r *http.Request) {
	if sess, _ := s.auth.session(r); !sess.host {
		fail(w, http.StatusForbidden, "only the sharing computer can change this")
		return
	}
	var req struct {
		On bool `json:"on"`
	}
	if !readJSON(w, r, &req) {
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
