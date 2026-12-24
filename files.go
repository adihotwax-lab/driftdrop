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
	View     bool      `json:"view"`
}

// Types a browser can show without running anything. HTML, SVG and PDF are left
// out, so a shared file can never act as part of the app.
var viewable = map[string]string{
	".jpg": "image/jpeg", ".jpeg": "image/jpeg", ".png": "image/png", ".gif": "image/gif",
	".webp": "image/webp", ".avif": "image/avif", ".heic": "image/heic",
	".mp4": "video/mp4", ".m4v": "video/mp4", ".mov": "video/quicktime", ".webm": "video/webm",
	".mp3": "audio/mpeg", ".m4a": "audio/mp4", ".wav": "audio/wav", ".ogg": "audio/ogg",
	".txt": "text/plain; charset=utf-8",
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
		if strings.HasPrefix(part, ".") {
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
	if strings.HasPrefix(name, ".") {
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
func reserveName(root *os.Root, dir, name string) (string, error) {
	ext := path.Ext(name)
	stem := strings.TrimSuffix(name, ext)
	for i := range 10000 {
		n := name
		if i > 0 {
			n = fmt.Sprintf("%s (%d)%s", stem, i, ext)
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
	dir, err := cleanPath(r.URL.Query().Get("path"))
	if err != nil {
		fail(w, http.StatusBadRequest, err.Error())
		return
	}
	items, err := fs.ReadDir(s.root.FS(), dir)
	if err != nil {
		fileError(w, err)
		return
	}
	out := []entry{}
	for _, it := range items {
		if strings.HasPrefix(it.Name(), ".") {
			continue
		}
		// Stat follows links; links that leave the folder fail and are skipped.
		info, err := s.root.Stat(path.Join(dir, it.Name()))
		if err != nil || !(info.IsDir() || info.Mode().IsRegular()) {
			continue
		}
		e := entry{Name: it.Name(), Dir: info.IsDir(), Modified: info.ModTime().UTC()}
		if !e.Dir {
			e.Size = info.Size()
			_, e.View = viewable[strings.ToLower(path.Ext(e.Name))]
		}
		out = append(out, e)
	}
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
	reply(w, http.StatusOK, map[string]any{"files": out})
}

func (s *server) getFile(w http.ResponseWriter, r *http.Request) {
	p, err := cleanPath(r.URL.Query().Get("path"))
	if err != nil {
		fail(w, http.StatusBadRequest, err.Error())
		return
	}
	info, err := s.root.Stat(p)
	if err != nil {
		fileError(w, err)
		return
	}
	if !info.Mode().IsRegular() {
		fail(w, http.StatusBadRequest, "that is not a file")
		return
	}
	f, err := s.root.Open(p)
	if err != nil {
		fileError(w, err)
		return
	}
	defer f.Close()

	name := path.Base(p)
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
	h.Set("Cache-Control", "private, no-cache")
	http.ServeContent(w, r, "", info.ModTime(), f)
}

// getZip streams a folder as one zip, without storing it first.
func (s *server) getZip(w http.ResponseWriter, r *http.Request) {
	dir, err := cleanPath(r.URL.Query().Get("path"))
	if err != nil {
		fail(w, http.StatusBadRequest, err.Error())
		return
	}
	if info, err := s.root.Stat(dir); err != nil {
		fileError(w, err)
		return
	} else if !info.IsDir() {
		fail(w, http.StatusBadRequest, "that is not a folder")
		return
	}
	name := "Driftdrop"
	if dir != "." {
		name = path.Base(dir)
	}
	w.Header().Set("Content-Type", "application/zip")
	w.Header().Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": name + ".zip"}))
	z := zip.NewWriter(w)
	err = fs.WalkDir(s.root.FS(), dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if p == dir {
			return nil
		}
		if strings.HasPrefix(d.Name(), ".") {
			if d.IsDir() {
				return fs.SkipDir
			}
			return nil
		}
		if !d.Type().IsRegular() {
			return nil
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		rel := p
		if dir != "." {
			rel = strings.TrimPrefix(p, dir+"/")
		}
		// Stored, not compressed: photos and videos would not shrink anyway.
		out, err := z.CreateHeader(&zip.FileHeader{Name: rel, Method: zip.Store, Modified: info.ModTime()})
		if err != nil {
			return err
		}
		f, err := s.root.Open(p)
		if err != nil {
			return err
		}
		defer f.Close()
		_, err = io.Copy(out, f)
		return err
	})
	if err == nil {
		err = z.Close()
	}
	if err != nil {
		// Too late for an error page. Break the download, so that the device
		// does not keep a zip with files missing.
		panic(http.ErrAbortHandler)
	}
}

func (s *server) deleteFile(w http.ResponseWriter, r *http.Request) {
	if !s.cfg.AllowDelete {
		fail(w, http.StatusForbidden, "deleting is turned off")
		return
	}
	p, err := cleanPath(r.URL.Query().Get("path"))
	if err != nil || p == "." {
		fail(w, http.StatusBadRequest, errBadPath.Error())
		return
	}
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
	case errors.Is(err, fs.ErrNotExist):
		fail(w, http.StatusNotFound, "that file or folder is no longer there")
	case errors.Is(err, fs.ErrPermission):
		fail(w, http.StatusForbidden, "the sharing computer does not allow access to that")
	default:
		fail(w, http.StatusInternalServerError, "the sharing computer could not read or write that file")
	}
}
