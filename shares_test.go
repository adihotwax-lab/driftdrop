package main

import (
	"archive/zip"
	"bytes"
	"encoding/json"
	"image"
	"image/color"
	"image/jpeg"
	"image/png"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func (c *client) loginHost(s *server) {
	c.t.Helper()
	c.want(204, "POST", "/api/login", `{"hostKey":"`+s.devices.HostKey+`"}`)
}

func pathJSON(p string) string {
	b, _ := json.Marshal(map[string]string{"path": p})
	return string(b)
}

func TestShareInPlace(t *testing.T) {
	album := filepath.Join(t.TempDir(), "Album")
	write(t, "sea", album, "2026", "sea.txt")
	write(t, "private", album, ".hidden")
	write(t, "beside", album, "..", "beside.txt")
	remembered := filepath.Join(t.TempDir(), "driftdrop", "shares.json")
	s, guest := start(t, config{SharesFile: remembered, AllowDelete: true})
	write(t, "x", s.cfg.Folder, "album") // same name as the album, apart from case
	host := newClient(t, guest.base)
	guest.login()
	host.loginHost(s)

	for _, r := range [][2]string{{"GET", "/api/computer"}, {"POST", "/api/shares"}, {"DELETE", "/api/shares?name=Album"}} {
		guest.want(403, r[0], r[1], pathJSON(album))
	}
	host.want(204, "POST", "/api/shares", pathJSON(album))
	host.want(400, "POST", "/api/shares", pathJSON(album))
	host.want(204, "POST", "/api/shares", pathJSON(filepath.Join(album, "..", "beside.txt")))

	name := s.shares.list()[0].Name
	at := url.QueryEscape(name)
	if got := guest.want(200, "GET", "/api/files", ""); !strings.Contains(got, `"`+name+`"`) || strings.Contains(got, album) {
		t.Fatal(got)
	}
	if got := guest.want(200, "GET", "/api/file?path="+at+"/2026/sea.txt", ""); got != "sea" {
		t.Fatal(got)
	}
	if got := guest.want(200, "GET", "/api/file?path=beside.txt", ""); got != "beside" {
		t.Fatal(got)
	}
	guest.want(400, "GET", "/api/file?path="+at+"/.hidden", "")
	guest.want(400, "GET", "/api/file?path="+at+"/../beside.txt", "")
	guest.want(404, "GET", "/api/file?path=beside.txt/x", "")
	guest.want(403, "DELETE", "/api/file?path="+at+"/2026/sea.txt", "")
	guest.want(403, "DELETE", "/api/file?path=beside.txt", "")
	guest.want(403, "POST", "/api/uploads", `{"path":"`+name+`","name":"a","size":0}`)
	if st := guest.upload("beside.txt", "new"); st.Name != "beside (1).txt" {
		t.Fatal(st.Name)
	}

	body := guest.want(200, "GET", "/api/zip", "")
	z, err := zip.NewReader(bytes.NewReader([]byte(body)), int64(len(body)))
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, f := range z.File {
		names = append(names, f.Name)
	}
	if name != "Album (1)" {
		t.Fatal(name)
	}
	if got := strings.Join(names, "|"); got != "album|beside (1).txt|"+name+"/2026/sea.txt|beside.txt" {
		t.Fatal(got)
	}

	if again := loadShares(remembered).list(); len(again) != 2 || again[0].Path != album {
		t.Fatalf("%+v", again)
	}
	host.want(204, "DELETE", "/api/shares?name="+at, "")
	guest.want(404, "GET", "/api/file?path="+at+"/2026/sea.txt", "")
	if b, err := os.ReadFile(filepath.Join(album, "2026", "sea.txt")); err != nil || string(b) != "sea" {
		t.Fatal("the original changed")
	}
}

func TestMissingShareStaysRemovable(t *testing.T) {
	gone := filepath.Join(t.TempDir(), "USB")
	write(t, "x", gone, "a")
	s, guest := start(t, config{})
	host := newClient(t, guest.base)
	guest.login()
	host.loginHost(s)
	host.want(204, "POST", "/api/shares", pathJSON(gone))
	os.RemoveAll(gone)
	if got := guest.want(200, "GET", "/api/files", ""); strings.Contains(got, "USB") {
		t.Fatal(got)
	}
	if got := host.want(200, "GET", "/api/files", ""); !strings.Contains(got, `"missing":true`) {
		t.Fatal(got)
	}
	guest.want(200, "GET", "/api/zip", "")
}

func TestCannotShareTheWholeComputer(t *testing.T) {
	home := filepath.Join(t.TempDir(), "users", "me")
	os.MkdirAll(home, 0o755)
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	s, host := start(t, config{})
	host.loginHost(s)
	root := filepath.VolumeName(home) + string(filepath.Separator)
	for _, p := range []string{home, filepath.Dir(home), root, "relative", filepath.Join(home, "none")} {
		host.want(400, "POST", "/api/shares", pathJSON(p))
	}
}

func TestOwnerControlsAreNotOnTheInternet(t *testing.T) {
	s, _ := start(t, config{})
	ts := httptest.NewServer(s.handler(fromInternet))
	defer ts.Close()
	c := newClient(t, ts.URL)
	c.http.Jar = nil // the cookie is for https only, so send it by hand
	cookie := hostCookie + "=" + s.devices.HostKey
	c.want(200, "GET", "/api/files", "", "Cookie", cookie)
	c.want(403, "GET", "/api/computer", "", "Cookie", cookie)
}

func TestThumbnails(t *testing.T) {
	s, c := start(t, config{})
	// Left half red, right half blue.
	img := image.NewRGBA(image.Rect(0, 0, 400, 400))
	for y := range 400 {
		for x := range 400 {
			img.Set(x, y, color.RGBA{255, 0, 0, 255})
			if x >= 200 {
				img.Set(x, y, color.RGBA{0, 0, 255, 255})
			}
		}
	}
	var p, j bytes.Buffer
	png.Encode(&p, img)
	jpeg.Encode(&j, img, nil)
	// EXIF turn 6: the camera was held upright, so the left side belongs on top.
	exif := "\xff\xe1\x00\x22Exif\x00\x00MM\x00*\x00\x00\x00\x08\x00\x01\x01\x12\x00\x03\x00\x00\x00\x01\x00\x06\x00\x00\x00\x00\x00\x00"
	turned := "\xff\xd8" + exif + j.String()[2:]
	write(t, p.String(), s.cfg.Folder, "a.png")
	write(t, turned, s.cfg.Folder, "b.jpg")
	write(t, "not a picture", s.cfg.Folder, "c.jpg")
	c.login()
	red := func(path string, x, y int) bool {
		out, err := jpeg.Decode(strings.NewReader(c.want(200, "GET", "/api/thumb?path="+path, "")))
		if err != nil || out.Bounds().Dx() != thumbSize {
			t.Fatal(err)
		}
		r, _, b, _ := out.At(x, y).RGBA()
		return r > b
	}
	if !red("a.png", 10, 180) || red("a.png", 180, 10) {
		t.Error("a.png is wrong")
	}
	if !red("b.jpg", 180, 10) || red("b.jpg", 10, 180) {
		t.Error("b.jpg was not turned upright")
	}
	c.want(404, "GET", "/api/thumb?path=c.jpg", "")
	c.want(404, "GET", "/api/thumb?path=none.jpg", "")
}
