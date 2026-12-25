package main

import (
	"archive/zip"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"mime"
	"net/http"
	"os"
	"path"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

type entry struct {
	Name     string    `json:"name"`
	Dir      bool      `json:"dir"`
	Size     int64     `json:"size"`
	Modified time.Time `json:"modified"`
	View     string    `json:"view,omitempty"` // image, video, audio or page
	Thumb    bool      `json:"thumb,omitempty"`
	Shared   bool      `json:"shared,omitempty"` // shared in place by the owner
	Key      string    `json:"key,omitempty"`    // for the device that owns it
	Missing  bool      `json:"missing,omitempty"`
}

// Types a browser can show safely. HTML and SVG are left out, so a shared file
// can never act as part of the app. Browsers keep PDFs apart from the page.
var viewable = map[string]string{
	".jpg": "image/jpeg", ".jpeg": "image/jpeg", ".png": "image/png", ".gif": "image/gif",
	".webp": "image/webp", ".avif": "image/avif", ".heic": "image/heic",
	".mp4": "video/mp4", ".m4v": "video/mp4", ".mov": "video/quicktime", ".webm": "video/webm",
	".mp3": "audio/mpeg", ".m4a": "audio/mp4", ".wav": "audio/wav", ".ogg": "audio/ogg",
	".txt": "text/plain; charset=utf-8", ".pdf": "application/pdf",
}

func viewKind(name string) string {
	kind, _, _ := strings.Cut(viewable[strings.ToLower(path.Ext(name))], "/")
	if kind == "text" || kind == "application" {
		return "page"
	}
	return kind
}

var errBadPath = errors.New("that path is not available")

// cleanPath checks a slash-separated path sent by a device. Hidden files stay
// private, and os.Root stops anything that would leave the shared folder.
func cleanPath(p string) (string, error) {
	if p == "" {
		return ".", nil
	}
	if !fs.ValidPath(p) || p == "." || strings.ContainsAny(p, "\\\x00") {
		return "", errBadPath
	}
	for part := range strings.SplitSeq(p, "/") {
		if hidden(part) {
			return "", errBadPath
		}
	}
	return p, nil
}

// safeName turns a device's file name into one that every system accepts.
func safeName(name string) string {
	name = strings.ToValidUTF8(name, "_")
	if i := strings.LastIndexAny(name, `/\`); i >= 0 {
		name = name[i+1:]
	}
	name = strings.Map(func(r rune) rune {
		if unicode.IsControl(r) || unicode.Is(unicode.Bidi_Control, r) {
			return -1
		}
		if strings.ContainsRune(`<>:"|?*`, r) {
			return '_'
		}
		return r
	}, name)
	name = strings.TrimLeft(strings.TrimRight(name, ". "), " ")
	if hidden(name) {
		name = "_" + name
	}
	if name == "" {
		name = "file"
	}
	stem, _, _ := strings.Cut(name, ".")
	switch s := strings.ToUpper(strings.TrimSpace(stem)); {
	case s == "CON", s == "PRN", s == "AUX", s == "NUL",
		len(s) == 4 && (strings.HasPrefix(s, "COM") || strings.HasPrefix(s, "LPT")) && s[3] >= '0' && s[3] <= '9':
		name = "_" + name
	}
	const limit = 200 // leaves room for " (12)" under the usual 255-byte limit
	if len(name) > limit {
		ext := path.Ext(name)
		if len(ext) > 20 {
			ext = ""
		}
		cut := limit - len(ext)
		for !utf8.RuneStart(name[cut]) {
			cut--
		}
		name = name[:cut] + ext
	}
	return name
}

// reserveName creates an empty file called name, or "name (1)" and so on, so
// that nothing already in the folder is ever overwritten.
func reserveName(root *os.Root, dir, name string, taken func(string) bool) (string, error) {
	ext := path.Ext(name)
	stem := strings.TrimSuffix(name, ext)
	for i := range 10000 {
		n := name
		if i > 0 {
			n = fmt.Sprintf("%s (%d)%s", stem, i, ext)
		}
		if dir == "." && taken(n) {
			continue
		}
		f, err := root.OpenFile(path.Join(dir, n), os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o644)
		if err == nil {
			return n, f.Close()
		}
		if !errors.Is(err, fs.ErrExist) {
			return "", err
		}
	}
	return "", errors.New("too many files with that name")
}

func (s *server) listFiles(w http.ResponseWriter, r *http.Request) {
	at, err := s.resolve(r.URL.Query().Get("path"))
	if err != nil {
		fileError(w, err)
		return
	}
	defer at.close()
	top := at.rel == "." && !at.shared
	items, err := fs.ReadDir(at.root.FS(), at.rel)
	if err != nil {
		fileError(w, err)
		return
	}
	_, previews := at.root.(thumber)
	describe := func(name string, info fs.FileInfo) entry {
		e := entry{Name: name, Dir: info.IsDir(), Modified: info.ModTime().UTC()}
		if !e.Dir {
			e.Size, e.View, e.Thumb = info.Size(), viewKind(name), previews || hasThumb(name)
		}
		return e
	}
	out := []entry{}
	for _, it := range items {
		if hidden(it.Name()) {
			continue
		}
		if _, clash := s.shares.find(it.Name()); top && clash {
			continue
		}
		// Stat follows links; links that leave the folder fail and are skipped.
		info, err := at.root.Stat(path.Join(at.rel, it.Name()))
		if err != nil || !(info.IsDir() || isFile(info.Mode())) {
			continue
		}
		out = append(out, describe(it.Name(), info))
	}
	if top {
		s.devices.note(computerID, viewerOf(r).id, "browse", "")
		for _, it := range s.shares.list() {
			info, err := statShare(it.Path)
			if err == nil && info.IsDir() == it.Dir {
				e := describe(it.Name, info)
				e.Shared = true
				out = append(out, e)
			} else if viewerOf(r).host { // so that the owner can remove it
				out = append(out, entry{Name: it.Name, Dir: it.Dir, Shared: true, Missing: true})
			}
		}
	}
	sortEntries(out)
	reply(w, http.StatusOK, map[string]any{"files": out, "canAdd": !at.shared && !s.cfg.ReadOnly})
}

// sortEntries puts folders first, then the newest files.
func sortEntries(out []entry) {
	slices.SortFunc(out, func(a, b entry) int {
		if a.Dir != b.Dir {
			if a.Dir {
				return -1
			}
			return 1
		}
		if c := b.Modified.Compare(a.Modified); c != 0 && !a.Dir {
			return c
		}
		return strings.Compare(strings.ToLower(a.Name), strings.ToLower(b.Name))
	})
}

func (s *server) getFile(w http.ResponseWriter, r *http.Request) {
	p := r.URL.Query().Get("path")
	at, err := s.resolve(p)
	if err != nil {
		fileError(w, err)
		return
	}
	defer at.close()
	info, err := at.root.Stat(at.rel)
	if err != nil {
		fileError(w, err)
		return
	}
	if !isFile(info.Mode()) {
		fail(w, http.StatusBadRequest, "that is not a file")
		return
	}
	f, err := at.root.Open(at.rel)
	if err != nil {
		fileError(w, err)
		return
	}
	defer f.Close()

	s.noteFile(r, computerID, p)
	serveContent(w, r, path.Base(p), info.ModTime(), f)
}

func (s *server) noteFile(r *http.Request, owner, p string) {
	kind := "download"
	if r.URL.Query().Get("view") == "1" {
		kind = "view"
	}
	s.devices.note(owner, viewerOf(r).id, kind, p)
}

// serveContent sends a file from any device, in the ranges the browser asks for.
func serveContent(w http.ResponseWriter, r *http.Request, name string, modified time.Time, src io.ReadSeeker) {
	fileHeaders(w, r, name)
	http.ServeContent(w, r, "", modified, src)
}

// fileHeaders decides from the name alone how a browser treats a file.
func fileHeaders(w http.ResponseWriter, r *http.Request, name string) {
	kind, disposition := "application/octet-stream", "attachment"
	if t, ok := viewable[strings.ToLower(path.Ext(name))]; ok {
		kind = t
		if r.URL.Query().Get("view") == "1" {
			disposition = "inline"
		}
	}
	h := w.Header()
	h.Set("Content-Type", kind)
	h.Set("Content-Disposition", mime.FormatMediaType(disposition, map[string]string{"filename": name}))
	if r.URL.Query().Get("piece") != "1" { // the page keeps pieces itself
		h.Set("Cache-Control", "private, no-cache")
	}
	if kind == "application/pdf" {
		// The app's own policy would stop the browser's PDF viewer.
		h.Set("Content-Security-Policy", "frame-ancestors 'none'")
	}
}

// getZip streams a folder as one zip, without storing it first. The top level
// includes everything shared in place.
func (s *server) getZip(w http.ResponseWriter, r *http.Request) {
	p := r.URL.Query().Get("path")
	at, err := s.resolve(p)
	if err != nil {
		fileError(w, err)
		return
	}
	defer at.close()
	if info, err := at.root.Stat(at.rel); err != nil {
		fileError(w, err)
		return
	} else if !info.IsDir() {
		fail(w, http.StatusBadRequest, "that is not a folder")
		return
	}
	s.devices.note(computerID, viewerOf(r).id, "zip", p)
	zipHeaders(w, p)
	z := zip.NewWriter(w)
	skip := func(string) bool { return false }
	if p == "" {
		skip = func(n string) bool { _, clash := s.shares.find(n); return clash }
	}
	err = addToZip(z, at, "", skip)
	if p == "" {
		for _, it := range s.shares.list() {
			if err != nil {
				break
			}
			if _, gone := statShare(it.Path); gone != nil {
				continue // an unplugged drive should not spoil the rest
			}
			var sub spot
			if sub, err = s.resolve(it.Name); err == nil {
				err = addToZip(z, sub, it.Name, func(string) bool { return false })
				sub.close()
			}
		}
	}
	if err == nil {
		err = z.Close()
	}
	if err != nil {
		// Too late for an error page. Break the download, so that the device
		// does not keep a zip with files missing.
		panic(http.ErrAbortHandler)
	}
}

func zipHeaders(w http.ResponseWriter, p string) {
	name := "Driftdrop"
	if p != "" {
		name = path.Base(p)
	}
	w.Header().Set("Content-Type", "application/zip")
	w.Header().Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": name + ".zip"}))
}

// addToZip adds a folder's contents, or one file, under the name prefix.
// skip leaves out names at the folder's own top level.
func addToZip(z *zip.Writer, at spot, prefix string, skip func(string) bool) error {
	return fs.WalkDir(at.root.FS(), at.rel, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel := prefix
		if p != at.rel {
			inner := p
			if at.rel != "." {
				inner = strings.TrimPrefix(p, at.rel+"/")
			}
			if hidden(d.Name()) || skip(inner) {
				if d.IsDir() {
					return fs.SkipDir
				}
				return nil
			}
			rel = path.Join(prefix, inner)
		}
		if d.IsDir() || !isFile(d.Type()) {
			return nil
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		// Stored, not compressed: photos and videos would not shrink anyway.
		out, err := z.CreateHeader(&zip.FileHeader{Name: rel, Method: zip.Store, Modified: info.ModTime()})
		if err != nil {
			return err
		}
		f, err := at.root.Open(p)
		if err != nil {
			return err
		}
		defer f.Close()
		_, err = io.Copy(out, f)
		return err
	})
}

func (s *server) deleteFile(w http.ResponseWriter, r *http.Request) {
	if !s.cfg.AllowDelete {
		fail(w, http.StatusForbidden, "deleting is turned off")
		return
	}
	at, err := s.resolve(r.URL.Query().Get("path"))
	if err != nil {
		fileError(w, err)
		return
	}
	defer at.close()
	if at.shared || at.rel == "." {
		fail(w, http.StatusForbidden, "that can only be changed on the sharing computer")
		return
	}
	p := at.rel
	info, err := s.root.Lstat(p)
	if err != nil {
		fileError(w, err)
		return
	}
	if info.IsDir() {
		fail(w, http.StatusBadRequest, "folders can only be deleted on the sharing computer")
		return
	}
	if err := s.root.Remove(p); err != nil {
		fileError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func fileError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, errBadPath):
		fail(w, http.StatusBadRequest, err.Error())
	case errors.Is(err, fs.ErrNotExist):
		fail(w, http.StatusNotFound, "that file or folder is no longer there")
	case errors.Is(err, fs.ErrPermission):
		fail(w, http.StatusForbidden, "the sharing computer does not allow access to that")
	default:
		fail(w, http.StatusInternalServerError, "the sharing computer could not read or write that file")
	}
}
