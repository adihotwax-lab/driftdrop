//go:build desktop

package main

import (
	"encoding/xml"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

func agentFile() string {
	home, _ := os.UserHomeDir()
	return filepath.Join(home, "Library", "LaunchAgents", "io.github.adihotwax-lab.driftdrop.plist")
}

func startsAtLogin() bool {
	_, err := os.Stat(agentFile())
	return err == nil
}

func setStartAtLogin(on bool) error {
	if !on {
		return os.Remove(agentFile())
	}
	p, err := ownPath()
	if err != nil {
		return err
	}
	var safe strings.Builder
	xml.EscapeText(&safe, []byte(p))
	if err := os.MkdirAll(filepath.Dir(agentFile()), 0o755); err != nil {
		return err
	}
	return os.WriteFile(agentFile(), []byte(`<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0"><dict>
<key>Label</key><string>io.github.adihotwax-lab.driftdrop</string>
<key>ProgramArguments</key><array><string>`+safe.String()+`</string><string>--no-open</string></array>
<key>RunAtLoad</key><true/>
</dict></plist>
`), 0o644)
}

// The words come from other devices, so they are passed as arguments and never
// become part of the script.
func notify(title, body, _ string) {
	go exec.Command("osascript", "-e", "on run argv", "-e", "display notification (item 2 of argv) with title (item 1 of argv)", "-e", "end run", title, body).Run()
}

func alert(title, body string) {
	exec.Command("osascript", "-e", "on run argv", "-e", "display alert (item 1 of argv) message (item 2 of argv)", "-e", "end run", title, body).Run()
}

func hasTray() bool { return true }
