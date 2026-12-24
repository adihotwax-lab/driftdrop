package main

import (
	"cmp"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode"
)

// Every connected device can own files. The computer running Driftdrop serves
// its own from disk. Any other device lists what it shares and answers requests
// for the contents, which pass through here without being stored.
// docs/device-protocol.md describes this for people writing a native app.

const (
	computerID = "computer" // the computer running Driftdrop
	appID      = "app"      // another app that knows only the address and password

	accessAsked   = "asked"
	accessAllowed = "allowed"
	accessBlocked = "blocked"

	pieceSize     = 4 << 20 // how much of a file is asked for at once
	pieceTimeout  = 40 * time.Second
	maxThumbBytes = 1 << 20
	maxCatalogue  = 20000
	maxDevices    = 500
	maxWaiting    = 5  // installs waiting for an answer at once
	maxPieces     = 32 // pieces held in memory at once, across all downloads
	onlineFor     = 12 * time.Second
	pollFor       = 20 * time.Second
	forgetAfter   = time.Hour
)

type device struct {
	ID     string    `json:"id"`
	Name   string    `json:"name"`
	Auth   string    `json:"auth,omitempty"` // which password it signed in with
	Anyone bool      `json:"anyone,omitempty"`
	Seen   time.Time `json:"seen"`
	Peer   bool      `json:"peer,omitempty"` // an install known by its key, with no password
	Said   string    `json:"said,omitempty"` // the name it gave itself
	Via    string    `json:"via,omitempty"`  // the install a browser comes through

	visits   map[string]time.Time
	activity []event

	internet bool
	page     string // the open page that holds the files
	files    map[string]peerFile
	jobs     []*job
	wake     chan struct{}
	polling  int
}

type peerFile struct {
	Key      string    `json:"key"`
	Path     string    `json:"path"`
	Size     int64     `json:"size"`
	Modified time.Time `json:"modified"`
}

// job asks a device for part of a file, or for a small preview of it.
type job struct {
	ID     string `json:"id"`
	Kind   string `json:"kind"` // file or thumb
	Key    string `json:"key"`
	Offset int64  `json:"offset"`
	Length int64  `json:"length"`

	owner  string
	answer chan []byte // nil when the device can't read the file
}

type savedState struct {
	Key       []byte                       `json:"key"`                 // this install's lasting identity
	Addresses []string                     `json:"addresses,omitempty"` // installs added by hand
	Port      int                          `json:"port"`
	NodeID    string                       `json:"id"`
	Password  string                       `json:"password"`
	HostKey   string                       `json:"hostKey"`
	Devices   map[string]*device           `json:"devices"`
	Access    map[string]map[string]string `json:"access"` // owner, then viewer
}

type devices struct {
	file string // empty remembers nothing

	mu sync.Mutex
	savedState
	waiting   map[string]*job
	pieces    chan struct{}
	listeners map[chan event]bool
}

func loadDevices(file string) *devices {
	d := &devices{file: file, waiting: map[string]*job{}, pieces: make(chan struct{}, maxPieces), listeners: map[chan event]bool{}}
	if file != "" {
		if b, err := os.ReadFile(file); err == nil {
			json.Unmarshal(b, &d.savedState)
		}
	}
	if d.Devices == nil {
		d.Devices = map[string]*device{}
	}
	if d.Access == nil {
		d.Access = map[string]map[string]string{}
	}
	if d.HostKey == "" {
		d.HostKey = rand.Text()
	}
	if d.Devices[computerID] == nil {
		d.Devices[computerID] = &device{ID: computerID}
	}
	for _, dev := range d.Devices {
		dev.wake = make(chan struct{}, 1)
	}
	return d
}

// save is called with the lock held. The file holds the password, so only this
// user may read it.
func (d *devices) save() error {
	if d.file == "" {
		return nil
	}
	b, err := json.MarshalIndent(d.savedState, "", "  ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(d.file), 0o700); err != nil {
		return err
	}
	tmp := d.file + ".new"
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, d.file)
}

func fingerprint(s string) string {
	h := sha256.Sum256([]byte(s))
	return hex.EncodeToString(h[:16])
}

func cleanDeviceName(s string) string {
	s = strings.Join(strings.Fields(strings.Map(func(r rune) rune {
		if unicode.IsControl(r) || unicode.Is(unicode.Bidi_Control, r) {
			return ' '
		}
		return r
	}, strings.ToValidUTF8(s, ""))), " ")
	if r := []rune(s); len(r) > 40 {
		s = string(r[:40])
	}
	return s
}

// uniqueName keeps two iPhones apart in a prompt. Called with the lock held.
func (d *devices) uniqueName(id, name string) string {
	name = cmp.Or(cleanDeviceName(name), "Device")
	out := name
	for i := 2; ; i++ {
		clash := false
		for _, o := range d.Devices {
			clash = clash || o.ID != id && strings.EqualFold(o.Name, out)
		}
		if !clash {
			return out
		}
		out = name + " " + itoa(i)
	}
}

// signIn records a device under its secret, which only that device holds.
func (d *devices) signIn(secret, name, password string) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	now := time.Now()
	d.prune()
	id := fingerprint(secret)
	dev := d.Devices[id]
	if dev == nil {
		if len(d.Devices) >= maxDevices {
			return errors.New("too many devices are connected")
		}
		dev = &device{ID: id, wake: make(chan struct{}, 1)}
		dev.Name = d.uniqueName(id, name)
		d.Devices[id] = dev
	}
	dev.Auth, dev.Seen = fingerprint(password), now
	return d.save()
}

func (d *devices) prune() {
	for id, o := range d.Devices {
		if id != computerID && time.Since(o.Seen) > forgetAfter && !d.hasAccessEntries(id) {
			delete(d.Devices, id)
		}
	}
}

// identifyPeer keeps a record of an install, or of a browser that comes through
// one. The caller has checked the key behind id.
func (d *devices) identifyPeer(id, name, via string) bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	dev := d.Devices[id]
	if dev == nil {
		d.prune()
		if len(d.Devices) >= maxDevices {
			return false
		}
		dev = &device{ID: id, Peer: true, wake: make(chan struct{}, 1)}
		d.Devices[id] = dev
	}
	if dev.Name == "" || dev.Said != name {
		dev.Said, dev.Name = name, d.uniqueName(id, name)
	}
	dev.Seen, dev.Via = time.Now(), via
	return true
}

func (d *devices) hasAccessEntries(id string) bool {
	if len(d.Access[id]) > 0 {
		return true
	}
	for _, viewers := range d.Access {
		if viewers[id] != "" {
			return true
		}
	}
	return false
}

// identify returns the ID of a signed-in device, or "".
func (d *devices) identify(secret, password string, tunnel bool) string {
	d.mu.Lock()
	defer d.mu.Unlock()
	dev := d.Devices[fingerprint(secret)]
	if dev == nil || dev.Auth == "" || dev.Auth != fingerprint(password) {
		return ""
	}
	dev.Seen, dev.internet = time.Now(), tunnel
	return dev.ID
}

func (d *devices) signOut(id string) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if dev := d.Devices[id]; dev != nil && id != computerID {
		dev.Auth, dev.page, dev.files, dev.Seen = "", "", nil, time.Time{}
		d.save()
	}
}

func (d *devices) allowed(owner, viewer string) bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.isAllowed(owner, viewer)
}

func (d *devices) isAllowed(owner, viewer string) bool {
	if owner == viewer {
		return true
	}
	dev, state := d.Devices[owner], d.Access[owner][viewer]
	if dev == nil {
		return false
	}
	// "Anyone" means anyone with the password, which installs have not shown.
	who := d.Devices[viewer]
	return state == accessAllowed || dev.Anyone && state != accessBlocked && (who == nil || !who.Peer)
}

func (d *devices) online(dev *device) bool {
	return dev.ID == computerID || (dev.Auth != "" || dev.Peer) && (dev.polling > 0 || time.Since(dev.Seen) < onlineFor)
}

// ask records that viewer wants to see owner's files. An answer already given
// stands, so an owner is asked only once.
func (d *devices) ask(owner, viewer string) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	// Another install keeps its own answers, so it has to be asked over there.
	if dev := d.Devices[owner]; dev == nil || dev.Peer {
		return errors.New("that device is not connected right now")
	}
	if d.isAllowed(owner, viewer) || d.Access[owner][viewer] != "" {
		return nil
	}
	who := d.Devices[viewer]
	if who.Peer {
		// Installs need no password, so don't let strangers bury the owner in prompts.
		waiting := 0
		for id, state := range d.Access[owner] {
			if o := d.Devices[id]; state == accessAsked && o != nil && o.Peer {
				waiting++
			}
		}
		if waiting >= maxWaiting {
			return errors.New("too many devices are waiting for an answer")
		}
	}
	if owner == computerID {
		d.publish(event{Type: "request", ID: viewer, Name: who.Name, Code: d.codeFor(who), Via: who.Via, Time: time.Now().UTC()})
	}
	return d.setAccess(owner, viewer, accessAsked)
}

func (d *devices) setAccess(owner, viewer, state string) error {
	if state == "" {
		delete(d.Access[owner], viewer)
	} else {
		if d.Access[owner] == nil {
			d.Access[owner] = map[string]string{}
		}
		d.Access[owner][viewer] = state
	}
	return d.save()
}

func (d *devices) codeFor(dev *device) string {
	if !dev.Peer || dev.Via != "" {
		return ""
	}
	return matchCode(d.NodeID, dev.ID)
}

type deviceView struct {
	ID       string `json:"id"`
	Name     string `json:"name"`
	Computer bool   `json:"computer"`
	Online   bool   `json:"online"`
	Internet bool   `json:"internet"`
	Sharing  bool   `json:"sharing"`
	App      bool   `json:"app"`           // another install, not a browser
	Via      string `json:"via,omitempty"` // the install it comes through
	Code     string `json:"code,omitempty"`
	Access   string `json:"access"` // what this device lets me do
	Theirs   string `json:"theirs"` // what I let this device do
}

// view lists the other devices as one device sees them.
func (d *devices) view(me string) (self map[string]any, others []deviceView) {
	d.mu.Lock()
	defer d.mu.Unlock()
	others = []deviceView{}
	for id, dev := range d.Devices {
		theirs := d.Access[me][id]
		if id == me || !d.online(dev) && theirs == "" && d.Access[id][me] != accessAllowed {
			continue
		}
		if who := d.Devices[me]; who != nil && who.Peer && (dev.Peer || id != computerID && !d.isAllowed(computerID, me)) {
			continue // another install hears about browsers here once it is allowed in
		}
		access := d.Access[id][me]
		if d.isAllowed(id, me) {
			access = accessAllowed
		}
		v := deviceView{
			ID: id, Name: dev.Name, Computer: id == computerID, Online: d.online(dev), Internet: dev.internet,
			Sharing: id == computerID || len(dev.files) > 0, Access: access, Theirs: theirs,
			App: dev.Peer && dev.Via == "", Via: dev.Via,
		}
		if me == computerID {
			v.Code = d.codeFor(dev)
		}
		others = append(others, v)
	}
	slices.SortFunc(others, func(a, b deviceView) int {
		if a.Computer != b.Computer {
			if a.Computer {
				return -1
			}
			return 1
		}
		return strings.Compare(strings.ToLower(a.Name), strings.ToLower(b.Name))
	})
	self = map[string]any{"id": me, "computer": me == computerID}
	if dev := d.Devices[me]; dev != nil {
		self["name"], self["anyone"] = dev.Name, dev.Anyone
	}
	return self, others
}

// Requests between devices

func (d *devices) enqueue(owner, viewer string, j *job) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	dev := d.Devices[owner]
	if dev == nil || dev.page == "" || !d.isAllowed(owner, viewer) {
		return errUnavailable
	}
	j.ID, j.owner, j.answer = rand.Text(), owner, make(chan []byte, 1)
	d.waiting[j.ID] = j
	dev.jobs = append(dev.jobs, j)
	select {
	case dev.wake <- struct{}{}:
	default:
	}
	return nil
}

func (d *devices) forget(j *job) {
	d.mu.Lock()
	defer d.mu.Unlock()
	delete(d.waiting, j.ID)
	if dev := d.Devices[j.owner]; dev != nil {
		dev.jobs = slices.DeleteFunc(dev.jobs, func(o *job) bool { return o == j })
	}
}

// claim hands a job's answer to one sender only.
func (d *devices) claim(id, owner string) *job {
	d.mu.Lock()
	defer d.mu.Unlock()
	j := d.waiting[id]
	if j == nil || j.owner != owner {
		return nil
	}
	delete(d.waiting, id)
	return j
}

var errUnavailable = errors.New("that device is not sharing right now")

func (d *devices) fetch(ctx context.Context, owner, viewer string, j job) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, pieceTimeout)
	defer cancel()
	select {
	case d.pieces <- struct{}{}:
		defer func() { <-d.pieces }()
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	if err := d.enqueue(owner, viewer, &j); err != nil {
		return nil, err
	}
	defer d.forget(&j)
	select {
	case b := <-j.answer:
		if b == nil || j.Kind == "file" && int64(len(b)) != j.Length {
			return nil, errUnavailable
		}
		return b, nil
	case <-ctx.Done():
		return nil, errUnavailable
	}
}

// peerReader reads a file that is on another device, a piece at a time.
type peerReader struct {
	ctx           context.Context
	d             *devices
	owner, viewer string
	file          peerFile

	at    int64
	piece []byte
	start int64
}

func (p *peerReader) Seek(offset int64, whence int) (int64, error) {
	switch whence {
	case io.SeekCurrent:
		offset += p.at
	case io.SeekEnd:
		offset += p.file.Size
	}
	if offset < 0 {
		return 0, errors.New("negative position")
	}
	p.at = offset
	return offset, nil
}

func (p *peerReader) Read(b []byte) (int, error) {
	if p.at >= p.file.Size {
		return 0, io.EOF
	}
	if p.at < p.start || p.at >= p.start+int64(len(p.piece)) {
		length := min(pieceSize, p.file.Size-p.at)
		piece, err := p.d.fetch(p.ctx, p.owner, p.viewer, job{Kind: "file", Key: p.file.Key, Offset: p.at, Length: length})
		if err != nil {
			return 0, err
		}
		p.piece, p.start = piece, p.at
	}
	n := copy(b, p.piece[p.at-p.start:])
	p.at += int64(n)
	return n, nil
}

func (d *devices) peerFile(owner, p string) (peerFile, bool) {
	d.mu.Lock()
	defer d.mu.Unlock()
	dev := d.Devices[owner]
	if dev == nil || !d.online(dev) {
		return peerFile{}, false
	}
	f, ok := dev.files[p]
	return f, ok
}

func (s *server) listPeerFiles(w http.ResponseWriter, r *http.Request, owner string) {
	dir := r.URL.Query().Get("path")
	if dir != "" {
		if _, err := cleanPath(dir); err != nil {
			fileError(w, err)
			return
		}
		dir += "/"
	}
	s.devices.mu.Lock()
	found := map[string]entry{}
	online := false
	if dev := s.devices.Devices[owner]; dev != nil {
		online = s.devices.online(dev)
		for p, f := range dev.files {
			rest, ok := strings.CutPrefix(p, dir)
			if !ok {
				continue
			}
			name, _, nested := strings.Cut(rest, "/")
			e := entry{Name: name, Dir: nested, Modified: f.Modified}
			if nested {
				if old, ok := found[name]; ok && old.Modified.After(e.Modified) {
					continue
				}
			} else {
				e.Size, e.View = f.Size, viewKind(name)
				e.Thumb = e.View == "image"
				if owner == viewerOf(r).id {
					e.Key = f.Key
				}
			}
			found[name] = e
		}
	}
	s.devices.mu.Unlock()
	if !online {
		fail(w, http.StatusServiceUnavailable, "That device is not connected right now.")
		return
	}
	if dir != "" && len(found) == 0 {
		fail(w, http.StatusNotFound, "that folder is no longer shared")
		return
	}
	if dir == "" {
		s.devices.note(owner, viewerOf(r).id, "browse", "")
	}
	out := make([]entry, 0, len(found))
	for _, e := range found {
		out = append(out, e)
	}
	sortEntries(out)
	reply(w, http.StatusOK, map[string]any{"files": out, "canAdd": false})
}

func (s *server) getPeerFile(w http.ResponseWriter, r *http.Request, owner string) {
	f, ok := s.devices.peerFile(owner, r.URL.Query().Get("path"))
	if !ok {
		fail(w, http.StatusNotFound, "that file is not shared right now")
		return
	}
	s.noteFile(r, owner, f.Path)
	serveContent(w, r, path.Base(f.Path), f.Modified, &peerReader{ctx: r.Context(), d: s.devices, owner: owner, viewer: viewerOf(r).id, file: f})
}

func (s *server) getPeerThumb(w http.ResponseWriter, r *http.Request, owner string) {
	f, ok := s.devices.peerFile(owner, r.URL.Query().Get("path"))
	var b []byte
	err := errUnavailable
	if ok && viewKind(f.Path) == "image" {
		b, err = s.devices.fetch(r.Context(), owner, viewerOf(r).id, job{Kind: "thumb", Key: f.Key})
	}
	if err != nil {
		fail(w, http.StatusNotFound, "there is no preview for that file")
		return
	}
	sendThumb(w, b)
}

// What a device does with its own files and permissions

func (s *server) updateDevice(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Name   *string `json:"name"`
		Anyone *bool   `json:"anyone"`
	}
	if !readJSON(w, r, &req) {
		return
	}
	id := viewerOf(r).id
	s.devices.mu.Lock()
	defer s.devices.mu.Unlock()
	dev := s.devices.Devices[id]
	if req.Name != nil && cleanDeviceName(*req.Name) != "" {
		dev.Name = s.devices.uniqueName(id, *req.Name)
	}
	if req.Anyone != nil {
		dev.Anyone = *req.Anyone
	}
	saved(w, s.devices.save())
}

func (s *server) askAccess(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	var err error
	if n, inner := s.peers.find(id); n != nil && !viewerOf(r).peer {
		err = s.peers.ask(r, n, inner)
	} else {
		err = s.devices.ask(id, viewerOf(r).id)
	}
	if err != nil {
		fail(w, http.StatusNotFound, sentence(err))
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// answerAccess is how an owner allows a device, blocks it, or takes an answer
// back so that it has to ask again.
func (s *server) answerAccess(w http.ResponseWriter, r *http.Request) {
	var req struct {
		State string `json:"state"`
	}
	if !readJSON(w, r, &req) {
		return
	}
	if req.State != "" && req.State != accessAllowed && req.State != accessBlocked {
		fail(w, http.StatusBadRequest, "that request could not be read")
		return
	}
	s.devices.mu.Lock()
	defer s.devices.mu.Unlock()
	if s.devices.Devices[r.PathValue("id")] == nil {
		fail(w, http.StatusNotFound, "That device is no longer connected.")
		return
	}
	saved(w, s.devices.setAccess(viewerOf(r).id, r.PathValue("id"), req.State))
}

func saved(w http.ResponseWriter, err error) {
	if err != nil {
		fail(w, http.StatusInternalServerError, "That works for now, but the sharing computer could not save it for next time.")
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// setCatalogue replaces the list of files a device shares. Only names, sizes
// and dates arrive here; the files stay on the device.
func (s *server) setCatalogue(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Page  string     `json:"page"`
		Files []peerFile `json:"files"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 8<<20)).Decode(&req); err != nil || len(req.Files) > maxCatalogue || req.Page == "" {
		fail(w, http.StatusBadRequest, "That is too many files to share at once.")
		return
	}
	files := make(map[string]peerFile, len(req.Files))
	folders := map[string]bool{}
	for _, f := range req.Files {
		if f.Size < 0 {
			continue
		}
		parts := strings.Split(f.Path, "/")
		for i := range parts {
			parts[i] = safeName(parts[i])
		}
		dir := ""
		for _, p := range parts[:len(parts)-1] {
			dir = path.Join(dir, p)
			folders[dir] = true
		}
		f.Path = path.Join(dir, numbered(parts[len(parts)-1], func(n string) bool {
			_, taken := files[path.Join(dir, n)]
			return taken || folders[path.Join(dir, n)]
		}))
		f.Modified = f.Modified.UTC()
		files[f.Path] = f
	}
	s.devices.mu.Lock()
	defer s.devices.mu.Unlock()
	dev := s.devices.Devices[viewerOf(r).id]
	dev.page, dev.files = req.Page, files
	if len(files) == 0 {
		dev.page = ""
	}
	w.WriteHeader(http.StatusNoContent)
}

// nextJobs holds the request open until someone wants one of the files.
func (s *server) nextJobs(w http.ResponseWriter, r *http.Request) {
	d, id := s.devices, viewerOf(r).id
	d.mu.Lock()
	dev := d.Devices[id]
	dev.polling++
	d.mu.Unlock()
	defer func() {
		d.mu.Lock()
		dev.polling--
		dev.Seen = time.Now()
		d.mu.Unlock()
	}()
	timeout := time.NewTimer(pollFor)
	defer timeout.Stop()
	for {
		d.mu.Lock()
		page, jobs := dev.page, dev.jobs
		if page == r.URL.Query().Get("page") {
			dev.jobs = nil
		}
		d.mu.Unlock()
		switch {
		case page == "":
			fail(w, http.StatusNotFound, "send the list of files first")
			return
		case page != r.URL.Query().Get("page"):
			fail(w, http.StatusConflict, "another page on this device is sharing now")
			return
		case len(jobs) > 0:
			reply(w, http.StatusOK, map[string]any{"jobs": jobs})
			return
		}
		select {
		case <-dev.wake:
		case <-timeout.C:
			reply(w, http.StatusOK, map[string]any{"jobs": []*job{}})
			return
		case <-r.Context().Done():
			return
		}
	}
}

func (s *server) answerJob(w http.ResponseWriter, r *http.Request) {
	j := s.devices.claim(r.PathValue("id"), viewerOf(r).id)
	if j == nil {
		fail(w, http.StatusNotFound, "nobody is waiting for that any more")
		return
	}
	limit := j.Length
	if j.Kind == "thumb" {
		limit = maxThumbBytes
	}
	var b []byte
	if r.Method == http.MethodPost {
		src := &stallReader{r: http.MaxBytesReader(w, r.Body, limit), c: http.NewResponseController(w)}
		var err error
		if b, err = io.ReadAll(src); err != nil {
			b = nil
		}
		src.c.SetReadDeadline(time.Time{})
	}
	j.answer <- b
	w.WriteHeader(http.StatusNoContent)
}
