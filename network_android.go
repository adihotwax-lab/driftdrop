package main

// #cgo LDFLAGS: -landroid
// #include <errno.h>
// #include <android/multinetwork.h>
import "C"

import (
	"net/netip"
	"os"
	"strconv"
	"strings"
	"syscall"
	"time"
)

func init() {
	socketControl = useNearbyNetwork
	// The Android app starts this program. If Android ends the app, end too.
	go func() {
		parent := os.Getppid()
		for os.Getppid() == parent {
			time.Sleep(2 * time.Second)
		}
		os.Exit(0)
	}()
}

// useNearbyNetwork sends a socket over the Wi-Fi network its address belongs to.
// Android would otherwise use mobile data whenever the Wi-Fi has no internet.
// The app keeps "address/prefix handle" lines in the DRIFTDROP_NETWORKS file.
func useNearbyNetwork(_, address string, c syscall.RawConn) error {
	target, err := netip.ParseAddrPort(address)
	if err != nil {
		return nil // a host name, so not a nearby address
	}
	text, err := os.ReadFile(os.Getenv("DRIFTDROP_NETWORKS"))
	if err != nil {
		return nil
	}
	for line := range strings.Lines(string(text)) {
		prefix, handle, _ := strings.Cut(strings.TrimSpace(line), " ")
		p, err := netip.ParsePrefix(prefix)
		if err != nil || !p.Contains(target.Addr().Unmap()) {
			continue
		}
		n, err := strconv.ParseInt(handle, 10, 64)
		if err != nil {
			return nil
		}
		// If the network has just gone, let the connection itself report that.
		return c.Control(func(fd uintptr) { C.android_setsocknetwork(C.net_handle_t(n), C.int(fd)) })
	}
	return nil
}
