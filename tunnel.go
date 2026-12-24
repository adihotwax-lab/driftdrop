package main

import (
	"bufio"
	"cmp"
	"context"
	"fmt"
	"net"
	"net/http"
	"os"
	"os/exec"
	"regexp"
	"strings"
	"sync"
	"time"
)

var tunnelURL = regexp.MustCompile(`https://[a-z0-9]+(?:-[a-z0-9]+)+\.trycloudflare\.com`)

type tunnelStatus struct {
	State string `json:"state"` // off, starting, on or error
	URL   string `json:"url,omitempty"`
	Error string `json:"error,omitempty"`
}

// tunnel gives the share a public address by running Cloudflare's cloudflared.
// It gets a listener of its own, so that internet traffic is never mistaken for
// a device in the room.
type tunnel struct {
	handler http.Handler
	command string

	mu     sync.Mutex
	st     tunnelStatus
	cancel context.CancelFunc
	run    int
}

func newTunnel(h http.Handler) *tunnel {
	return &tunnel{handler: h, command: cmp.Or(os.Getenv("DRIFTDROP_CLOUDFLARED"), "cloudflared"), st: tunnelStatus{State: "off"}}
}

func (t *tunnel) status() tunnelStatus {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.st
}

func (t *tunnel) start() {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.st.State == "starting" || t.st.State == "on" {
		return
	}
	bin, err := exec.LookPath(t.command)
	if err != nil {
		t.st = tunnelStatus{State: "error", Error: "Install cloudflared on this computer first, then restart Driftdrop."}
		return
	}
	ctx, cancel := context.WithCancel(context.Background())
	t.cancel = cancel
	t.run++
	t.st = tunnelStatus{State: "starting"}
	go t.serve(ctx, cancel, bin, t.run)
}

func (t *tunnel) stop() {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.cancel != nil {
		t.cancel()
		t.cancel = nil
	}
	t.run++ // ignore anything the stopped run still reports
	t.st = tunnelStatus{State: "off"}
}

func (t *tunnel) set(run int, st tunnelStatus) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.run == run {
		t.st = st
	}
}

func (t *tunnel) serve(ctx context.Context, cancel context.CancelFunc, bin string, run int) {
	defer cancel()
	giveUp := func(msg string) { t.set(run, tunnelStatus{State: "error", Error: msg}) }

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		giveUp(err.Error())
		return
	}
	hs := newHTTPServer(t.handler)
	go hs.Serve(ln)
	defer hs.Close()

	cmd := exec.CommandContext(ctx, bin, "tunnel", "--no-autoupdate", "--url", "http://"+ln.Addr().String())
	cmd.WaitDelay = 3 * time.Second
	logs, err := cmd.StderrPipe()
	if err != nil {
		giveUp(err.Error())
		return
	}
	if err := cmd.Start(); err != nil {
		giveUp(err.Error())
		return
	}
	timeout := time.AfterFunc(45*time.Second, func() {
		t.mu.Lock()
		waiting := t.run == run && t.st.State == "starting"
		t.mu.Unlock()
		if waiting {
			cancel()
		}
	})
	defer timeout.Stop()

	var public string
	sc := bufio.NewScanner(logs)
	for sc.Scan() {
		line := sc.Text()
		if public == "" {
			public = tunnelURL.FindString(line)
		}
		// The address is printed before it works, so wait for the connection.
		if public != "" && strings.Contains(line, "Registered tunnel connection") {
			t.set(run, tunnelStatus{State: "on", URL: public})
		}
	}
	err = cmd.Wait()
	if public == "" {
		giveUp("Could not get an internet link. Check that this computer is online, then try again.")
		return
	}
	giveUp(fmt.Sprintf("The internet link closed (%v). Turn it on again for a new one.", err))
}
