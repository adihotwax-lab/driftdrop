package main

import (
	"bufio"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// install runs a whole copy of the app, reachable by browsers and other copies.
func install(t *testing.T, name string) (*server, *client) {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	s, err := newServer(config{Folder: t.TempDir(), Password: testPassword, Name: name, Port: ln.Addr().(*net.TCPAddr).Port})
	if err != nil {
		t.Fatal(err)
	}
	plain, secure := split(ln)
	hs, ps := newHTTPServer(s.handler(fromNetwork)), newHTTPServer(s.handler(fromPeer))
	ps.TLSConfig = s.peers.serverTLS()
	go hs.Serve(plain)
	go ps.ServeTLS(secure, "", "")
	t.Cleanup(func() { hs.Close(); ps.Close(); s.Close() })
	c := newClient(t, "http://"+ln.Addr().String())
	c.loginHost(s)
	return s, c
}

func eventually(t *testing.T, what string, ok func() bool) {
	t.Helper()
	for range 200 {
		if ok() {
			return
		}
		time.Sleep(25 * time.Millisecond)
	}
	t.Fatal("never happened: " + what)
}

func TestInstallsShareDirectly(t *testing.T) {
	askFirst(t)
	laptopS, laptop := install(t, "Laptop")
	pixelS, pixel := install(t, "Pixel")
	big := strings.Repeat("abcdefghij", 200_000)
	write(t, big, pixelS.cfg.Folder, "Camera", "sea.mov")
	write(t, "<script>", pixelS.cfg.Folder, "page.html")
	// Knowing the password must not be needed, or enough, between installs.
	pixelS.devices.Devices[computerID].Anyone = true

	laptop.want(502, "POST", "/api/peers", `{"address":"127.0.0.1:1"}`)
	laptop.want(502, "POST", "/api/peers", `{"address":"`+laptop.base+`"}`)
	laptop.want(204, "POST", "/api/peers", `{"address":"`+pixel.base+`/#p=x"}`)
	var pixelID string
	eventually(t, "the laptop lists the phone", func() bool {
		pixelID, _, _ = laptop.device("Pixel")
		n, _ := laptopS.peers.find(pixelID)
		return n != nil
	})
	eventually(t, "the phone lists the laptop", func() bool { id, _, _ := pixel.device("Laptop"); return id == laptopS.peers.id })
	if pixelID != pixelS.peers.id {
		t.Fatal(pixelID)
	}

	news, stop := pixelS.devices.subscribe()
	defer stop()
	at := "device=" + pixelID + "&path="
	laptop.want(403, "GET", "/api/files?"+at, "")
	laptop.want(204, "POST", "/api/access/"+pixelID, "")
	if e := <-news; e.Type != "request" || e.Name != "Laptop" || e.Code != matchCode(pixelID, laptopS.peers.id) {
		t.Fatalf("%+v", e)
	}
	pixel.want(204, "PUT", "/api/access/"+laptopS.peers.id, `{"state":"allowed"}`)

	if got := laptop.want(200, "GET", "/api/files?"+at, ""); !strings.Contains(got, "Camera") {
		t.Fatal(got)
	}
	if got := laptop.want(200, "GET", "/api/file?"+at+"Camera/sea.mov&view=1", ""); got != big {
		t.Fatal("contents differ")
	}
	if got := laptop.want(206, "GET", "/api/file?"+at+"Camera/sea.mov", "", "Range", "bytes=5-9"); got != big[5:10] {
		t.Fatal(got)
	}
	res, _ := laptop.http.Get(laptop.base + "/api/file?" + at + "page.html&view=1")
	res.Body.Close()
	if d := res.Header.Get("Content-Disposition"); !strings.HasPrefix(d, "attachment") {
		t.Fatal(d)
	}
	kinds := ""
	for range 4 {
		kinds += (<-news).Kind + " "
	}
	if kinds != "browse view download view " {
		t.Fatal(kinds)
	}
	if len(laptop.want(200, "GET", "/api/zip?"+at+"Camera", "")) < len(big) {
		t.Fatal("zip is too small")
	}

	pixel.want(204, "PUT", "/api/access/"+laptopS.peers.id, `{"state":"blocked"}`)
	laptop.want(403, "GET", "/api/files?"+at, "")
}

func TestBrowsersReachOtherInstalls(t *testing.T) {
	askFirst(t)
	laptopS, laptop := install(t, "Laptop")
	pixelS, pixel := install(t, "Pixel")
	write(t, "hi", pixelS.cfg.Folder, "a.txt")
	ipad := joined(t, laptop.base, "iPad")
	ipad.serve(map[string]string{"notes.txt": "from the iPad"})
	laptop.want(204, "POST", "/api/peers", `{"address":"`+pixel.base+`"}`)

	// The iPad opens the phone's files, and the phone's owner is asked about it by name.
	pixelID := pixelS.peers.id
	eventually(t, "the iPad can ask the phone", func() bool {
		code, _ := ipad.do("POST", "/api/access/"+pixelID, "")
		return code == 204
	})
	id, _, theirs := pixel.device("iPad")
	if theirs != accessAsked || id != laptopS.peers.id+"."+ipad.state().Me.ID {
		t.Fatal(id, theirs)
	}
	pixel.want(204, "PUT", "/api/access/"+id, `{"state":"allowed"}`)
	if got := ipad.want(200, "GET", "/api/file?path=a.txt&device="+pixelID, ""); got != "hi" {
		t.Fatal(got)
	}
	laptop.want(403, "GET", "/api/file?path=a.txt&device="+pixelID, "")

	// The phone sees the iPad's files once both the laptop and the iPad agree.
	eventually(t, "the phone lists the laptop", func() bool { id, _, _ := pixel.device("Laptop"); return id != "" })
	laptop.want(204, "PUT", "/api/access/"+pixelID, `{"state":"allowed"}`)
	pixel.want(403, "GET", "/api/files?path=&device="+id, "")
	eventually(t, "the phone can ask the iPad", func() bool {
		pixel.state()
		code, _ := pixel.do("POST", "/api/access/"+id, "")
		_, _, theirs := ipad.device("Pixel")
		return code == 204 && theirs == accessAsked
	})
	ipad.want(204, "PUT", "/api/access/"+pixelID, `{"state":"allowed"}`)
	if got := pixel.want(200, "GET", "/api/file?path=notes.txt&device="+id, ""); got != "from the iPad" {
		t.Fatal(got)
	}
}

func TestStrangersGetNothing(t *testing.T) {
	askFirst(t)
	s, c := install(t, "Laptop")
	stranger, _ := install(t, "Stranger")
	joined(t, c.base, "iPad").serve(map[string]string{"a": "a"})
	addr := strings.TrimPrefix(c.base, "http://")
	k := stranger.peers.client(s.peers.id, nil)
	get := func(method, p string) (int, string) {
		req, _ := http.NewRequest(method, "https://"+addr+p, strings.NewReader("{}"))
		res, err := k.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		b, _ := bufio.NewReader(res.Body).ReadString(0)
		return res.StatusCode, b
	}
	if _, got := get("GET", "/api/share"); strings.Contains(got, testPassword) || strings.Contains(got, "iPad") {
		t.Fatal(got)
	}
	for _, r := range [][2]string{{"GET", "/api/files"}, {"GET", "/api/file?path=a"}, {"GET", "/api/zip"}, {"GET", "/api/thumb?path=a.png"}} {
		if code, _ := get(r[0], r[1]); code != 403 {
			t.Fatal(r, code)
		}
	}
	for _, r := range [][2]string{{"GET", "/"}, {"POST", "/api/uploads"}, {"GET", "/api/computer"}, {"POST", "/api/shares"}, {"PUT", "/api/access/x"}, {"POST", "/api/login"}, {"GET", "/api/events"}} {
		if code, _ := get(r[0], r[1]); code != 404 && code != 405 {
			t.Fatal(r, code)
		}
	}
	// A connection meant for one device must not reach another.
	if _, err := stranger.peers.client(strings.Repeat("0", 32), nil).Get("https://" + addr + "/api/share"); err == nil {
		t.Fatal("accepted the wrong key")
	}
	// New keys are free, so the number of open prompts is limited.
	refused := false
	for i := range maxWaiting + 1 {
		id := strings.Repeat("0", 31) + itoa(i)
		s.devices.identifyPeer(id, "Spam", "")
		refused = s.devices.ask(computerID, id) != nil
	}
	if !refused {
		t.Fatal("no limit on prompts")
	}
}

func TestEventsForTheAppAroundIt(t *testing.T) {
	s, c := start(t, config{HostKey: "a-key-set-by-the-android-app"})
	req, _ := http.NewRequest("GET", c.base+"/api/events", nil)
	req.Header.Set("Authorization", "Bearer a-key-set-by-the-android-app")
	res, err := c.http.Do(req)
	if err != nil || res.StatusCode != 200 {
		t.Fatal(err, res.Status)
	}
	defer res.Body.Close()
	in := bufio.NewReader(res.Body)
	in.ReadString('\n')
	in.ReadString('\n')
	write(t, "x", s.cfg.Folder, "a.jpg")
	c.login()
	c.want(200, "GET", "/api/file?path=a.jpg&view=1", "")
	c.want(200, "GET", "/api/file?path=a.jpg&view=1", "")
	if l, _ := in.ReadString('\n'); l != "event: access\n" {
		t.Fatal(l)
	}
	if l, _ := in.ReadString('\n'); !strings.Contains(l, `"kind":"view","path":"a.jpg"`) {
		t.Fatal(l)
	}
	if n := len(s.devices.recent(computerID)); n != 1 {
		t.Fatal(n)
	}
	c.want(403, "GET", "/api/events", "")
}

func TestUsualFoldersAreOfferedOnce(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	write(t, "x", home, "Pictures", "a.jpg")
	write(t, "x", home, "OneDrive", "Pictures", "b.jpg")
	os.MkdirAll(filepath.Join(home, "Documents"), 0o755) // empty, so not worth showing
	offers := personalFolders()
	if len(offers) != 2 || offers[0].Name != "Pictures" || offers[1].Name != "Pictures (OneDrive)" {
		t.Fatalf("%+v", offers)
	}
	file := filepath.Join(t.TempDir(), "shares.json")
	free := func(string) bool { return false }
	s := loadShares(file)
	s.offer("Pictures", offers[0].Path, free)
	s.remove("Pictures")
	again := loadShares(file)
	again.offer("Pictures", offers[0].Path, free)
	if len(again.list()) != 0 {
		t.Fatal("came back after the owner stopped sharing it")
	}
}

func TestAddressesFromAFile(t *testing.T) {
	f := filepath.Join(t.TempDir(), "addresses")
	s := &server{cfg: config{AddressFile: f}}
	if s.addresses() != nil {
		t.Fatal("expected none")
	}
	write(t, "192.168.43.1 192.168.43.255\n\nnonsense\n10.0.0.2\n", f)
	if got := s.addresses(); len(got) != 2 || got[0] != (address{"192.168.43.1", "192.168.43.255"}) || got[1].IP != "10.0.0.2" {
		t.Fatalf("%+v", got)
	}
}

// Behind a router or a port mapping, the address an install is seen to call from
// may not lead back to it.
func TestWorkingAddressIsKept(t *testing.T) {
	askFirst(t)
	laptopS, laptop := install(t, "Laptop")
	_, pixel := install(t, "Pixel")
	laptop.want(204, "POST", "/api/peers", `{"address":"`+pixel.base+`"}`)
	p := laptopS.peers
	var n *peer
	eventually(t, "they meet", func() bool {
		id, _, _ := laptop.device("Pixel")
		n, _ = p.find(id)
		return n != nil
	})
	good := strings.TrimPrefix(pixel.base, "http://")
	at := func() string { p.mu.Lock(); defer p.mu.Unlock(); return n.addr }

	p.mu.Lock()
	n.seen = time.Now().Add(-peerRest - time.Second) // not checked for a while
	p.mu.Unlock()
	p.meet(n.id, "127.0.0.1:1")
	if at() != good {
		t.Fatal("a working address was replaced by", at())
	}

	// It is found again after it moves.
	p.mu.Lock()
	n.addr = "127.0.0.1:1"
	p.mu.Unlock()
	eventually(t, "it is reached where it moved to", func() bool {
		p.refresh(n, computerID)
		p.meet(n.id, good)
		return at() == good
	})
}
