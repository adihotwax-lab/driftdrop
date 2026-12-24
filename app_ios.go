package main

/*
#include <stdlib.h>

// The Swift side provides these. list returns JSON from malloc, or NULL.
// The others write to dest and return 1 when that worked.
typedef char *(*driftdrop_list)(const char *dir);
typedef int (*driftdrop_write)(const char *name, const char *dest);

static char *call_list(driftdrop_list f, const char *dir) { return f(dir); }
static int call_write(driftdrop_write f, const char *name, const char *dest) { return f(name, dest); }
*/
import "C"

import (
	"encoding/json"
	"errors"
	"flag"
	"os"
	"sync"
	"time"
	"unsafe"
)

// iOS apps can't start other programs, so there this one is linked into the app.
// It runs again with the same settings when the app returns to the front,
// because iOS closes the network connections of a suspended app.

var embedded struct {
	sync.Mutex
	stop  func()
	ended chan struct{}
}

func init() {
	runShell = func(_ *server, stop func(), done <-chan struct{}) {
		embedded.Lock()
		embedded.stop = stop
		embedded.Unlock()
		<-done
	}
}

//export DriftdropPhotos
func DriftdropPhotos(at, tmp *C.char, list C.driftdrop_list, export, thumb C.driftdrop_write) {
	write := func(f C.driftdrop_write) func(string, string) error {
		return func(name, dest string) error {
			n, d := C.CString(name), C.CString(dest)
			defer C.free(unsafe.Pointer(n))
			defer C.free(unsafe.Pointer(d))
			if C.call_write(f, n, d) != 1 {
				return errors.New("the photo library did not provide that file")
			}
			return nil
		}
	}
	mounts[C.GoString(at)] = newLibrary(C.GoString(tmp), func(dir string) ([]libraryItem, error) {
		d := C.CString(dir)
		defer C.free(unsafe.Pointer(d))
		out := C.call_list(list, d)
		if out == nil {
			return nil, errors.New("the photo library is not available")
		}
		defer C.free(unsafe.Pointer(out))
		var items []libraryItem
		err := json.Unmarshal([]byte(C.GoString(out)), &items)
		return items, err
	}, write(export), write(thumb))
}

// DriftdropStart takes {"args":["--port","8080"],"env":{"NAME":"value"}}.
//
//export DriftdropStart
func DriftdropStart(options *C.char) {
	var o struct {
		Args []string
		Env  map[string]string
	}
	if err := json.Unmarshal([]byte(C.GoString(options)), &o); err != nil {
		showError(err.Error())
		return
	}
	DriftdropStop()
	for k, v := range o.Env {
		os.Setenv(k, v)
	}
	os.Args = append([]string{"driftdrop"}, o.Args...)
	flag.CommandLine = flag.NewFlagSet("driftdrop", flag.ContinueOnError)
	ended := make(chan struct{})
	embedded.Lock()
	embedded.ended = ended
	embedded.Unlock()
	go func() {
		defer close(ended)
		if err := run(); err != nil {
			showError(err.Error())
		}
	}()
}

//export DriftdropStop
func DriftdropStop() {
	for range 50 {
		embedded.Lock()
		stop, ended := embedded.stop, embedded.ended
		embedded.Unlock()
		if ended == nil {
			return
		}
		if stop != nil { // otherwise it is still starting
			stop()
		}
		select {
		case <-ended:
			embedded.Lock()
			embedded.stop, embedded.ended = nil, nil
			embedded.Unlock()
			return
		case <-time.After(100 * time.Millisecond):
		}
	}
}
