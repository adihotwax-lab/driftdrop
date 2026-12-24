package main

import (
	"archive/zip"
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

const testPassword = "correct-horse"

var asks bool // tests about permission turn this on

type client struct {
	t    *testing.T
	base string
	http *http.Client
}

func start(t *testing.T, cfg config) (*server, *client) {
	t.Helper()
	if cfg.Folder == "" {
		cfg.Folder = t.TempDir()
	}
	cfg.Password = testPassword
	s, err := newServer(cfg)
	if err != nil {
		t.Fatal(err)
	}
	s.devices.Devices[computerID].Anyone = !asks
	ts := httptest.NewServer(s.handler(fromNetwork))
	t.Cleanup(func() { ts.Close(); s.Close() })
	return s, newClient(t, ts.URL)
}

func newClient(t *testing.T, base string) *client {
	jar, _ := cookiejar.New(nil)
	return &client{t, base, &http.Client{Jar: jar}}
}

func (c *client) do(method, path, body string, headers ...string) (int, string) {
	c.t.Helper()
	req, err := http.NewRequest(method, c.base+path, strings.NewReader(body))
	if err != nil {
		c.t.Fatal(err)
	}
	for i := 0; i < len(headers); i += 2 {
		req.Header.Set(headers[i], headers[i+1])
	}
	res, err := c.http.Do(req)
	if err != nil {
		c.t.Fatal(err)
	}
	defer res.Body.Close()
	b, err := io.ReadAll(res.Body)
	if err != nil {
		c.t.Fatal(err)
	}
	return res.StatusCode, string(b)
}

func (c *client) want(status int, method, path, body string, headers ...string) string {
	c.t.Helper()
	got, out := c.do(method, path, body, headers...)
	if got != status {
		c.t.Fatalf("%s %s: got %d %s, want %d", method, path, got, out, status)
	}
	return out
}

func (c *client) login() {
	c.t.Helper()
	c.want(204, "POST", "/api/login", `{"password":"`+testPassword+`"}`)
}

type uploadState struct {
	ID     string
	Name   string
	Offset int64
	Done   bool
}

func (c *client) upload(name, content string) uploadState {
	c.t.Helper()
	req, _ := json.Marshal(map[string]any{"name": name, "size": len(content)})
	st := parse[uploadState](c.t, c.want(201, "POST", "/api/uploads", string(req)))
	if len(content) > 0 {
		st = parse[uploadState](c.t, c.want(200, "PUT", "/api/uploads/"+st.ID+"?offset=0", content))
	}
	return st
}

func parse[T any](t *testing.T, s string) (v T) {
	t.Helper()
	if err := json.Unmarshal([]byte(s), &v); err != nil {
		t.Fatalf("%v in %s", err, s)
	}
	return v
}

func write(t *testing.T, content string, parts ...string) {
	t.Helper()
	p := filepath.Join(parts...)
	os.MkdirAll(filepath.Dir(p), 0o755)
	if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestNothingWithoutPassword(t *testing.T) {
	_, c := start(t, config{})
	c.want(200, "GET", "/", "")
	for _, r := range [][2]string{
		{"GET", "/api/share"}, {"GET", "/api/files"}, {"GET", "/api/file?path=a"}, {"GET", "/api/zip"},
		{"DELETE", "/api/file?path=a"}, {"POST", "/api/uploads"}, {"GET", "/api/uploads/x"},
		{"PUT", "/api/uploads/x"}, {"DELETE", "/api/uploads/x"}, {"POST", "/api/internet"},
		{"GET", "/api/thumb?path=a"}, {"PUT", "/api/device"}, {"PUT", "/api/device/files"}, {"GET", "/api/device/jobs"},
		{"POST", "/api/device/jobs/x"}, {"POST", "/api/access/computer"}, {"PUT", "/api/access/x"},
	} {
		c.want(401, r[0], r[1], "{}")
	}
	c.login()
	c.want(200, "GET", "/api/files", "")
	c.want(204, "POST", "/api/logout", "")
	c.want(401, "GET", "/api/files", "")
}

func TestBasicAuthForOtherApps(t *testing.T) {
	s, c := start(t, config{})
	write(t, "hello", s.cfg.Folder, "a.txt")
	c.base = strings.Replace(c.base, "http://", "http://any:"+testPassword+"@", 1)
	if got := c.want(200, "GET", "/api/file?path=a.txt", ""); got != "hello" {
		t.Fatal(got)
	}
}

func TestPasswordGuessingIsBlocked(t *testing.T) {
	_, c := start(t, config{})
	for range maxFailures {
		c.want(401, "POST", "/api/login", `{"password":"nope"}`)
	}
	c.want(429, "POST", "/api/login", `{"password":"`+testPassword+`"}`)
}

func TestClientKeyTrustsOnlyTheTunnelHeader(t *testing.T) {
	r := httptest.NewRequest("GET", "/", nil)
	r.RemoteAddr = "192.168.1.9:1234"
	r.Header.Set("CF-Connecting-IP", "2001:db8:1:2:3::4")
	if k := clientKey(r, false); k != "192.168.1.9" {
		t.Fatal(k)
	}
	if k := clientKey(r, true); k != "2001:db8:1:2::/64" {
		t.Fatal(k)
	}
}

func TestOtherSitesCannotAct(t *testing.T) {
	_, c := start(t, config{})
	c.login()
	c.want(403, "POST", "/api/uploads", `{"name":"a","size":0}`, "Origin", "https://evil.example")
	c.want(201, "POST", "/api/uploads", `{"name":"a","size":0}`, "Origin", c.base)
}

func TestUploadResumes(t *testing.T) {
	_, c := start(t, config{})
	c.login()
	st := parse[uploadState](t, c.want(201, "POST", "/api/uploads", `{"name":"big.bin","size":10}`))
	u := "/api/uploads/" + st.ID
	c.want(200, "PUT", u+"?offset=0", "01234")
	c.want(409, "PUT", u+"?offset=0", "01234") // the reply was lost and the device repeats itself
	if st := parse[uploadState](t, c.want(200, "GET", u, "")); st.Offset != 5 || st.Done {
		t.Fatalf("%+v", st)
	}
	if got := c.want(200, "GET", "/api/files", ""); strings.Contains(got, "big.bin") {
		t.Fatal("unfinished file is listed")
	}
	c.want(413, "PUT", u+"?offset=5", "567890")
	c.want(200, "PUT", u+"?offset=5", "56789")
	if st := parse[uploadState](t, c.want(200, "GET", u, "")); !st.Done {
		t.Fatalf("%+v", st)
	}
	if got := c.want(200, "GET", "/api/file?path=big.bin", ""); got != "0123456789" {
		t.Fatal(got)
	}
}

func TestCancelledUploadLeavesNothing(t *testing.T) {
	s, c := start(t, config{})
	c.login()
	st := parse[uploadState](t, c.want(201, "POST", "/api/uploads", `{"name":"a","size":10}`))
	c.want(200, "PUT", "/api/uploads/"+st.ID+"?offset=0", "01234")
	c.want(204, "DELETE", "/api/uploads/"+st.ID, "")
	c.want(404, "GET", "/api/uploads/"+st.ID, "")
	s.uploads.close()
	if left, _ := os.ReadDir(s.cfg.Folder); len(left) != 0 {
		t.Fatal(left)
	}
}

func TestUploadNeverOverwrites(t *testing.T) {
	_, c := start(t, config{})
	c.login()
	c.upload("photo.jpg", "one")
	if st := c.upload("photo.jpg", "two"); st.Name != "photo (1).jpg" {
		t.Fatal(st.Name)
	}
	c.upload("empty", "")
	if got := c.want(200, "GET", "/api/file?path=photo.jpg", ""); got != "one" {
		t.Fatal(got)
	}
}

func TestSafeName(t *testing.T) {
	for in, want := range map[string]string{
		"photo.jpg":              "photo.jpg",
		"../../etc/passwd":       "passwd",
		`C:\temp\a.txt`:          "a.txt",
		"a:b?.txt":               "a_b_.txt",
		".bashrc":                "_.bashrc",
		"..":                     "file",
		"con.txt":                "_con.txt",
		"trailing. ":             "trailing",
		"नमस्ते 📷.png":           "नमस्ते 📷.png",
		"evil\u202egpj.exe":      "evilgpj.exe",
		strings.Repeat("é", 200): strings.Repeat("é", 100),
	} {
		if got := safeName(in); got != want {
			t.Errorf("safeName(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestPathsStayInsideTheFolder(t *testing.T) {
	outside := t.TempDir()
	write(t, "secret", outside, "secret.txt")
	s, c := start(t, config{AllowDelete: true})
	write(t, "hidden", s.cfg.Folder, ".env")
	write(t, "hidden", s.cfg.Folder, ".git", "config")
	linked := os.Symlink(outside, filepath.Join(s.cfg.Folder, "link")) == nil
	c.login()
	for _, p := range []string{"../secret.txt", "/etc/passwd", ".env", ".git/config", "a/../../x", `..\x`, "%00"} {
		c.want(400, "GET", "/api/file?path="+p, "")
		c.want(400, "DELETE", "/api/file?path="+p, "")
	}
	if linked {
		if code, _ := c.do("GET", "/api/file?path=link/secret.txt", ""); code == 200 {
			t.Fatal("followed a link out of the folder")
		}
	}
	if got := c.want(200, "GET", "/api/files", ""); !strings.Contains(got, `"files":[]`) {
		t.Fatal(got)
	}
	c.want(400, "POST", "/api/uploads", `{"path":"../","name":"a","size":0}`)
}

func TestSharedPagesCannotRun(t *testing.T) {
	s, c := start(t, config{})
	write(t, "<script>", s.cfg.Folder, "a.html")
	c.login()
	res, err := c.http.Get(c.base + "/api/file?path=a.html&view=1")
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	if d := res.Header.Get("Content-Disposition"); !strings.HasPrefix(d, "attachment") {
		t.Fatal(d)
	}
	if k := res.Header.Get("Content-Type"); k != "application/octet-stream" {
		t.Fatal(k)
	}
}

func TestFoldersAndZip(t *testing.T) {
	s, c := start(t, config{})
	write(t, "one", s.cfg.Folder, "a.txt")
	write(t, "two", s.cfg.Folder, "trip", "day 1", "b.txt")
	write(t, "no", s.cfg.Folder, "trip", ".secret")
	c.login()
	if got := c.want(200, "GET", "/api/files?path=trip/day%201", ""); !strings.Contains(got, "b.txt") {
		t.Fatal(got)
	}
	body := c.want(200, "GET", "/api/zip?path=trip", "")
	z, err := zip.NewReader(bytes.NewReader([]byte(body)), int64(len(body)))
	if err != nil {
		t.Fatal(err)
	}
	if len(z.File) != 1 || z.File[0].Name != "day 1/b.txt" {
		t.Fatalf("%+v", z.File)
	}
}

func TestReadOnlyAndDelete(t *testing.T) {
	s, c := start(t, config{ReadOnly: true})
	write(t, "x", s.cfg.Folder, "a")
	c.login()
	c.want(403, "POST", "/api/uploads", `{"name":"b","size":0}`)
	c.want(403, "DELETE", "/api/file?path=a", "")

	s, c = start(t, config{})
	write(t, "x", s.cfg.Folder, "a")
	c.login()
	c.want(403, "DELETE", "/api/file?path=a", "")

	s, c = start(t, config{AllowDelete: true})
	write(t, "x", s.cfg.Folder, "a")
	c.login()
	c.want(204, "DELETE", "/api/file?path=a", "")
	c.want(404, "GET", "/api/file?path=a", "")
}

func TestInternetLink(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("uses a shell script in place of cloudflared")
	}
	s, guest := start(t, config{})
	fake := filepath.Join(t.TempDir(), "cloudflared")
	script := "#!/bin/sh\necho 'visit https://api.trycloudflare.com or https://calm-blue-sea.trycloudflare.com' >&2\necho 'INF Registered tunnel connection' >&2\nexec sleep 60\n"
	if err := os.WriteFile(fake, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	s.tunnel.command = fake

	guest.login()
	guest.want(403, "POST", "/api/internet", `{"on":true}`)
	host := newClient(t, guest.base)
	host.want(204, "POST", "/api/login", `{"hostKey":"`+s.devices.HostKey+`"}`)
	host.want(200, "POST", "/api/internet", `{"on":true}`)
	for range 100 {
		if s.tunnel.status().State != "starting" {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if st := s.tunnel.status(); st.State != "on" || st.URL != "https://calm-blue-sea.trycloudflare.com" {
		t.Fatalf("%+v", st)
	}
	if got := guest.want(200, "GET", "/api/share", ""); !strings.Contains(got, "calm-blue-sea") || strings.Contains(got, s.devices.HostKey) {
		t.Fatal(got)
	}
	host.want(200, "POST", "/api/internet", `{"on":false}`)
	time.Sleep(50 * time.Millisecond)
	if st := s.tunnel.status(); st.State != "off" {
		t.Fatalf("%+v", st)
	}

	s.tunnel.command = "no-such-program"
	s.tunnel.start()
	if st := s.tunnel.status(); st.State != "error" {
		t.Fatalf("%+v", st)
	}
}
