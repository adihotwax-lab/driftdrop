//go:build windows

package main

import (
	"context"
	"encoding/binary"
	"fmt"
	"io"
	"math/rand"
	"net"
	"net/http"
	"os"
	"sync"
	"sync/atomic"
	"syscall"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

const port = 8200

type variant struct {
	name  string
	conns int
	cc    int // TCP_CONGESTION_ALGORITHM, -1 leaves it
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
	if false {
		rc, _ := c.(*net.TCPConn).SyscallConn()
		rc.Control(func(fd uintptr) {
			if err := windows.SetsockoptInt(windows.Handle(fd), windows.IPPROTO_TCP, 12, l.v.cc); err != nil {
				fmt.Println("RESULT setsockopt", l.v.cc, err)
			}
		})
	}
	return plain{c}, nil
}

type packet struct {
	at   time.Time
	data []byte
	addr [80]byte
}
type scene struct {
	rate   float64 // Mbit/s
	rtt    int     // ms
	loss   float64
	stalls bool
}

// link imitates one shared radio: a speed limit and queue for both directions,
// 1460-byte packets, random loss, and pauses.
func link(sc scene) (func(), *atomic.Int64) {
	dll := windows.NewLazyDLL(os.Args[1])
	p := dll.NewProc
	open, recv, send, cl, set, sum := p("WinDivertOpen"), p("WinDivertRecv"), p("WinDivertSend"), p("WinDivertClose"), p("WinDivertSetParam"), p("WinDivertHelperCalcChecksums")
	f, _ := windows.BytePtrFromString("loopback and tcp and (tcp.SrcPort == 8200 or tcp.DstPort == 8200)")
	h, _, err := open.Call(uintptr(unsafe.Pointer(f)), 0, 0, 0)
	if h == uintptr(windows.InvalidHandle) {
		panic(err)
	}
	set.Call(h, 0, 16384)
	set.Call(h, 1, 16000)
	set.Call(h, 2, 33554432)
	q := make(chan packet, 100000)
	drops := new(atomic.Int64)
	go func() {
		rng := rand.New(rand.NewSource(1))
		free := time.Now()
		stall := time.Now().Add(400 * time.Millisecond)
		for {
			buf := make([]byte, 0xFFFF+40)
			var addr [80]byte
			var n uint32
			ok, _, _ := recv.Call(h, uintptr(unsafe.Pointer(&buf[0])), uintptr(len(buf)), uintptr(unsafe.Pointer(&n)), uintptr(unsafe.Pointer(&addr[0])))
			if ok == 0 {
				close(q)
				return
			}
			now := time.Now()
			if sc.stalls && now.After(stall) {
				if free.Before(now) {
					free = now
				}
				free = free.Add(time.Duration(30+rng.Intn(170)) * time.Millisecond)
				stall = now.Add(time.Duration(300+rng.Intn(900)) * time.Millisecond)
			}
			for _, d := range split(buf[:n]) {
				if free.Before(now) {
					free = now
				}
				wait := free.Sub(now)
				if rng.Float64() < sc.loss || wait > 200*time.Millisecond+time.Millisecond*200*b2d(sc.stalls) {
					drops.Add(1)
					continue
				}
				free = free.Add(time.Duration(float64(len(d)+60) * 8 / sc.rate * 1000))
				a := addr
				sum.Call(uintptr(unsafe.Pointer(&d[0])), uintptr(len(d)), uintptr(unsafe.Pointer(&a[0])), 0)
				q <- packet{free.Add(time.Duration(sc.rtt) * time.Millisecond / 2), d, a}
			}
		}
	}()
	go func() {
		for p := range q {
			for {
				w := time.Until(p.at)
				if w <= 0 {
					break
				}
				if w > 2*time.Millisecond {
					time.Sleep(time.Millisecond)
				}
			}
			send.Call(h, uintptr(unsafe.Pointer(&p.data[0])), uintptr(len(p.data)), 0, uintptr(unsafe.Pointer(&p.addr[0])))
		}
	}()
	return func() { cl.Call(h) }, drops
}

func b2d(b bool) time.Duration {
	if b {
		return 1
	}
	return 0
}

// split cuts what loopback hands over in one piece into Wi-Fi sized packets.
func split(p []byte) [][]byte {
	ih := int(p[0]&15) * 4
	th := int(p[ih+12]>>4) * 4
	if p[ih+13]&2 != 0 { // SYN: announce a normal MSS
		for i := ih + 20; i < ih+th; {
			if p[i] == 0 {
				break
			}
			if p[i] == 1 {
				i++
				continue
			}
			if p[i] == 2 {
				binary.BigEndian.PutUint16(p[i+2:], 1460)
			}
			i += int(p[i+1])
		}
		return [][]byte{p}
	}
	body := p[ih+th:]
	if len(body) <= 1460 {
		return [][]byte{p}
	}
	seq := binary.BigEndian.Uint32(p[ih+4:])
	var out [][]byte
	for off := 0; off < len(body); off += 1460 {
		e := min(off+1460, len(body))
		d := append(append(make([]byte, 0, ih+th+e-off), p[:ih+th]...), body[off:e]...)
		binary.BigEndian.PutUint16(d[2:], uint16(len(d)))
		binary.BigEndian.PutUint32(d[ih+4:], seq+uint32(off))
		if e < len(body) {
			d[ih+13] &^= 9 // PSH, FIN
		}
		out = append(out, d)
	}
	return out
}

func main() {
	f, _ := os.Create("big.bin")
	f.Write(make([]byte, 1<<30))
	f.Close()
	// Which congestion settings does a normal socket accept?
	s, _ := windows.Socket(windows.AF_INET, windows.SOCK_STREAM, windows.IPPROTO_TCP)
	def, err := windows.GetsockoptInt(s, windows.IPPROTO_TCP, 12)
	fmt.Println("RESULT default algorithm", def, err)
	for i := 0; i < 10; i++ {
		err := windows.SetsockoptInt(s, windows.IPPROTO_TCP, 12, i)
		got, _ := windows.GetsockoptInt(s, windows.IPPROTO_TCP, 12)
		fmt.Println("RESULT set", i, "->", got, err)
	}
	vs := []variant{{"now, 1 connection", 1, -1}, {"4 connections", 4, -1}}
	for _, a := range os.Args[2:] {
		var n int
		fmt.Sscan(a, &n)
		vs = append(vs, variant{"1 connection, algorithm " + a, 1, n})
	}
	for _, sc := range []scene{{60, 30, .001, false}, {60, 30, .01, false}} {
		for _, v := range vs {
			stop, drops := link(sc)
			lc := net.ListenConfig{Control: func(_, _ string, c syscall.RawConn) error {
				if v.cc < 0 {
					return nil
				}
				return c.Control(func(fd uintptr) {
					if err := windows.SetsockoptInt(windows.Handle(fd), windows.IPPROTO_TCP, 12, v.cc); err != nil {
						fmt.Println("RESULT listen setsockopt", err)
					}
				})
			}}
			l, err := lc.Listen(context.Background(), "tcp4", "127.0.0.1:8200")
			if err != nil {
				panic(err)
			}
			hs := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				f, _ := os.Open("big.bin")
				defer f.Close()
				w.Header().Set("Content-Length", fmt.Sprint(1<<30))
				io.CopyBuffer(struct{ io.Writer }{w}, struct{ io.Reader }{f}, make([]byte, 32<<10))
			})}
			go hs.Serve(ln{l, v})
			d := net.Dialer{Control: func(_, _ string, c syscall.RawConn) error {
				return c.Control(func(fd uintptr) { windows.SetsockoptInt(windows.Handle(fd), windows.SOL_SOCKET, windows.SO_RCVBUF, 4<<20) })
			}}
			ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
			t := time.Now()
			var total atomic.Int64
			var wg sync.WaitGroup
			for range v.conns {
				wg.Go(func() {
					cl := http.Client{Transport: &http.Transport{DialContext: d.DialContext}}
					req, _ := http.NewRequestWithContext(ctx, "GET", "http://127.0.0.1:8200/", nil)
					res, err := cl.Do(req)
					if err != nil {
						return
					}
					b := make([]byte, 256<<10)
					for {
						n, err := res.Body.Read(b)
						total.Add(int64(n))
						if err != nil {
							return
						}
					}
				})
			}
			wg.Wait()
			fmt.Printf("RESULT %2.0fMbit rtt%2d loss%4.1f%% stalls=%-5v %-28s %6.1f Mbit/s (dropped %d)\n", sc.rate, sc.rtt, sc.loss*100, sc.stalls, v.name, float64(total.Load())*8/1e6/time.Since(t).Seconds(), drops.Load())
			cancel()
			hs.Close()
			time.Sleep(300 * time.Millisecond)
			stop()
		}
	}
}
