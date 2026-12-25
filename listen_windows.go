package main

import (
	"context"
	"errors"
	"net"
	"strconv"
	"sync"
	"syscall"
	"time"

	"golang.org/x/sys/windows"
)

// Windows normally slows a connection down for every lost packet, which weak
// Wi-Fi has plenty of. Newer versions also have BBR2, which measures what the
// network carries instead. It can be chosen only on the listening socket.
// These names are from ws2ipdef.h. The value for BBR2 was found by measuring.
const (
	tcpCongestionAlgorithm = 12
	congestionBBR2         = 6
)

// listenOn also listens on the loopback addresses separately, with the normal
// algorithm: BBR2 is known to stall there on some versions of Windows 11.
func listenOn(addr string) (net.Listener, error) {
	lc := net.ListenConfig{Control: func(_, _ string, c syscall.RawConn) error {
		return c.Control(func(fd uintptr) {
			// Older versions refuse this and keep their normal algorithm.
			windows.SetsockoptInt(windows.Handle(fd), windows.IPPROTO_TCP, tcpCongestionAlgorithm, congestionBBR2)
		})
	}}
	main, err := lc.Listen(context.Background(), "tcp", addr)
	if err != nil {
		return nil, err
	}
	j := &listeners{Listener: main, all: []net.Listener{main}, conns: make(chan net.Conn), done: make(chan struct{})}
	port := strconv.Itoa(main.Addr().(*net.TCPAddr).Port)
	for _, host := range []string{"127.0.0.1", "::1"} {
		if ln, err := net.Listen("tcp", net.JoinHostPort(host, port)); err == nil {
			j.all = append(j.all, ln)
		}
	}
	for _, ln := range j.all {
		go j.accept(ln)
	}
	return j, nil
}

// listeners accepts from several of them as if they were one.
type listeners struct {
	net.Listener
	all   []net.Listener
	conns chan net.Conn
	done  chan struct{}
	once  sync.Once
}

func (j *listeners) accept(ln net.Listener) {
	for {
		c, err := ln.Accept()
		if errors.Is(err, net.ErrClosed) {
			return
		}
		if err != nil {
			time.Sleep(50 * time.Millisecond)
			continue
		}
		select {
		case j.conns <- c:
		case <-j.done:
			c.Close()
			return
		}
	}
}

func (j *listeners) Accept() (net.Conn, error) {
	select {
	case c := <-j.conns:
		return c, nil
	case <-j.done:
		return nil, net.ErrClosed
	}
}

func (j *listeners) Close() error {
	j.once.Do(func() {
		close(j.done)
		for _, ln := range j.all {
			ln.Close()
		}
	})
	return nil
}
