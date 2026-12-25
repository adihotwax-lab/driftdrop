package main

import (
	"bytes"
	"context"
	"io"
	"math/rand"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestCopyWide(t *testing.T) {
	file := make([]byte, 50<<20+123)
	rand.New(rand.NewSource(1)).Read(file)
	modified := time.Now().Add(-time.Hour)
	var calls atomic.Int32
	var changeAfter, cutEvery int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := calls.Add(1)
		at := modified
		if changeAfter > 0 && n > changeAfter {
			at = time.Now()
		}
		if cutEvery > 0 && n > 1 && n%cutEvery == 0 {
			w = &cutWriter{ResponseWriter: w, left: 1 << 20}
		}
		http.ServeContent(w, r, "", at, bytes.NewReader(file))
	}))
	defer srv.Close()
	get := func(ctx context.Context, byteRange string) (*http.Response, error) {
		req, _ := http.NewRequestWithContext(ctx, "GET", srv.URL, nil)
		if byteRange != "" {
			req.Header.Set("Range", byteRange)
		}
		return srv.Client().Do(req)
	}
	copyRange := func(byteRange string) ([]byte, error) {
		calls.Store(0)
		res, err := get(t.Context(), byteRange)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		var out bytes.Buffer
		err = copyWide(t.Context(), &out, res, get)
		return out.Bytes(), err
	}

	if got, err := copyRange(""); err != nil || !bytes.Equal(got, file) {
		t.Fatalf("whole file: %d bytes, %v", len(got), err)
	}
	if calls.Load() < 10 {
		t.Errorf("a large file came in %d requests", calls.Load())
	}
	if got, err := copyRange("bytes=7000001-"); err != nil || !bytes.Equal(got, file[7000001:]) {
		t.Fatalf("rest of the file: %d bytes, %v", len(got), err)
	}
	if got, err := copyRange("bytes=5-1000"); err != nil || !bytes.Equal(got, file[5:1001]) || calls.Load() != 1 {
		t.Fatalf("small range: %d bytes in %d requests, %v", len(got), calls.Load(), err)
	}
	cutEvery = 3
	if got, err := copyRange(""); err != nil || !bytes.Equal(got, file) {
		t.Fatalf("with dropped connections: %d bytes, %v", len(got), err)
	}
	cutEvery, changeAfter = 0, 5
	if got, err := copyRange(""); err == nil || !strings.Contains(err.Error(), "changed") || !bytes.HasPrefix(file, got) {
		t.Fatalf("a file that changes on the way: %d bytes, %v", len(got), err)
	}
}

// cutWriter drops the connection part way through.
type cutWriter struct {
	http.ResponseWriter
	left int
}

func (c *cutWriter) Write(b []byte) (int, error) {
	if c.left -= len(b); c.left < 0 {
		panic(http.ErrAbortHandler)
	}
	return c.ResponseWriter.Write(b)
}

var _ io.Writer = (*cutWriter)(nil)
