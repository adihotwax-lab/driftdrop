package main

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
)

// On weak Wi-Fi every lost packet slows a connection down, so one connection
// can stay far below what the network carries. Large files from other installs
// are therefore fetched over several, and put back in order here.
const (
	wideFrom  = 16 << 20
	widePiece = 4 << 20
	wideLanes = 4
	wideTries = 4
)

// span reads which bytes of the file a response holds.
func span(res *http.Response) (start, length int64, ok bool) {
	length = res.ContentLength
	if res.StatusCode == http.StatusOK {
		return 0, length, length > 0 && res.Header.Get("Accept-Ranges") == "bytes"
	}
	var end int64
	if n, _ := fmt.Sscanf(res.Header.Get("Content-Range"), "bytes %d-%d/", &start, &end); n != 2 {
		return 0, 0, false
	}
	return start, length, start >= 0 && end-start+1 == length
}

// copyWide writes the body of res to w. The first piece comes from res itself,
// and get fetches the others.
func copyWide(ctx context.Context, w io.Writer, res *http.Response, get func(ctx context.Context, byteRange string) (*http.Response, error)) error {
	start, length, ok := span(res)
	version := res.Header.Get("Last-Modified")
	if !ok || length < wideFrom || version == "" {
		_, err := io.Copy(w, res.Body)
		return err
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()

	type result struct {
		data []byte
		err  error
	}
	// Each piece has its own channel, and the queue keeps them in order. The
	// queue's length limits how far ahead, and so how much memory, this uses.
	queue := make(chan chan result, wideLanes-1)
	go func() {
		defer close(queue)
		for at := int64(widePiece); at < length; at += widePiece {
			size, out := min(widePiece, length-at), make(chan result, 1)
			select {
			case queue <- out:
			case <-ctx.Done():
				return
			}
			go func() {
				data, err := piece(ctx, get, start+at, size, version)
				out <- result{data, err}
			}()
		}
	}()
	if _, err := io.CopyN(w, res.Body, widePiece); err != nil {
		return err
	}
	res.Body.Close()
	for out := range queue {
		select {
		case r := <-out:
			if r.err != nil {
				return r.err
			}
			if _, err := w.Write(r.data); err != nil {
				return err
			}
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	return ctx.Err()
}

func piece(ctx context.Context, get func(context.Context, string) (*http.Response, error), start, size int64, version string) ([]byte, error) {
	var last error
	for range wideTries {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		res, err := get(ctx, "bytes="+strconv.FormatInt(start, 10)+"-"+strconv.FormatInt(start+size-1, 10))
		if err != nil {
			last = err
			continue
		}
		at, n, ok := span(res)
		if res.StatusCode != http.StatusPartialContent || !ok || at != start || n != size || !strings.EqualFold(res.Header.Get("Last-Modified"), version) {
			res.Body.Close()
			return nil, fmt.Errorf("the file changed or is no longer available (status %d)", res.StatusCode)
		}
		data := make([]byte, size)
		_, last = io.ReadFull(res.Body, data)
		res.Body.Close()
		if last == nil {
			return data, nil
		}
	}
	return nil, last
}
