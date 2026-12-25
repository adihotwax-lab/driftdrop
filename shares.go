package main

import (
	"encoding/json"
	"errors"
	"io/fs"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
)

// sharedItem is a folder or file that devices can open where it already is.
// Devices can look at it and download it, but never change it.
type sharedItem struct {
	Name string `json:"name"` // shown at the top level of the list
	Path string `json:"path"`
	Dir  bool   `json:"dir"`
}

type sharedItems struct {
	file string // where the list is kept between runs; empty keeps nothing

	mu      sync.RWMutex
	items   []sharedItem
	offered []string // paths shared at some point, so that a removed one stays off
}

func loadShares(file string) *sharedItems {
	s := &sharedItems{file: file}
	if file == "" {
		return s
	}
	if b, err := os.ReadFile(file); err == nil {
		var saved savedShares
		json.Unmarshal(b, &saved)
		s.items, s.offered = saved.Items, saved.Offered
	}
	return s
}

type savedShares struct {
	Items   []sharedItem `json:"items"`
	Offered []string     `json:"offered"`
}

// offer shares a folder unless it was offered before. The owner's later choice
// to stop sharing it then holds.
func (s *sharedItems) offer(label, p string, taken func(string) bool) error {
	p = filepath.Clean(p)
	info, err := statShare(p)
	if err != nil || !info.IsDir() {
		return nil // not on this device
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if slices.Contains(s.offered, p) || slices.ContainsFunc(s.items, func(it sharedItem) bool { return it.Path == p }) {
		return nil
	}
	s.items = append(s.items, sharedItem{Name: s.freeName(label, taken), Path: p, Dir: true})
	s.offered = append(s.offered, p)
	return s.save()
}

// freeName is called with the lock held.
func (s *sharedItems) freeName(name string, taken func(string) bool) string {
	return numbered(safeName(name), func(n string) bool {
		return taken(n) || slices.ContainsFunc(s.items, func(it sharedItem) bool { return strings.EqualFold(it.Name, n) })
	})
}

// personalFolders are shared from the start. Nobody can open them until the
// owner allows it.
func personalFolders() []place {
	home, err := os.UserHomeDir()
	if err != nil {
		return nil
	}
	var out []place
	videos := "Videos"
	if runtime.GOOS == "darwin" {
		videos = "Movies"
	}
	for _, n := range []string{"Pictures", videos, "Documents", "Downloads", "Desktop"} {
		label := n
		for _, dir := range []string{home, filepath.Join(home, "OneDrive")} { // Windows may use either
			p := filepath.Join(dir, n)
			if items, err := os.ReadDir(p); err == nil && slices.ContainsFunc(items, func(e fs.DirEntry) bool { return !hidden(e.Name()) }) {
				out = append(out, place{label, p, true})
			}
			label = n + " (OneDrive)"
		}
	}
	return out
}

// save is called with the lock held.
func (s *sharedItems) save() error {
	if s.file == "" {
		return nil
	}
	b, err := json.MarshalIndent(savedShares{s.items, s.offered}, "", "  ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(s.file), 0o700); err != nil {
		return err
	}
	return os.WriteFile(s.file, b, 0o600)
}

func (s *sharedItems) list() []sharedItem {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return slices.Clone(s.items)
}

func (s *sharedItems) find(name string) (sharedItem, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	// Ignoring case matches how Windows and macOS compare names, so an item and
	// an uploaded file can't end up answering to the same name.
	i := slices.IndexFunc(s.items, func(it sharedItem) bool { return strings.EqualFold(it.Name, name) })
	if i < 0 {
		return sharedItem{}, false
	}
	return s.items[i], true
}

func (s *sharedItems) add(p string, taken func(string) bool) error {
	if !filepath.IsAbs(p) {
		return errors.New("choose a folder or file on this computer")
	}
	p = filepath.Clean(p)
	info, err := os.Stat(p)
	if err != nil || !(info.IsDir() || isFile(info.Mode())) {
		return errors.New("that folder or file could not be opened")
	}
	if tooBroad(p) {
		return errors.New("that would share nearly everything on this computer, so choose a folder inside it")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if slices.ContainsFunc(s.items, func(it sharedItem) bool { return it.Path == p }) {
		return errors.New("that is already shared")
	}
	s.items = append(s.items, sharedItem{Name: s.freeName(filepath.Base(p), taken), Path: p, Dir: info.IsDir()})
	return s.save()
}

func (s *sharedItems) remove(name string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.items = slices.DeleteFunc(s.items, func(it sharedItem) bool { return it.Name == name })
	return s.save()
}

// tooBroad reports whether p is a whole disk, or holds the home folder.
func tooBroad(p string) bool {
	if filepath.Dir(p) == p {
		return true
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return false
	}
	target, err := os.Stat(p)
	if err != nil {
		return false
	}
	for dir := filepath.Clean(home); ; dir = filepath.Dir(dir) {
		if info, err := os.Stat(dir); err == nil && os.SameFile(info, target) {
			return true
		}
		if filepath.Dir(dir) == dir {
			return false
		}
	}
}

// tree is what a share contains: a folder on disk (os.Root), or something the
// system offers in another way, such as the photo library of an iPhone.
type tree interface {
	FS() fs.FS
	Stat(name string) (fs.FileInfo, error)
	Open(name string) (*os.File, error)
	Close() error
}

// mounts holds the trees that are not on disk, by the path that stands for them.
var mounts = map[string]tree{}

func statShare(p string) (fs.FileInfo, error) {
	if m, ok := mounts[p]; ok {
		return m.Stat(".")
	}
	return os.Stat(p)
}

// spot is a checked place in what this computer shares.
type spot struct {
	root   tree
	rel    string
	shared bool // shared in place, so it can't be changed
	opened bool
}

func (s spot) close() {
	if s.opened {
		s.root.Close()
	}
}

// resolve finds what a path from a device refers to. The caller closes it.
// Shared items are opened per request, so that a drive can still be unplugged.
func (s *server) resolve(p string) (spot, error) {
	p, err := cleanPath(p)
	if err != nil {
		return spot{}, err
	}
	first, rest, _ := strings.Cut(p, "/")
	it, ok := s.shares.find(first)
	if !ok {
		return spot{root: s.root, rel: p}, nil
	}
	if !it.Dir {
		if rest != "" {
			return spot{}, fs.ErrNotExist
		}
		root, err := os.OpenRoot(filepath.Dir(it.Path))
		return spot{root, filepath.Base(it.Path), true, true}, err
	}
	if rest == "" {
		rest = "."
	}
	if m, ok := mounts[it.Path]; ok {
		return spot{m, rest, true, false}, nil
	}
	root, err := os.OpenRoot(it.Path)
	return spot{root, rest, true, true}, err
}

func (s *server) taken(name string) bool {
	d, err := s.root.Open(".")
	if err != nil {
		return true
	}
	defer d.Close()
	names, err := d.Readdirnames(-1)
	return err != nil || slices.ContainsFunc(names, func(n string) bool { return strings.EqualFold(n, name) })
}

func (s *server) addShare(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Path string `json:"path"`
	}
	if !readJSON(w, r, &req) {
		return
	}
	if err := s.shares.add(req.Path, s.taken); err != nil {
		fail(w, http.StatusBadRequest, sentence(err))
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *server) removeShare(w http.ResponseWriter, r *http.Request) {
	if err := s.shares.remove(r.URL.Query().Get("name")); err != nil {
		fail(w, http.StatusInternalServerError, "It is no longer shared, but that could not be saved for next time.")
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

type place struct {
	Name string `json:"name"`
	Path string `json:"path"`
	Dir  bool   `json:"dir"`
}

// computer lets the owner look for something to share. Browsers don't tell a
// page where a chosen folder is, so their own file picker can't do this.
func (s *server) computer(w http.ResponseWriter, r *http.Request) {
	p := r.URL.Query().Get("path")
	if p == "" {
		reply(w, http.StatusOK, map[string]any{"path": "", "items": places()})
		return
	}
	if !filepath.IsAbs(p) {
		fail(w, http.StatusBadRequest, "That folder could not be opened.")
		return
	}
	p = filepath.Clean(p)
	entries, err := os.ReadDir(p)
	if err != nil {
		fail(w, http.StatusBadRequest, "That folder could not be opened.")
		return
	}
	items := []place{}
	for _, e := range entries {
		if hidden(e.Name()) {
			continue
		}
		full, mode := filepath.Join(p, e.Name()), e.Type()
		if mode&fs.ModeSymlink != 0 {
			info, err := os.Stat(full)
			if err != nil {
				continue
			}
			mode = info.Mode()
		}
		if mode.IsDir() || isFile(mode) {
			items = append(items, place{e.Name(), full, mode.IsDir()})
		}
	}
	slices.SortStableFunc(items, func(a, b place) int {
		if a.Dir != b.Dir {
			if a.Dir {
				return -1
			}
			return 1
		}
		return strings.Compare(strings.ToLower(a.Name), strings.ToLower(b.Name))
	})
	parent := filepath.Dir(p)
	if parent == p {
		parent = ""
	}
	reply(w, http.StatusOK, map[string]any{"path": p, "parent": parent, "items": items, "canShare": !tooBroad(p)})
}

// places lists good starting points on this computer.
func places() []place {
	out := []place{}
	add := func(name, p string) {
		if info, err := os.Stat(p); err == nil && info.IsDir() {
			out = append(out, place{name, p, true})
		}
	}
	if runtime.GOOS == "android" { // its home folder holds only the app's own settings
		add("Phone storage", "/storage/emulated/0")
		cards, _ := filepath.Glob("/storage/*-*")
		for _, c := range cards {
			add("Memory card "+filepath.Base(c), c)
		}
		return out
	}
	if home, err := os.UserHomeDir(); err == nil {
		common := []string{"Desktop", "Documents", "Downloads", "Pictures", "Videos", "Movies", "Music"}
		for _, n := range common {
			add(n, filepath.Join(home, n))
		}
		for _, n := range common { // Windows often moves these into OneDrive
			add(n+" (OneDrive)", filepath.Join(home, "OneDrive", n))
		}
		add("Home folder", home)
	}
	switch runtime.GOOS {
	case "windows":
		for d := 'C'; d <= 'Z'; d++ {
			add("Drive "+string(d)+":", string(d)+`:\`)
		}
	case "darwin":
		add("Drives", "/Volumes")
	default:
		add("Drives", "/media")
		add("Computer", "/")
	}
	return out
}

func isFile(m fs.FileMode) bool {
	// Windows marks some ordinary cloud files as irregular.
	return m&(fs.ModeType&^fs.ModeIrregular) == 0
}

// hidden reports names that are never listed or served.
func hidden(name string) bool {
	if strings.HasPrefix(name, ".") {
		return true
	}
	switch strings.ToLower(name) {
	case "desktop.ini", "thumbs.db", "$recycle.bin", "system volume information":
		return true
	}
	return false
}

func numbered(name string, taken func(string) bool) string {
	ext := path.Ext(name)
	stem := strings.TrimSuffix(name, ext)
	out := name
	for i := 1; taken(out); i++ {
		out = stem + " (" + itoa(i) + ")" + ext
	}
	return out
}

func itoa(i int) string { return strconv.Itoa(i) }

func sentence(err error) string {
	s := err.Error()
	return strings.ToUpper(s[:1]) + s[1:] + "."
}
