//go:build desktop && !android

package main

import (
	"testing"
	"time"
)

func TestNotificationsAreNotAFlood(t *testing.T) {
	last, now := map[string]time.Time{}, time.Now()
	photo := event{Type: "access", ID: "a", Name: "iPhone", Kind: "view", Path: "Pictures/sea.jpg"}
	if title, _, show := message(photo, last, now); !show || title != "iPhone opened sea.jpg" {
		t.Fatal(title, show)
	}
	if _, _, show := message(photo, last, now.Add(10*time.Second)); show {
		t.Fatal("a second one within a minute")
	}
	if _, body, show := message(event{Type: "request", ID: "a", Name: "iPhone", Code: "123456"}, last, now); !show || body == "" {
		t.Fatal("a request must always show")
	}
}

func TestStartAtLogin(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("HOME", dir)
	t.Setenv("XDG_CONFIG_HOME", dir)
	if startsAtLogin() {
		t.Skip("already set up on this computer")
	}
	if err := setStartAtLogin(true); err != nil || !startsAtLogin() {
		t.Fatal(err)
	}
	if err := setStartAtLogin(false); err != nil || startsAtLogin() {
		t.Fatal(err)
	}
}
