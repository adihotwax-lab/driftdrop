package main

import (
	"errors"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"sync"
	"time"
)

// library shares files that a phone keeps out of reach of ordinary programs,
// such as its photos. The app around this program lists them, and writes one out
// to a temporary file when somebody opens it.
type library struct {
	list   func(dir string) ([]libraryItem, error)
	export func(name, dest string) error // writes the whole file
	thumb  func(name, dest string) error // writes a small square JPEG
	tmp    string

	mu      sync.Mutex
	dirs    map[string]libraryDir
	exports map[string]*libraryExport
}

type libraryItem struct {
	Name     string    `json:"name"`
	Dir      bool      `json:"dir"`
	Size     int64     `json:"size"` // about right; the exact size is known once it is opened
	Modified time.Time `json:"modified"`
}

type libraryDir struct {
	items []libraryItem
	read  time.Time
}

type libraryExport struct {
	done chan struct{}
	path string
	size int64
	err  error
	used time.Time
}

const (
	libraryFresh  = 20 * time.Second
	keepExports   = 20      // opening a video asks for it in many pieces
	keepExportsMB = 2 << 10 // but the phone's storage is limited
)

func newLibrary(tmp string, list func(string) ([]libraryItem, error), export, thumb func(string, string) error) *library {
	os.RemoveAll(tmp) // left over from an earlier run
	os.MkdirAll(tmp, 0o700)
	return &library{list: list, export: export, thumb: thumb, tmp: tmp, dirs: map[string]libraryDir{}, exports: map[string]*libraryExport{}}
}

func (l *library) Close() error { return nil }
func (l *library) FS() fs.FS    { return libraryFS{l} }

func (l *library) read(dir string) ([]libraryItem, error) {
	l.mu.Lock()
	d, ok := l.dirs[dir]
	l.mu.Unlock()
	if ok && time.Since(d.read) < libraryFresh {
		return d.items, nil
	}
	items, err := l.list(dir)
	if err != nil {
		return nil, err
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if len(l.dirs) > 200 {
		clear(l.dirs)
	}
	l.dirs[dir] = libraryDir{items, time.Now()}
	return items, nil
}

func (l *library) find(name string) (libraryItem, error) {
	if !fs.ValidPath(name) {
		return libraryItem{}, fs.ErrInvalid
	}
	if name == "." {
		return libraryItem{Name: ".", Dir: true}, nil
	}
	items, err := l.read(path.Dir(name))
	if err != nil {
		return libraryItem{}, err
	}
	for _, it := range items {
		if it.Name == path.Base(name) {
			return it, nil
		}
	}
	return libraryItem{}, fs.ErrNotExist
}

func (l *library) Stat(name string) (fs.FileInfo, error) {
	it, err := l.find(name)
	if err != nil {
		return nil, &fs.PathError{Op: "stat", Path: name, Err: err}
	}
	return libraryInfo{it}, nil
}

// Open writes the file out, unless a recent copy is still there.
func (l *library) Open(name string) (*os.File, error) {
	it, err := l.find(name)
	if err == nil && it.Dir {
		err = fs.ErrInvalid
	}
	if err != nil {
		return nil, &fs.PathError{Op: "open", Path: name, Err: err}
	}
	key := name + "\x00" + it.Modified.String()
	l.mu.Lock()
	e := l.exports[key]
	if e == nil {
		e = &libraryExport{done: make(chan struct{})}
		l.exports[key] = e
		go l.write(key, name, e)
	}
	e.used = time.Now()
	l.mu.Unlock()
	<-e.done
	if e.err != nil {
		return nil, e.err
	}
	return os.Open(e.path)
}

func (l *library) write(key, name string, e *libraryExport) {
	defer close(e.done)
	var size int64
	e.err = func() error {
		f, err := os.CreateTemp(l.tmp, "*"+path.Ext(name))
		if err != nil {
			return err
		}
		f.Close()
		e.path = f.Name()
		if err := l.export(name, e.path); err != nil {
			return err
		}
		info, err := os.Stat(e.path)
		if err != nil {
			return err
		}
		size = info.Size()
		return nil
	}()
	l.mu.Lock()
	defer l.mu.Unlock()
	if e.err != nil {
		delete(l.exports, key) // so that the next try starts over
		os.Remove(e.path)
		return
	}
	e.size = max(size, 1) // zero means that it is still being written
	l.prune(key)
}

// prune forgets the copies used longest ago. A download still reading one keeps
// it until it ends. Called with the lock held.
func (l *library) prune(keep string) {
	for {
		var total int64
		oldest := ""
		for k, e := range l.exports {
			total += e.size
			if k != keep && e.size > 0 && (oldest == "" || e.used.Before(l.exports[oldest].used)) {
				oldest = k
			}
		}
		if oldest == "" || len(l.exports) <= keepExports && total <= keepExportsMB<<20 {
			return
		}
		os.Remove(l.exports[oldest].path)
		delete(l.exports, oldest)
	}
}

func (l *library) Thumb(name string) ([]byte, error) {
	if it, err := l.find(name); err != nil || it.Dir {
		return nil, errors.Join(err, fs.ErrNotExist)
	}
	dir, err := os.MkdirTemp(l.tmp, "thumb")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(dir)
	dest := filepath.Join(dir, "t.jpg")
	if err := l.thumb(name, dest); err != nil {
		return nil, err
	}
	return os.ReadFile(dest)
}

// libraryFS lets the usual tools list and walk a library.
type libraryFS struct{ l *library }

func (f libraryFS) Open(name string) (fs.File, error)     { return f.l.Open(name) }
func (f libraryFS) Stat(name string) (fs.FileInfo, error) { return f.l.Stat(name) }
func (f libraryFS) ReadDir(name string) ([]fs.DirEntry, error) {
	if it, err := f.l.find(name); err != nil || !it.Dir {
		return nil, &fs.PathError{Op: "readdir", Path: name, Err: fs.ErrNotExist}
	}
	items, err := f.l.read(name)
	if err != nil {
		return nil, err
	}
	out := make([]fs.DirEntry, len(items))
	for i, it := range items {
		out[i] = fs.FileInfoToDirEntry(libraryInfo{it})
	}
	return out, nil
}

type libraryInfo struct{ it libraryItem }

func (i libraryInfo) Name() string       { return i.it.Name }
func (i libraryInfo) Size() int64        { return i.it.Size }
func (i libraryInfo) ModTime() time.Time { return i.it.Modified }
func (i libraryInfo) IsDir() bool        { return i.it.Dir }
func (i libraryInfo) Sys() any           { return nil }
func (i libraryInfo) Mode() fs.FileMode {
	if i.it.Dir {
		return fs.ModeDir | 0o500
	}
	return 0o400
}
