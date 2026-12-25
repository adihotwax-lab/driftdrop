package main

import (
	"bytes"
	"errors"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestPhotoLibrary(t *testing.T) {
	when := time.Date(2026, 12, 24, 10, 0, 0, 0, time.UTC)
	exported := 0
	at := filepath.Join(t.TempDir(), "photos")
	mounts[at] = newLibrary(filepath.Join(t.TempDir(), "tmp"), func(dir string) ([]libraryItem, error) {
		switch dir {
		case ".":
			return []libraryItem{{Name: "2026-12", Dir: true, Modified: when}}, nil
		case "2026-12":
			return []libraryItem{{Name: "sea.jpg", Size: 1, Modified: when}, {Name: "gone.mov", Size: 9, Modified: when}}, nil
		}
		return nil, errors.New("asked for " + dir)
	}, func(name, dest string) error {
		exported++
		if name != "2026-12/sea.jpg" {
			return errors.New("not on this phone")
		}
		return os.WriteFile(dest, []byte("0123456789"), 0o600)
	}, func(name, dest string) error { return os.WriteFile(dest, []byte("small "+name), 0o600) })
	t.Cleanup(func() { delete(mounts, at) }) // after the server has closed

	s, guest := start(t, config{SharesFile: filepath.Join(t.TempDir(), "shares.json")})
	if err := s.shares.offer("Photos", at, s.taken); err != nil {
		t.Fatal(err)
	}
	guest.want(401, "GET", "/api/file?path=Photos/2026-12/sea.jpg", "")
	guest.login()

	if got := guest.want(200, "GET", "/api/files", ""); !strings.Contains(got, `"Photos"`) || strings.Contains(got, at) {
		t.Fatal(got)
	}
	if got := guest.want(200, "GET", "/api/files?path=Photos/2026-12", ""); !strings.Contains(got, `"thumb":true`) || !strings.Contains(got, `"canAdd":false`) {
		t.Fatal(got)
	}
	// The true size counts, not the one in the list, and pieces come from one copy.
	if got := guest.want(200, "GET", "/api/file?path=Photos/2026-12/sea.jpg", ""); got != "0123456789" {
		t.Fatal(got)
	}
	if got := guest.want(206, "GET", "/api/file?path=Photos/2026-12/sea.jpg&view=1", "", "Range", "bytes=7-"); got != "789" {
		t.Fatal(got)
	}
	if exported != 1 {
		t.Fatal(exported)
	}
	if got := guest.want(200, "GET", "/api/thumb?path=Photos/2026-12/gone.mov", ""); got != "small 2026-12/gone.mov" {
		t.Fatal(got)
	}
	guest.want(500, "GET", "/api/file?path=Photos/2026-12/gone.mov", "")
	guest.want(404, "GET", "/api/file?path=Photos/2026-12/other.jpg", "")
	guest.want(400, "GET", "/api/file?path=Photos", "")
	for _, p := range []string{"Photos/../x", "Photos/2026-12/../../x", "Photos/.tmp"} {
		guest.want(400, "GET", "/api/file?path="+p, "")
	}
	if code, _ := guest.do("POST", "/api/uploads", `{"path":"Photos/2026-12","name":"a","size":1}`); code < 400 {
		t.Fatal(code)
	}
	if code, _ := guest.do("DELETE", "/api/file?path=Photos/2026-12/sea.jpg", ""); code < 400 {
		t.Fatal(code)
	}

	// One missing file breaks a zip rather than leaving it out silently.
	if _, err := guest.http.Get(guest.base + "/api/zip?path=Photos/2026-12"); err != nil && !strings.Contains(err.Error(), "EOF") {
		t.Fatal(err)
	}
}

func TestLibraryForgetsOldCopies(t *testing.T) {
	tmp := filepath.Join(t.TempDir(), "tmp")
	var items []libraryItem
	for i := range keepExports + 5 {
		items = append(items, libraryItem{Name: itoa(i) + ".jpg", Modified: time.Now()})
	}
	l := newLibrary(tmp, func(string) ([]libraryItem, error) { return items, nil },
		func(_, dest string) error { return os.WriteFile(dest, bytes.Repeat([]byte("x"), 10), 0o600) }, nil)
	first, err := l.Open("0.jpg")
	if err != nil {
		t.Fatal(err)
	}
	first.Close()
	for _, it := range items {
		f, err := l.Open(it.Name)
		if err != nil {
			t.Fatal(err)
		}
		f.Close()
	}
	if left, _ := os.ReadDir(tmp); len(left) != keepExports {
		t.Fatal(len(left))
	}
}

func TestAnnounceWithoutBroadcast(t *testing.T) {
	canBroadcast = false
	defer func() { canBroadcast = true }()
	to := announceTo("192.168.1.7", net.ParseIP("192.168.1.255"))
	if len(to) != 253 || to[0].String() != "192.168.1.1" || to[252].String() != "192.168.1.254" {
		t.Fatal(len(to), to)
	}
}
