// Driftdrop shares a folder with nearby devices, no internet needed.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"net"
	"net/http"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"time"
)

var version = "dev"

const defaultPort = 8080

func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, "driftdrop:", err)
		os.Exit(1)
	}
}

func run() error {
	port := flag.Int("port", 0, "port to listen on (default 8080, or the next free one)")
	password := flag.String("password", "", "password other devices need (default: a new random one; DRIFTDROP_PASSWORD also works)")
	name := flag.String("name", "", "name shown to other devices (default: this computer's name)")
	readOnly := flag.Bool("read-only", false, "let other devices download but not add files")
	allowDelete := flag.Bool("allow-delete", false, "let signed-in devices delete files")
	internet := flag.Bool("internet", false, "also open a public internet link (needs cloudflared)")
	noOpen := flag.Bool("no-open", false, "do not open the browser on start")
	showVersion := flag.Bool("version", false, "print the version and exit")
	flag.Usage = func() {
		fmt.Fprintf(flag.CommandLine.Output(), "Usage: driftdrop [options] [folder]\n\nShares a folder (default: Driftdrop in your home folder) with nearby devices.\n\nOptions:\n")
		flag.PrintDefaults()
	}
	flag.Parse()
	if *showVersion {
		fmt.Println("driftdrop", version)
		return nil
	}
	if flag.NArg() > 1 {
		return errors.New("give one folder, after any options")
	}
	if *readOnly && *allowDelete {
		return errors.New("--read-only and --allow-delete cannot be used together")
	}

	folder := flag.Arg(0)
	if folder == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			return err
		}
		folder = filepath.Join(home, "Driftdrop")
		if err := os.MkdirAll(folder, 0o755); err != nil {
			return err
		}
	}
	folder, err := filepath.Abs(folder)
	if err != nil {
		return err
	}

	pw := *password
	if pw == "" {
		pw = os.Getenv("DRIFTDROP_PASSWORD")
	}
	if pw == "" {
		pw = randomPassword()
	} else if len(pw) < 8 {
		return errors.New("the password needs at least 8 characters")
	}
	if *name == "" {
		*name, _ = os.Hostname()
		*name = strings.TrimSuffix(*name, ".local")
	}

	ln, err := listen(*port)
	if err != nil {
		return err
	}
	srv, err := newServer(config{
		Folder: folder, Password: pw, Name: *name, Port: ln.Addr().(*net.TCPAddr).Port,
		ReadOnly: *readOnly, AllowDelete: *allowDelete,
	})
	if err != nil {
		return err
	}
	defer srv.Close()

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	hs := newHTTPServer(srv.handler(false))
	failed := make(chan error, 1)
	go func() { failed <- hs.Serve(ln) }()

	printWelcome(srv)
	if *internet {
		srv.tunnel.start()
		go func() {
			for {
				time.Sleep(300 * time.Millisecond)
				st := srv.tunnel.status()
				switch st.State {
				case "on":
					fmt.Printf("\n  Internet link: %s\n  Password:      %s\n", st.URL, pw)
					return
				case "error", "off":
					fmt.Printf("\n  Internet link failed: %s\n", st.Error)
					return
				}
			}
		}()
	}
	if !*noOpen {
		openBrowser(srv.hostURL())
	}

	select {
	case err := <-failed:
		return err
	case <-ctx.Done():
	}
	fmt.Println("\n  Stopping. Files are no longer shared.")
	sctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	if hs.Shutdown(sctx) != nil {
		hs.Close()
	}
	return nil
}

func newHTTPServer(h http.Handler) *http.Server {
	return &http.Server{Handler: h, ReadHeaderTimeout: 10 * time.Second, IdleTimeout: 2 * time.Minute}
}

func listen(port int) (net.Listener, error) {
	if port != 0 {
		return net.Listen("tcp", fmt.Sprintf(":%d", port))
	}
	for p := defaultPort; p < defaultPort+20; p++ {
		if ln, err := net.Listen("tcp", fmt.Sprintf(":%d", p)); err == nil {
			return ln, nil
		}
	}
	return net.Listen("tcp", ":0")
}

func printWelcome(s *server) {
	fmt.Printf("\n  Driftdrop is sharing %s\n\n", s.cfg.Folder)
	addrs := localAddresses()
	if len(addrs) == 0 {
		fmt.Println("  This computer is not on a network yet. Join a Wi-Fi network or turn on a")
		fmt.Println("  hotspot, then look at the page below for the address.")
	} else {
		u := s.deviceURL(addrs[0])
		fmt.Println("  Scan this from a device on the same Wi-Fi or hotspot:")
		fmt.Println()
		fmt.Print(qrText(u + "/#p=" + urlFragment(s.cfg.Password)))
		fmt.Printf("\n  Or open:   %s\n", u)
		for _, a := range addrs[1:] {
			fmt.Printf("             %s\n", s.deviceURL(a))
		}
	}
	fmt.Printf("  Password:  %s\n\n", s.cfg.Password)
	fmt.Printf("  Your own page (keep this link private):\n  %s\n\n  Press Ctrl+C to stop sharing.\n", s.hostURL())
}

func openBrowser(u string) {
	var cmd *exec.Cmd
	switch runtime.GOOS {
	case "darwin":
		cmd = exec.Command("open", u)
	case "windows":
		cmd = exec.Command("rundll32", "url.dll,FileProtocolHandler", u)
	default:
		cmd = exec.Command("xdg-open", u)
	}
	if cmd.Start() == nil {
		go cmd.Wait()
	}
}
