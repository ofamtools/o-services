package main

import (
	"context"
	"testing"
)

// TestHelpWindowMoves opens ? through the real keymap and checks that j and
// G scroll it (its offset and drawn frame change).
func TestHelpWindowMoves(t *testing.T) {
	f, _, _, _, _ := twoPortService()
	a, _ := testApp(t, f, func(context.Context) metadata { return metadata{} }, new([]string))
	sh, initCmd := newShell(newUI(a, UIConfig{LoadOnOpen: true, Provenance: true}))
	d := newDriver(sh, initCmd, 120, 30)
	d.keys("?")
	off := func() int { n, _ := modalData(sh.State, modalHelp).(int); return n }
	first := plain(sh.View().Content)
	if off() != 0 || len(sh.State.Modals) != 1 {
		t.Fatalf("? did not open help at the top:\n%s", first)
	}
	d.keys("j", "j", "j")
	if off() != 3 || plain(sh.View().Content) == first {
		t.Fatalf("j did not scroll help: offset %d", off())
	}
	d.keys("G")
	if off() < 4 {
		t.Fatalf("G did not scroll help to the end: offset %d", off())
	}
}
