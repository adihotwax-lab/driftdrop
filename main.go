// Driftdrop shares a folder with nearby devices, no internet needed.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"log"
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

// The desktop app replaces these; see desktop.go.
var (
	showPage  = openBrowser
	showError = func(msg string) { fmt.Fprintln(os.Stderr, "driftdrop:", msg) }
	runShell  func(s *server, stop func(), done <-chan struct{})
)

func main() {
	if err := run(); err != nil {
		showError(err.Error())
		os.Exit(1)
	}
}

func run() error {
	port := flag.Int("port", 0, "port to listen on (default 8080, or the next free one)")
	password := flag.String("password", "", "password other devices need (default: a random one that is kept for next time; DRIFTDROP_PASSWORD also works)")
	name := flag.String("name", "", "name shown to other devices (default: this computer's name)")
	readOnly := flag.Bool("read-only", false, "let other devices download but not add files")
	allowDelete := flag.Bool("allow-delete", false, "let signed-in devices delete files")
	newPassword := flag.Bool("new-password", false, "make a new random password, which signs every device out")
	noAsk := flag.Bool("no-ask", false, "let anyone with the password see this computer's files without asking")
	internet := flag.Bool("internet", false, "also open a public internet link (needs cloudflared)")
	noOpen := flag.Bool("no-open", false, "do not open the browser on start")
	showVersion := flag.Bool("version", false, "print the version and exit")
	dataDir := flag.String("data-dir", "", "where to keep settings, permissions and this device's key")
	addressFile := flag.String("addresses-file", "", "file with this device's addresses, one \"ip broadcast\" pair per line, for systems that hide them")
	var offers []place
	flag.Func("share", "offer a folder as \"Name=/path\", in place of the usual ones (repeatable)", func(v string) error {
		label, p, ok := strings.Cut(v, "=")
		if !ok || label == "" || !filepath.IsAbs(p) {
			return errors.New("write it as Name=/full/path")
		}
		offers = append(offers, place{label, p, true})
		return nil
	})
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

	data := *dataDir
	if data == "" {
		dir, err := os.UserConfigDir()
		if err != nil {
			return fmt.Errorf("%w; choose a place with --data-dir", err)
		}
		data = filepath.Join(dir, "driftdrop")
	}
	folder := flag.Arg(0)
	// Naming one folder shares only that, and leaves the remembered list alone.
	only := folder != "" && len(offers) == 0
	sharesFile := filepath.Join(data, "shares.json")
	if only {
		sharesFile = ""
	} else if len(offers) == 0 {
		offers = personalFolders()
	}
	if folder == "" {
		home, err := os.UserHomeDir()
		if err != nil || *dataDir != "" {
			home = data
		}
		folder = filepath.Join(home, "Driftdrop")
	}
	folder, err := filepath.Abs(folder)
	if err != nil {
		return err
	}
	if !only {
		if err := os.MkdirAll(folder, 0o755); err != nil {
			return err
		}
	}

	pw := *password
	if pw == "" {
		pw = os.Getenv("DRIFTDROP_PASSWORD")
	}
	if pw == "" && *newPassword {
		pw = randomPassword()
	}
	if pw != "" && len(pw) < 8 {
		return errors.New("the password needs at least 8 characters")
	}
	if *name == "" {
		*name, _ = os.Hostname()
		*name = strings.TrimSuffix(*name, ".local")
	}

	if u, folderInUse := runningCopy(filepath.Join(data, "devices.json")); u != "" {
		if only && folder != folderInUse {
			return errors.New("Driftdrop is already running. Stop it first, or use --data-dir to run a second one")
		}
		fmt.Println("Driftdrop is already running.")
		if !*noOpen {
			showPage(u)
		}
		return nil
	}

	ln, err := listen(*port)
	if err != nil {
		return err
	}
	srv, err := newServer(config{
		Folder: folder, Password: pw, Name: *name, Port: ln.Addr().(*net.TCPAddr).Port,
		ReadOnly: *readOnly, AllowDelete: *allowDelete, SharesFile: sharesFile, DevicesFile: filepath.Join(data, "devices.json"),
		HostKey: os.Getenv("DRIFTDROP_HOST_KEY"), AddressFile: *addressFile, NoAsk: *noAsk,
	})
	if err != nil {
		return err
	}
	defer srv.Close()
	if !only {
		for _, o := range offers {
			if err := srv.shares.offer(o.Name, o.Path, srv.taken); err != nil {
				return err
			}
		}
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	plain, secure := split(ln)
	hs, ps := newHTTPServer(srv.handler(fromNetwork)), newHTTPServer(srv.handler(fromPeer))
	ps.TLSConfig = srv.peers.serverTLS()
	ps.ErrorLog = log.New(io.Discard, "", 0) // strangers' failed handshakes
	failed := make(chan error, 1)
	go func() { failed <- hs.Serve(plain) }()
	go ps.ServeTLS(secure, "", "")
	defer ps.Close()
	srv.peers.start()

	printWelcome(srv)
	if *internet {
		srv.tunnel.start()
		go func() {
			for {
				time.Sleep(300 * time.Millisecond)
				st := srv.tunnel.status()
				switch st.State {
				case "on":
					fmt.Printf("\n  Internet link: %s\n  Password:      %s\n", st.URL, srv.cfg.Password)
					return
				case "error", "off":
					fmt.Printf("\n  Internet link failed: %s\n", st.Error)
					return
				}
			}
		}()
	}
	if !*noOpen {
		showPage(srv.hostURL())
	}
	if runShell != nil {
		ended := make(chan struct{})
		go func() {
			select {
			case <-ctx.Done():
			case err := <-failed:
				failed <- err
			}
			close(ended)
		}()
		runShell(srv, stop, ended) // keeps the main thread, which macOS insists on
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

// runningCopy finds a copy that already uses the same settings, so that two
// don't overwrite each other's. It returns that copy's page and folder.
func runningCopy(file string) (page, folder string) {
	b, err := os.ReadFile(file)
	if err != nil {
		return "", ""
	}
	var st savedState
	if json.Unmarshal(b, &st) != nil || st.Port == 0 || st.HostKey == "" {
		return "", ""
	}
	base := fmt.Sprintf("http://localhost:%d", st.Port)
	req, err := http.NewRequest("GET", base+"/api/share", nil)
	if err != nil {
		return "", ""
	}
	c := http.Client{Timeout: 2 * time.Second, Transport: &http.Transport{}} // never through a proxy
	hello, err := c.Get(base + "/api/hello")
	if err != nil {
		return "", ""
	}
	defer hello.Body.Close()
	var who struct{ ID string }
	json.NewDecoder(io.LimitReader(hello.Body, 4<<10)).Decode(&who)
	if who.ID == "" || who.ID != st.NodeID {
		return "", "" // something else took the port, so keep the key from it
	}
	req.Header.Set("Authorization", "Bearer "+st.HostKey)
	res, err := c.Do(req)
	if err != nil {
		return "", ""
	}
	defer res.Body.Close()
	var got struct{ Folder string }
	if res.StatusCode != http.StatusOK || json.NewDecoder(res.Body).Decode(&got) != nil {
		return "", ""
	}
	return base + "/#h=" + st.HostKey, got.Folder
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
	fmt.Printf("\n  Driftdrop is sharing %s\n", s.cfg.Folder)
	for _, it := range s.shares.list() {
		fmt.Printf("  and %s\n", it.Path)
	}
	fmt.Println()
	addrs := s.addresses()
	if len(addrs) == 0 {
		fmt.Println("  This computer is not on a network yet. Join a Wi-Fi network or turn on a")
		fmt.Println("  hotspot, then look at the page below for the address.")
	} else {
		u := s.deviceURL(addrs[0].IP)
		fmt.Println("  Scan this from a device on the same Wi-Fi or hotspot:")
		fmt.Println()
		fmt.Print(qrText(u + "/#p=" + urlFragment(s.cfg.Password)))
		fmt.Printf("\n  Or open:   %s\n", u)
		for _, a := range addrs[1:] {
			fmt.Printf("             %s\n", s.deviceURL(a.IP))
		}
	}
	fmt.Println("  Devices can open files once you allow them on your page.")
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
