package main

import (
	"io"
	"net"
	"strconv"
	"testing"
	"time"
)

func TestListenTakesThePort(t *testing.T) {
	ln, err := listen(0)
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	port := ln.Addr().(*net.TCPAddr).Port
	if second, err := listen(port); err == nil {
		second.Close()
		t.Error("two apps got the same port")
	}
	hosts := []string{"127.0.0.1"}
	for _, a := range localAddresses() {
		hosts = append(hosts, a.IP)
	}
	for _, h := range hosts {
		c, err := net.Dial("tcp", net.JoinHostPort(h, strconv.Itoa(port)))
		if err != nil {
			t.Fatal(err)
		}
		got, err := ln.Accept()
		if err != nil {
			t.Fatal(err)
		}
		if got.RemoteAddr().String() != c.LocalAddr().String() {
			t.Errorf("%s reached something else", h)
		}
		got.Close()
		c.Close()
	}
	ln.Close()
	if _, err := ln.Accept(); err == nil {
		t.Error("still accepting after Close")
	}
}

// One way of sending on Windows stalled for a computer that opened its own
// network address.
func TestListenCarriesLargeFiles(t *testing.T) {
	ln, err := listen(0)
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	const size = 100 << 20
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go func() {
				defer c.Close()
				b := make([]byte, 32<<10)
				for n := 0; n < size; n += len(b) {
					if _, err := c.Write(b); err != nil {
						return
					}
				}
			}()
		}
	}()
	hosts := []string{"127.0.0.1"}
	for _, a := range localAddresses() {
		hosts = append(hosts, a.IP)
	}
	for _, h := range hosts {
		c, err := net.Dial("tcp", net.JoinHostPort(h, strconv.Itoa(ln.Addr().(*net.TCPAddr).Port)))
		if err != nil {
			t.Fatal(err)
		}
		c.SetDeadline(time.Now().Add(20 * time.Second))
		start := time.Now()
		n, err := io.Copy(io.Discard, c)
		if n != size || err != nil {
			t.Errorf("%s: %d bytes in %v, %v", h, n, time.Since(start), err)
		}
		t.Logf("%s: %v", h, time.Since(start))
		c.Close()
	}
}
