package main

import (
	"bytes"
	"encoding/binary"
	"image"
	"image/color"
	_ "image/gif"
	"image/jpeg"
	_ "image/png"
	"io"
	"net/http"
	"os"
	"path"
	"strings"

	"golang.org/x/image/draw"
	_ "golang.org/x/image/webp"
)

const (
	thumbSize      = 192        // twice the size shown, for sharp screens
	maxThumbPixels = 60_000_000 // larger pictures would need too much memory
)

// thumber is a tree that makes its own previews.
type thumber interface {
	Thumb(name string) ([]byte, error)
}

func hasThumb(name string) bool {
	switch strings.ToLower(path.Ext(name)) {
	case ".jpg", ".jpeg", ".png", ".gif", ".webp":
		return true
	}
	return false
}

// getThumb sends a small square preview, so that a folder of photos opens
// quickly on a phone. Addresses carry the file's date, so devices may keep them.
func (s *server) getThumb(w http.ResponseWriter, r *http.Request) {
	at, err := s.resolve(r.URL.Query().Get("path"))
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
	own, previews := at.root.(thumber)
	if !isFile(info.Mode()) || !previews && !hasThumb(at.rel) {
		fail(w, http.StatusNotFound, "there is no preview for that file")
		return
	}
	select { // decoding is heavy, so only a few run at once
	case s.thumbing <- struct{}{}:
		defer func() { <-s.thumbing }()
	case <-r.Context().Done():
		return
	}
	if previews {
		b, err := own.Thumb(at.rel)
		if err != nil {
			fail(w, http.StatusNotFound, "there is no preview for that file")
			return
		}
		sendThumb(w, b)
		return
	}
	f, err := at.root.Open(at.rel)
	if err != nil {
		fileError(w, err)
		return
	}
	defer f.Close()
	b, err := makeThumb(f)
	if err != nil {
		fail(w, http.StatusNotFound, "there is no preview for that file")
		return
	}
	sendThumb(w, b)
}

func sendThumb(w http.ResponseWriter, b []byte) {
	w.Header().Set("Content-Type", "image/jpeg")
	w.Header().Set("Cache-Control", "private, max-age=604800")
	w.Write(b)
}

func makeThumb(f *os.File) ([]byte, error) {
	head := make([]byte, 128<<10)
	n, err := io.ReadFull(f, head)
	if err != nil && err != io.ErrUnexpectedEOF {
		return nil, err
	}
	turn := orientation(head[:n])
	if _, err := f.Seek(0, io.SeekStart); err != nil {
		return nil, err
	}
	cfg, _, err := image.DecodeConfig(f)
	if err != nil {
		return nil, err
	}
	if cfg.Width <= 0 || cfg.Height <= 0 || cfg.Width > maxThumbPixels/cfg.Height {
		return nil, image.ErrFormat
	}
	if _, err := f.Seek(0, io.SeekStart); err != nil {
		return nil, err
	}
	src, _, err := image.Decode(f)
	if err != nil {
		return nil, err
	}
	b := src.Bounds()
	side := min(b.Dx(), b.Dy())
	crop := image.Rect(0, 0, side, side).Add(b.Min).Add(image.Pt((b.Dx()-side)/2, (b.Dy()-side)/2))
	small := image.NewRGBA(image.Rect(0, 0, thumbSize, thumbSize))
	draw.Draw(small, small.Bounds(), image.NewUniform(color.White), image.Point{}, draw.Src)
	draw.ApproxBiLinear.Scale(small, small.Bounds(), src, crop, draw.Over, nil)

	var out bytes.Buffer
	err = jpeg.Encode(&out, upright(small, turn), &jpeg.Options{Quality: 80})
	return out.Bytes(), err
}

// upright undoes the turn that cameras record instead of rotating the picture.
func upright(src *image.RGBA, turn int) *image.RGBA {
	if turn < 2 || turn > 8 {
		return src
	}
	n := src.Bounds().Dx() - 1 // thumbnails are square
	out := image.NewRGBA(src.Bounds())
	for y := 0; y <= n; y++ {
		for x := 0; x <= n; x++ {
			sx, sy := x, y
			switch turn {
			case 2:
				sx = n - x
			case 3:
				sx, sy = n-x, n-y
			case 4:
				sy = n - y
			case 5:
				sx, sy = y, x
			case 6:
				sx, sy = y, n-x
			case 7:
				sx, sy = n-y, n-x
			case 8:
				sx, sy = n-y, x
			}
			out.SetRGBA(x, y, src.RGBAAt(sx, sy))
		}
	}
	return out
}

// orientation reads the EXIF turn (1 to 8) from the start of a JPEG file.
func orientation(b []byte) int {
	if len(b) < 4 || b[0] != 0xFF || b[1] != 0xD8 {
		return 1
	}
	for b = b[2:]; len(b) >= 4 && b[0] == 0xFF; {
		size := int(binary.BigEndian.Uint16(b[2:])) + 2
		if b[1] == 0xDA || size < 4 || size > len(b) {
			return 1
		}
		if b[1] == 0xE1 && bytes.HasPrefix(b[4:size], []byte("Exif\x00\x00")) {
			return tiffOrientation(b[10:size])
		}
		b = b[size:]
	}
	return 1
}

func tiffOrientation(t []byte) int {
	if len(t) < 8 {
		return 1
	}
	var order binary.ByteOrder = binary.LittleEndian
	if t[0] == 'M' {
		order = binary.BigEndian
	}
	at := int64(order.Uint32(t[4:]))
	if at+2 > int64(len(t)) {
		return 1
	}
	count := int64(order.Uint16(t[at:]))
	for i := range count {
		e := at + 2 + i*12
		if e+12 > int64(len(t)) {
			return 1
		}
		if order.Uint16(t[e:]) == 0x0112 {
			return int(order.Uint16(t[e+8:]))
		}
	}
	return 1
}
