//go:build desktop

package main

import "testing"

func TestToastScriptRuns(t *testing.T) {
	out, err := toastCommand(`it's <b>"a" $(name)`, "body & more", "http://localhost:8080/").CombinedOutput()
	if err != nil || len(out) > 0 {
		t.Fatalf("%v: %s", err, out)
	}
}
