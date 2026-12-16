package ui

import (
	"fmt"
	"os"
	"strings"
	"testing"
)

// TestDumpFrames prints frames for visual work: DUMP=1,enter,! [WIDE=1] [LIGHT=1].
func TestDumpFrames(t *testing.T) {
	if os.Getenv("DUMP") == "" {
		t.Skip("set DUMP=1")
	}
	w, h := 80, 24
	if os.Getenv("WIDE") != "" {
		w, h = 200, 50
	}
	hh := newHarness(t, harnessOpts{w: w, h: h, dark: os.Getenv("LIGHT") == "", home: "/tmp/in/fs/home/lea", start: "/tmp/in/fs/home/lea/src/shop"})
	for _, step := range strings.Split(os.Getenv("DUMP"), ",") {
		if step != "1" {
			hh.key(step)
		}
		fmt.Printf("---- after %q\n%s\n", step, hh.screen())
	}
}
