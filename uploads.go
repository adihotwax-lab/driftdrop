package main

import (
	"crypto/rand"
	"errors"
	"io"
	"net/http"
	"os"
	"path"
	"strconv"
	"sync"
	"time"
)

const (
	// Cloudflare refuses request bodies over 100 MB on its free plan, and small
	// pieces lose less when a phone drops off the network.
	chunkSize    = 8 << 20
	uploadDir    = ".driftdrop-uploads"
	uploadIdle   = 24 * time.Hour
	maxUploads   = 500
	stallTimeout = 20 * time.Second
)

// upload is one file arriving in pieces. A device that loses its connection
// asks for the offset and carries on from there.
type upload struct {
	mu     sync.Mutex
	dir    string
	name   string
	part   string
	size   int64
	offset int64
	done   bool
	gone   bool

	used time.Time // guarded by uploads.mu
}

type uploads struct {
	root  *os.Root
	taken func(string) bool // names used by items shared in place
	dir   string            // this run's own folder for unfinished files

	mu  sync.Mutex
	all map[string]*upload
}

func newUploads(root *os.Root, taken func(string) bool) *uploads {
	// Clear what a crashed run left behind, but not another running copy's files.
	if d, err := root.Open(uploadDir); err == nil {
		items, _ := d.ReadDir(-1)
		d.Close()
		for _, it := range items {
			if info, err := it.Info(); err == nil && time.Since(info.ModTime()) > uploadIdle {
				root.RemoveAll(path.Join(uploadDir, it.Name()))
			}
		}
	}
	return &uploads{root: root, taken: taken, dir: path.Join(uploadDir, rand.Text()), all: map[string]*upload{}}
}

func (u *uploads) close() {
	u.root.RemoveAll(u.dir)
	u.root.Remove(uploadDir) // fails, as it should, while another copy uses it
}

func (u *uploads) add(up *upload) (string, bool) {
	u.mu.Lock()
	defer u.mu.Unlock()
	for id, old := range u.all {
		if time.Since(old.used) > uploadIdle && old.mu.TryLock() {
			if !old.done {
				old.gone = true
				u.root.Remove(old.part)
			}
			old.mu.Unlock()
			delete(u.all, id)
		}
	}
	active := 0
	for _, o := range u.all {
		if o.mu.TryLock() {
			if !o.done {
				active++
			}
			o.mu.Unlock()
		} else {
			active++
		}
	}
	if active >= maxUploads {
		return "", false
	}
	id := rand.Text()
	up.used = time.Now()
	up.part = path.Join(u.dir, id)
	u.all[id] = up
	return id, true
}

func (u *uploads) get(id string) *upload {
	u.mu.Lock()
	defer u.mu.Unlock()
	up := u.all[id]
	if up != nil {
		up.used = time.Now()
	}
	return up
}

func (u *uploads) drop(id string) {
	u.mu.Lock()
	delete(u.all, id)
	u.mu.Unlock()
}

// finish moves a complete file into the shared folder. Call with up.mu held.
func (u *uploads) finish(up *upload) error {
	name, err := reserveName(u.root, up.dir, up.name, u.taken)
	if err != nil {
		return err
	}
	if err := u.root.Rename(up.part, path.Join(up.dir, name)); err != nil {
		u.root.Remove(path.Join(up.dir, name))
		return err
	}
	up.name, up.done = name, true
	return nil
}

func (up *upload) state() map[string]any {
	return map[string]any{"offset": up.offset, "size": up.size, "done": up.done, "name": up.name}
}

func (s *server) createUpload(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Path string `json:"path"`
		Name string `json:"name"`
		Size int64  `json:"size"`
	}
	if !readJSON(w, r, &req) {
		return
	}
	at, err := s.resolve(req.Path)
	if err != nil {
		fileError(w, err)
		return
	}
	defer at.close()
	if at.shared {
		fail(w, http.StatusForbidden, "files can't be added to that folder from here")
		return
	}
	if req.Size < 0 {
		fail(w, http.StatusBadRequest, "that request could not be read")
		return
	}
	dir := at.rel
	if info, err := s.root.Stat(dir); err != nil {
		fileError(w, err)
		return
	} else if !info.IsDir() {
		fail(w, http.StatusBadRequest, "that is not a folder")
		return
	}
	up := &upload{dir: dir, name: safeName(req.Name), size: req.Size}
	up.mu.Lock()
	defer up.mu.Unlock()
	id, ok := s.uploads.add(up)
	if !ok {
		fail(w, http.StatusTooManyRequests, "too many uploads at once")
		return
	}
	err = s.root.MkdirAll(s.uploads.dir, 0o700)
	if err == nil {
		var f *os.File
		if f, err = s.root.OpenFile(up.part, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o644); err == nil {
			err = f.Close()
		}
	}
	if err == nil && up.size == 0 {
		err = s.uploads.finish(up)
	}
	if err != nil {
		s.root.Remove(up.part)
		s.uploads.drop(id)
		fileError(w, err)
		return
	}
	st := up.state()
	st["id"], st["chunk"] = id, chunkSize
	reply(w, http.StatusCreated, st)
}

// lockUpload finds an upload and locks it, or answers the request itself.
func (s *server) lockUpload(w http.ResponseWriter, r *http.Request) *upload {
	up := s.uploads.get(r.PathValue("id"))
	if up == nil {
		fail(w, http.StatusNotFound, "that upload has expired")
		return nil
	}
	if !up.mu.TryLock() {
		// An earlier piece is still timing out. The device tries again shortly.
		fail(w, http.StatusLocked, "that upload is busy")
		return nil
	}
	if up.gone {
		up.mu.Unlock()
		fail(w, http.StatusNotFound, "that upload has expired")
		return nil
	}
	return up
}

func (s *server) uploadStatus(w http.ResponseWriter, r *http.Request) {
	if up := s.lockUpload(w, r); up != nil {
		defer up.mu.Unlock()
		reply(w, http.StatusOK, up.state())
	}
}

func (s *server) cancelUpload(w http.ResponseWriter, r *http.Request) {
	if up := s.lockUpload(w, r); up != nil {
		defer up.mu.Unlock()
		if !up.done {
			up.gone = true
			s.root.Remove(up.part)
		}
		s.uploads.drop(r.PathValue("id"))
		w.WriteHeader(http.StatusNoContent)
	}
}

func (s *server) uploadChunk(w http.ResponseWriter, r *http.Request) {
	up := s.lockUpload(w, r)
	if up == nil {
		return
	}
	defer up.mu.Unlock()
	offset, err := strconv.ParseInt(r.URL.Query().Get("offset"), 10, 64)
	if err != nil || offset != up.offset || up.done {
		reply(w, http.StatusConflict, up.state())
		return
	}
	limit := min(up.size-up.offset, chunkSize)
	if r.ContentLength > limit {
		fail(w, http.StatusRequestEntityTooLarge, "that piece is too large")
		return
	}
	f, err := s.root.OpenFile(up.part, os.O_WRONLY, 0)
	if err != nil {
		fileError(w, err)
		return
	}
	// A failed write may have left bytes past the offset; this overwrites them.
	dst := io.NewOffsetWriter(f, up.offset)
	src := &stallReader{r: http.MaxBytesReader(w, r.Body, limit), c: http.NewResponseController(w)}
	n, copyErr := io.Copy(dst, src)
	src.c.SetReadDeadline(time.Time{})
	if err := f.Close(); err != nil {
		fail(w, http.StatusInsufficientStorage, "the sharing computer could not save the file")
		return
	}
	up.offset += n
	if copyErr != nil {
		if src.err == nil || errors.Is(src.err, io.EOF) {
			fail(w, http.StatusInsufficientStorage, "the sharing computer could not save the file; its disk may be full")
		} else {
			fail(w, http.StatusBadRequest, "the connection was interrupted")
		}
		return
	}
	if up.offset == up.size {
		if err := s.uploads.finish(up); err != nil {
			fileError(w, err)
			return
		}
	}
	reply(w, http.StatusOK, up.state())
}

// stallReader gives up when a device goes quiet, however long the whole piece
// takes on a slow link.
type stallReader struct {
	r   io.Reader
	c   *http.ResponseController
	err error
}

func (s *stallReader) Read(p []byte) (int, error) {
	s.c.SetReadDeadline(time.Now().Add(stallTimeout))
	n, err := s.r.Read(p)
	if err != nil {
		s.err = err
	}
	return n, err
}
