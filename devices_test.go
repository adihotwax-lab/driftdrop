package main

import (
	"encoding/json"
	"net/http"
	"path/filepath"
	"strings"
	"testing"
)

type shareState struct {
	Me      struct{ ID, Name string }
	Devices []struct {
		ID, Name, Access, Theirs string
		Online, Sharing          bool
	}
}

func (c *client) state() shareState {
	c.t.Helper()
	return parse[shareState](c.t, c.want(200, "GET", "/api/share", ""))
}

func (c *client) device(name string) (id, access, theirs string) {
	c.t.Helper()
	for _, d := range c.state().Devices {
		if d.Name == name {
			return d.ID, d.Access, d.Theirs
		}
	}
	return "", "", ""
}

func joined(t *testing.T, base, name string) *client {
	c := newClient(t, base)
	c.want(204, "POST", "/api/login", `{"password":"`+testPassword+`","name":"`+name+`"}`)
	return c
}

// serve answers requests for a device's files, as its page or app would.
func (c *client) serve(files map[string]string) {
	list := []map[string]any{}
	for p, content := range files {
		list = append(list, map[string]any{"key": p, "path": p, "size": len(content), "modified": "2026-01-02T03:04:05Z"})
	}
	b, _ := json.Marshal(map[string]any{"page": "p1", "files": list})
	c.want(204, "PUT", "/api/device/files", string(b))
	ctx := c.t.Context()
	go func() {
		for ctx.Err() == nil {
			req, _ := http.NewRequestWithContext(ctx, "GET", c.base+"/api/device/jobs?page=p1", nil)
			res, err := c.http.Do(req)
			if err != nil {
				return
			}
			var got struct{ Jobs []job }
			json.NewDecoder(res.Body).Decode(&got)
			res.Body.Close()
			for _, j := range got.Jobs {
				body := "small picture"
				if j.Kind == "file" {
					body = files[j.Key][j.Offset : j.Offset+j.Length]
				}
				req, _ := http.NewRequestWithContext(ctx, "POST", c.base+"/api/device/jobs/"+j.ID, strings.NewReader(body))
				if res, err := c.http.Do(req); err == nil {
					res.Body.Close()
				}
			}
		}
	}()
}

func askFirst(t *testing.T) {
	asks = true
	t.Cleanup(func() { asks = false })
}

func TestComputerAsksOnceAndCanChangeItsMind(t *testing.T) {
	askFirst(t)
	s, phone := start(t, config{})
	write(t, "hello", s.cfg.Folder, "a.txt")
	host := newClient(t, phone.base)
	host.loginHost(s)
	phone.want(204, "POST", "/api/login", `{"password":"`+testPassword+`","name":"iPhone"}`)

	for _, r := range [][2]string{{"GET", "/api/files"}, {"GET", "/api/file?path=a.txt"}, {"GET", "/api/zip"}, {"GET", "/api/thumb?path=a.png"}, {"POST", "/api/uploads"}} {
		phone.want(403, r[0], r[1], `{"name":"x","size":0}`)
	}
	id, _, theirs := host.device("iPhone")
	if theirs != "" {
		t.Fatal("asked before the phone wanted anything")
	}
	phone.want(204, "POST", "/api/access/computer", "")
	if _, _, theirs = host.device("iPhone"); theirs != accessAsked {
		t.Fatal(theirs)
	}
	phone.want(403, "GET", "/api/files", "")
	host.want(204, "PUT", "/api/access/"+id, `{"state":"allowed"}`)
	phone.want(200, "GET", "/api/file?path=a.txt", "")

	host.want(204, "PUT", "/api/access/"+id, `{"state":"blocked"}`)
	phone.want(403, "GET", "/api/files", "")
	phone.want(204, "POST", "/api/access/computer", "")
	if _, _, theirs = host.device("iPhone"); theirs != accessBlocked {
		t.Fatal("a blocked device could ask again")
	}
	host.want(204, "PUT", "/api/device", `{"anyone":true}`)
	phone.want(403, "GET", "/api/files", "")
	host.want(204, "PUT", "/api/access/"+id, `{"state":""}`)
	phone.want(200, "GET", "/api/files", "")
}

func TestOtherAppsNeedTheOpenSetting(t *testing.T) {
	askFirst(t)
	s, c := start(t, config{})
	c.base = strings.Replace(c.base, "http://", "http://any:"+testPassword+"@", 1)
	c.want(403, "GET", "/api/files", "")
	s.devices.Devices[computerID].Anyone = true
	c.want(200, "GET", "/api/files", "")
	c.want(403, "PUT", "/api/device", `{"anyone":true}`)
	c.want(403, "POST", "/api/access/computer", "")
}

func TestDevicesShareWithEachOther(t *testing.T) {
	askFirst(t)
	_, c := start(t, config{})
	phone, tablet, other := joined(t, c.base, "iPhone"), joined(t, c.base, "iPad"), joined(t, c.base, "iPhone")
	if n := other.state().Me.Name; n != "iPhone 2" {
		t.Fatal(n)
	}
	big := strings.Repeat("0123456789", pieceSize/10+1000)
	phone.serve(map[string]string{"big.mov": big, "Trip/sea.jpg": "jpeg", "../../evil.txt": "e"})
	tablet.serve(map[string]string{"notes.txt": "from the tablet"})

	phoneID, access, _ := tablet.device("iPhone")
	at := "device=" + phoneID + "&path="
	if access != "" {
		t.Fatal(access)
	}
	tablet.want(403, "GET", "/api/files?"+at, "")
	tablet.want(403, "GET", "/api/file?"+at+"big.mov", "")
	tablet.want(204, "POST", "/api/access/"+phoneID, "")
	tabletID, _, theirs := phone.device("iPad")
	if theirs != accessAsked {
		t.Fatal(theirs)
	}
	// Only the owner's answer counts.
	other.want(204, "PUT", "/api/access/"+tabletID, `{"state":"allowed"}`)
	tablet.want(403, "GET", "/api/files?"+at, "")
	phone.want(204, "PUT", "/api/access/"+tabletID, `{"state":"allowed"}`)

	list := tablet.want(200, "GET", "/api/files?"+at, "")
	for _, want := range []string{`"Trip"`, `"big.mov"`, `"canAdd":false`} {
		if !strings.Contains(list, want) {
			t.Fatal(list)
		}
	}
	if strings.Contains(list, `".."`) {
		t.Fatal(list)
	}
	if got := tablet.want(200, "GET", "/api/file?"+at+"big.mov", ""); got != big {
		t.Fatal("contents differ")
	}
	if got := tablet.want(206, "GET", "/api/file?"+at+"big.mov", "", "Range", "bytes=4194300-4194313"); got != big[4194300:4194314] {
		t.Fatal(got)
	}
	if got := tablet.want(200, "GET", "/api/thumb?"+at+"Trip/sea.jpg", ""); got != "small picture" {
		t.Fatal(got)
	}
	other.want(403, "GET", "/api/files?"+at, "")
	phone.want(403, "GET", "/api/files?device="+tabletID, "") // allowing is one way

	phone.want(204, "PUT", "/api/access/"+tabletID, `{"state":"blocked"}`)
	tablet.want(403, "GET", "/api/file?"+at+"big.mov", "")
	other.want(404, "POST", "/api/device/jobs/x", "")
}

func TestPermissionsOutliveARestart(t *testing.T) {
	askFirst(t)
	folder, file := t.TempDir(), filepath.Join(t.TempDir(), "driftdrop", "devices.json")
	s, phone := start(t, config{Folder: folder, DevicesFile: file})
	phone.want(204, "POST", "/api/login", `{"password":"`+testPassword+`","name":"iPhone"}`)
	s.devices.ask(computerID, phone.state().Me.ID)
	s.devices.mu.Lock()
	s.devices.setAccess(computerID, phoneIDOf(s), accessAllowed)
	s.devices.mu.Unlock()

	again, err := newServer(config{Folder: folder, DevicesFile: file})
	if err != nil {
		t.Fatal(err)
	}
	defer again.Close()
	if again.cfg.Password != testPassword || again.devices.HostKey != s.devices.HostKey {
		t.Fatal("the password or the owner's key changed")
	}
	if !again.devices.allowed(computerID, phoneIDOf(again)) {
		t.Fatal("the answer was forgotten")
	}
	changed, err := newServer(config{Folder: folder, DevicesFile: file, Password: "another-one"})
	if err != nil {
		t.Fatal(err)
	}
	defer changed.Close()
	for _, c := range phone.http.Jar.Cookies(must(http.NewRequest("GET", phone.base, nil)).URL) {
		if changed.devices.identify(c.Value, "another-one", false) != "" {
			t.Fatal("a new password should sign devices out")
		}
	}
}

func phoneIDOf(s *server) string {
	for id := range s.devices.Devices {
		if id != computerID {
			return id
		}
	}
	return ""
}

func must[T any](v T, err error) T {
	if err != nil {
		panic(err)
	}
	return v
}
