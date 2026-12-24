//go:build desktop && !android

package main

import (
	_ "embed"
	"fmt"
	"log"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"runtime"
	"time"

	"fyne.io/systray"
)

// The desktop app adds a tray icon, a window of its own and notifications to
// the same program. Building without the "desktop" tag leaves these out.

//go:embed packaging/icon.ico
var iconICO []byte

//go:embed packaging/tray.png
var iconPNG []byte

func init() { runShell = runTray }

func runTray(s *server, stop func(), done <-chan struct{}) {
	go notifyOwner(s, done)
	if !hasTray() {
		<-done
		return
	}
	icon := iconPNG
	if runtime.GOOS == "windows" {
		icon = iconICO
	}
	ready := func() {
		systray.SetIcon(icon)
		systray.SetTooltip("Driftdrop is sharing")
		open := systray.AddMenuItem("Open Driftdrop", "")
		systray.AddSeparator()
		login := systray.AddMenuItemCheckbox("Start with this computer", "", startsAtLogin())
		systray.AddSeparator()
		quit := systray.AddMenuItem("Stop sharing and quit", "")
		systray.SetOnTapped(func() { openWindow(s.hostURL()) })
		go func() {
			for {
				select {
				case <-open.ClickedCh:
					openWindow(s.hostURL())
				case <-login.ClickedCh:
					want := !login.Checked()
					if err := setStartAtLogin(want); err != nil {
						notify("Driftdrop", "Could not change that: "+err.Error(), "")
					} else if want {
						login.Check()
					} else {
						login.Uncheck()
					}
				case <-quit.ClickedCh:
					stop()
				case <-done:
					systray.Quit()
					return
				}
			}
		}()
	}
	systray.Run(ready, stop)
}

func notifyOwner(s *server, done <-chan struct{}) {
	news, unsubscribe := s.devices.subscribe()
	defer unsubscribe()
	last := map[string]time.Time{}
	for {
		select {
		case e := <-news:
			title, body, show := message(e, last, time.Now())
			if show {
				notify(title, body, s.hostURL())
			}
		case <-done:
			return
		}
	}
}

// message words a notification. A device going through an album should not
// raise one for every photo; the page lists them all.
func message(e event, last map[string]time.Time, now time.Time) (title, body string, show bool) {
	if e.Type == "request" {
		body = "Open Driftdrop to allow it or not."
		if e.Code != "" {
			body += " Its code is " + e.Code + "."
		}
		return e.Name + " wants to see your files", body, true
	}
	if now.Sub(last[e.ID]) < time.Minute {
		return "", "", false
	}
	last[e.ID] = now
	what := map[string]string{"view": "opened", "download": "downloaded", "zip": "downloaded the folder"}[e.Kind]
	switch {
	case e.Kind == "browse":
		return e.Name + " opened your files", "See what it opens in Driftdrop.", true
	case e.Path == "":
		return e.Name + " downloaded all your files", "", true
	}
	return fmt.Sprintf("%s %s %s", e.Name, what, path.Base(e.Path)), "", true
}

// openWindow shows the page in a window without browser controls where a
// Chromium browser is installed, and in the usual browser otherwise.
func openWindow(u string) {
	for _, b := range chromiums() {
		cmd := exec.Command(b, "--app="+u, "--window-size=1180,860")
		if cmd.Start() == nil {
			go cmd.Wait()
			return
		}
	}
	openBrowser(u)
}

func chromiums() []string {
	var try []string
	switch runtime.GOOS {
	case "windows":
		for _, dir := range []string{os.Getenv("ProgramFiles(x86)"), os.Getenv("ProgramFiles"), os.Getenv("LocalAppData")} {
			if dir != "" {
				try = append(try, filepath.Join(dir, `Microsoft\Edge\Application\msedge.exe`), filepath.Join(dir, `Google\Chrome\Application\chrome.exe`))
			}
		}
	case "darwin":
		try = []string{"/Applications/Google Chrome.app/Contents/MacOS/Google Chrome", "/Applications/Microsoft Edge.app/Contents/MacOS/Microsoft Edge"}
	default:
		for _, n := range []string{"google-chrome", "chromium", "chromium-browser", "microsoft-edge"} {
			if p, err := exec.LookPath(n); err == nil {
				try = append(try, p)
			}
		}
	}
	var found []string
	for _, p := range try {
		if _, err := os.Stat(p); err == nil {
			found = append(found, p)
		}
	}
	return found
}

func ownPath() (string, error) {
	p, err := os.Executable()
	if err != nil {
		return "", err
	}
	return filepath.EvalSymlinks(p)
}

func init() {
	showPage = openWindow
	showError = func(msg string) {
		log.Print(msg)
		alert("Driftdrop could not start", msg)
	}
}
