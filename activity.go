package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"time"
)

// Owners are told when a device asks for access, and when it opens something.

const (
	keepActivity = 50
	sameVisit    = 10 * time.Minute // reading on in a file is not news
)

type event struct {
	Type string    `json:"-"` // request or access
	ID   string    `json:"id"`
	Name string    `json:"name"`
	Code string    `json:"code,omitempty"`
	Via  string    `json:"via,omitempty"`
	Kind string    `json:"kind,omitempty"` // browse, view, download or zip
	Path string    `json:"path,omitempty"`
	Time time.Time `json:"time"`
}

// note records that viewer opened something of owner's.
func (d *devices) note(owner, viewer, kind, path string) {
	d.mu.Lock()
	defer d.mu.Unlock()
	dev, who := d.Devices[owner], d.Devices[viewer]
	if owner == viewer || dev == nil {
		return
	}
	now := time.Now()
	key := viewer + "\x00" + kind + "\x00" + path
	last, seen := dev.visits[key]
	if dev.visits == nil || len(dev.visits) > 5000 {
		dev.visits = map[string]time.Time{}
	}
	dev.visits[key] = now
	if seen && now.Sub(last) < sameVisit {
		return
	}
	e := event{Type: "access", ID: viewer, Name: "Another app", Kind: kind, Path: path, Time: now.UTC()}
	if who != nil {
		e.Name, e.Via = who.Name, who.Via
	}
	dev.activity = append([]event{e}, dev.activity[:min(len(dev.activity), keepActivity-1)]...)
	if owner == computerID {
		d.publish(e)
	}
}

// publish is called with the lock held.
func (d *devices) publish(e event) {
	for ch := range d.listeners {
		select {
		case ch <- e:
		default: // a stuck listener must not hold up the rest
		}
	}
}

func (d *devices) subscribe() (chan event, func()) {
	ch := make(chan event, 32)
	d.mu.Lock()
	d.listeners[ch] = true
	d.mu.Unlock()
	return ch, func() {
		d.mu.Lock()
		delete(d.listeners, ch)
		d.mu.Unlock()
	}
}

func (d *devices) recent(id string) []event {
	d.mu.Lock()
	defer d.mu.Unlock()
	if dev := d.Devices[id]; dev != nil && len(dev.activity) > 0 {
		return slices.Clone(dev.activity)
	}
	return []event{}
}

// events streams news to the app around this program, for system notifications.
func (s *server) events(w http.ResponseWriter, r *http.Request) {
	ch, stop := s.devices.subscribe()
	defer stop()
	c := http.NewResponseController(w)
	w.Header().Set("Content-Type", "text/event-stream")
	fmt.Fprint(w, ": connected\n\n")
	c.Flush()
	beat := time.NewTicker(20 * time.Second)
	defer beat.Stop()
	for {
		select {
		case e := <-ch:
			b, _ := json.Marshal(e)
			fmt.Fprintf(w, "event: %s\ndata: %s\n\n", e.Type, b)
		case <-beat.C:
			fmt.Fprint(w, ": still here\n\n")
		case <-r.Context().Done():
			return
		}
		if c.Flush() != nil {
			return
		}
	}
}
