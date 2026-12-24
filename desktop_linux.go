//go:build desktop && !android

package main

import (
	"html"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/godbus/dbus/v5"
)

func autostartFile() string {
	dir, _ := os.UserConfigDir()
	return filepath.Join(dir, "autostart", "driftdrop.desktop")
}

func startsAtLogin() bool {
	_, err := os.Stat(autostartFile())
	return err == nil
}

func setStartAtLogin(on bool) error {
	if !on {
		return os.Remove(autostartFile())
	}
	p, err := ownPath()
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(autostartFile()), 0o755); err != nil {
		return err
	}
	quoted := `"` + strings.NewReplacer(`\`, `\\\\`, `"`, `\\"`, "`", "\\\\`", `$`, `\\$`, `%`, `%%`).Replace(p) + `"`
	return os.WriteFile(autostartFile(), []byte("[Desktop Entry]\nType=Application\nName=Driftdrop\nExec="+quoted+" --no-open\n"), 0o644)
}

func notify(title, body, _ string) {
	go exec.Command("notify-send", "--app-name=Driftdrop", "--", title, html.EscapeString(body)).Run()
}

func alert(title, body string) { notify(title, body, "") }

// hasTray reports whether there is a desktop session to put an icon in.
func hasTray() bool {
	_, err := dbus.SessionBus()
	return err == nil
}
