package main

import (
	"net"
	"strconv"
	"testing"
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
