//go:build windows

package main

import (
	"context"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"syscall"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

type variant struct {
	name     string
	sendfile bool
	sndbuf   int
	copybuf  int
}
type plain struct{ net.Conn }
type ln struct {
	net.Listener
	v variant
}

func (l ln) Accept() (net.Conn, error) {
	c, err := l.Listener.Accept()
	if err != nil {
		return nil, err
	}
	if l.v.sndbuf > 0 {
		c.(*net.TCPConn).SetWriteBuffer(l.v.sndbuf)
	}
	if l.v.sendfile {
		return c, nil
	}
	return plain{c}, nil
}

type packet struct {
	at   time.Time
	data []byte
	addr [80]byte
}

func delay(d time.Duration) func() {
	dll := windows.NewLazyDLL(os.Args[1])
	open, recv, send, cl, set := dll.NewProc("WinDivertOpen"), dll.NewProc("WinDivertRecv"), dll.NewProc("WinDivertSend"), dll.NewProc("WinDivertClose"), dll.NewProc("WinDivertSetParam")
	f, _ := windows.BytePtrFromString("loopback and tcp and (tcp.SrcPort == 8200 or tcp.DstPort == 8200)")
	h, _, err := open.Call(uintptr(unsafe.Pointer(f)), 0, 0, 0)
	if h == uintptr(windows.InvalidHandle) {
		panic(err)
	}
	set.Call(h, 0, 16384)
	set.Call(h, 1, 16000)
	set.Call(h, 2, 33554432)
	q := make(chan packet, 100000)
	go func() {
		for {
			buf := make([]byte, 0xFFFF+40)
			var p packet
			var n uint32
			ok, _, _ := recv.Call(h, uintptr(unsafe.Pointer(&buf[0])), uintptr(len(buf)), uintptr(unsafe.Pointer(&n)), uintptr(unsafe.Pointer(&p.addr[0])))
			if ok == 0 {
				close(q)
				return
			}
			p.at, p.data = time.Now().Add(d), buf[:n]
			q <- p
		}
	}()
	go func() {
		for p := range q {
			for time.Now().Before(p.at) {
				if time.Until(p.at) > 2*time.Millisecond {
					time.Sleep(time.Millisecond)
				}
			}
			send.Call(h, uintptr(unsafe.Pointer(&p.data[0])), uintptr(len(p.data)), 0, uintptr(unsafe.Pointer(&p.addr[0])))
		}
	}()
	return func() { cl.Call(h) }
}

func main() {
	f, _ := os.Create("big.bin")
	f.Write(make([]byte, 1<<30))
	f.Close()
	vs := []variant{
		{"now: 32K copies", false, 0, 32 << 10},
		{"TransmitFile", true, 0, 0},
		{"1M copies", false, 0, 1 << 20},
		{"32K copies, 4M sndbuf", false, 4 << 20, 32 << 10},
		{"1M copies, 4M sndbuf", false, 4 << 20, 1 << 20},
		{"TransmitFile, 4M sndbuf", true, 4 << 20, 0},
	}
	for _, rtt := range []int{0, 6, 20, 60} {
		stop := func() {}
		if rtt > 0 {
			stop = delay(time.Duration(rtt) * time.Millisecond / 2)
		}
		for _, v := range vs {
			l, err := net.Listen("tcp4", "127.0.0.1:8200")
			if err != nil {
				panic(err)
			}
			hs := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				f, _ := os.Open("big.bin")
				defer f.Close()
				w.Header().Set("Content-Length", fmt.Sprint(1<<30))
				if v.sendfile {
					io.CopyN(w, f, 1<<30)
				} else {
					io.CopyBuffer(struct{ io.Writer }{w}, struct{ io.Reader }{f}, make([]byte, v.copybuf))
				}
			})}
			go hs.Serve(ln{l, v})
			d := net.Dialer{Control: func(_, _ string, c syscall.RawConn) error {
				return c.Control(func(fd uintptr) { windows.SetsockoptInt(windows.Handle(fd), windows.SOL_SOCKET, windows.SO_RCVBUF, 8<<20) })
			}}
			cl := http.Client{Transport: &http.Transport{DialContext: d.DialContext, ReadBufferSize: 1 << 20}}
			ctx, cancel := context.WithTimeout(context.Background(), 6*time.Second)
			req, _ := http.NewRequestWithContext(ctx, "GET", "http://127.0.0.1:8200/", nil)
			t := time.Now()
			res, err := cl.Do(req)
			n := int64(0)
			if err == nil {
				n, _ = io.CopyBuffer(struct{ io.Writer }{io.Discard}, res.Body, make([]byte, 1<<20))
			}
			fmt.Printf("RESULT rtt %2d ms  %-26s %7.0f Mbit/s\n", rtt, v.name, float64(n)*8/1e6/time.Since(t).Seconds())
			cancel()
			hs.Close()
			time.Sleep(200 * time.Millisecond)
		}
		stop()
	}
}
