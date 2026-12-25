//go:build windows

package main

import (
	"context"
	"encoding/binary"
	"fmt"
	"math/rand"
	"net/http"
	"net/http/cookiejar"
	"os"
	"os/exec"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)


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

// Usage: p.exe WinDivert.dll IP old.exe new.exe. Runs each program and downloads from it.
func main() {
	ip := os.Args[2]
	os.MkdirAll("share", 0o755)
	f, _ := os.Create("share/big.bin")
	f.Write(make([]byte, 1<<30))
	f.Close()
	os.MkdirAll("data", 0o755)
	type run struct {
		name, exe, host string
		conns           int
	}
	runs := []run{{"old, 1 connection (before)", os.Args[3], ip, 1}, {"new, 1 connection (locked)", os.Args[4], ip, 1}, {"old, 4 connections", os.Args[3], ip, 4}, {"new, 4 connections (after)", os.Args[4], ip, 4}}
	for _, sc := range []scene{{0, 0, 0, false}, {60, 6, 0, false}, {60, 6, .01, false}, {60, 30, .001, false}, {60, 30, .01, false}, {60, 30, .03, false}, {60, 6, 0, true}, {60, 30, .01, true}, {300, 10, .001, false}} {
		rs := runs
		if sc.rate == 0 {
			rs = append(rs, run{"new, 1 connection, localhost", os.Args[4], "127.0.0.1", 1})
		}
		for _, v := range rs {
			cmd := exec.Command(v.exe, "--no-open", "--no-ask", "--port", "8200", "--password", "test-pass-1", "--data-dir", "data", "share")
			if err := cmd.Start(); err != nil {
				panic(err)
			}
			base := "http://" + v.host + ":8200"
			jar, _ := cookiejar.New(nil)
			for i := 0; ; i++ {
				res, err := (&http.Client{Jar: jar}).Post(base+"/api/login", "application/json", strings.NewReader(`{"password":"test-pass-1","name":"t"}`))
				if err == nil {
					res.Body.Close()
					break
				}
				if i > 50 {
					panic(err)
				}
				time.Sleep(200 * time.Millisecond)
			}
			stop, drops := func() {}, new(atomic.Int64)
			if sc.rate > 0 {
				stop, drops = link(sc)
			}
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			t := time.Now()
			var total atomic.Int64
			var wg sync.WaitGroup
			for i := range v.conns {
				wg.Go(func() {
					cl := http.Client{Jar: jar, Transport: &http.Transport{}}
					req, _ := http.NewRequestWithContext(ctx, "GET", base+"/api/file?device=computer&path=share/big.bin", nil)
					req.Header.Set("Range", fmt.Sprintf("bytes=%d-", i*(200<<20)))
					res, err := cl.Do(req)
					if err != nil {
						return
					}
					if res.StatusCode != 206 {
						fmt.Println("RESULT status", res.Status)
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
			fmt.Printf("RESULT %3.0fMbit rtt%2d loss%4.1f%% stalls=%-5v %-28s %6.1f Mbit/s (dropped %d)\n", sc.rate, sc.rtt, sc.loss*100, sc.stalls, v.name, float64(total.Load())*8/1e6/time.Since(t).Seconds(), drops.Load())
			cancel()
			cmd.Process.Kill()
			cmd.Wait()
			time.Sleep(300 * time.Millisecond)
			stop()
		}
	}
}
