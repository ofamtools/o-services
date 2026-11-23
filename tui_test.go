package main

import (
	"context"
	"strings"
	"syscall"
	"testing"
)

// w on a selected TCP endpoint asks for the scheme (never guessing one from
// the port), then confirms naming the exact URL, and nothing reaches the opener
// before a choice and a y.
func TestOpenKeyAsksForTheSchemeThenConfirms(t *testing.T) {
	f, _, _, _, _ := twoPortService()
	var opened []string
	a, _ := testApp(t, f, func(context.Context) metadata { return metadata{} }, &opened)

	// LoadOnOpen=false starts on a not-loaded page until r is pressed.
	u := newUI(a, UIConfig{LoadOnOpen: false, Provenance: true})
	sh, initCmd := newShell(u)
	d := newDriver(sh, initCmd, 120, 30)

	if frame := plain(sh.View().Content); !strings.Contains(frame, "Not loaded") {
		t.Fatalf("load-on-open off did not show a not-loaded page:\n%s", frame)
	}

	// Press r to discover; first row sorted by port is udp 5353, second is tcp 8080.
	d.keys("r")
	if !pageOf(sh.State).Loaded || len(pageOf(sh.State).Grid.Rows) != 3 {
		t.Fatalf("r did not load 3 endpoints: loaded=%v rows=%d", pageOf(sh.State).Loaded, len(pageOf(sh.State).Grid.Rows))
	}

	// Attempting to open UDP row refuses without opening anything.
	d.keys("w")
	if len(sh.State.Modals) != 0 || len(opened) != 0 {
		t.Fatalf("UDP row opened modal or browser: modals=%d opened=%v", len(sh.State.Modals), opened)
	}

	// Move to TCP 8080 row and press w -> scheme form modal.
	d.keys("j", "w")
	frame := plain(sh.View().Content)
	if len(sh.State.Modals) != 1 || sh.State.Modals[0].ID != modalForm || !strings.Contains(frame, "scheme") {
		t.Fatalf("w did not open scheme form:\n%s", frame)
	}
	if len(opened) != 0 {
		t.Fatalf("opened before scheme chosen: %v", opened)
	}

	// Submit scheme (default http) -> confirm modal naming the exact URL.
	d.keys("enter")
	frame = plain(sh.View().Content)
	if len(sh.State.Modals) != 1 || sh.State.Modals[0].ID != modalConfirm || !strings.Contains(frame, "Open http://127.0.0.1:8080/ in the browser?") {
		t.Fatalf("no confirmation naming exact URL:\n%s", frame)
	}
	if len(opened) != 0 {
		t.Fatalf("opened before confirmation: %v", opened)
	}

	// Confirm with y -> revalidates and calls fake opener once.
	d.keys("y")
	if len(opened) != 1 || opened[0] != "http://127.0.0.1:8080/" {
		t.Fatalf("opened %v, want [http://127.0.0.1:8080/]", opened)
	}
}

func TestYankAndKillActionsInTUI(t *testing.T) {
	f, svc, _, _, _ := twoPortService()
	a, _ := testApp(t, f, func(context.Context) metadata { return metadata{} }, nil)
	var yanked []string
	var killed []int
	a.clipboard = func(s string) error { yanked = append(yanked, s); return nil }
	a.killer = func(_ context.Context, s Service, sig syscall.Signal) error {
		killed = append(killed, s.PID)
		if sig != syscall.SIGTERM {
			t.Errorf("got signal %v, want SIGTERM", sig)
		}
		return nil
	}

	u := newUI(a, UIConfig{LoadOnOpen: true, Provenance: true})
	sh, initCmd := newShell(u)
	d := newDriver(sh, initCmd, 120, 30)

	// Move to TCP 8080 and yank.
	d.keys("j", "y")
	if len(yanked) != 1 || yanked[0] != "http://127.0.0.1:8080/" {
		t.Fatalf("yanked = %v, want [http://127.0.0.1:8080/]", yanked)
	}

	// Press d d to open kill confirmation, then y to confirm.
	d.keys("d", "d")
	if len(sh.State.Modals) != 1 || sh.State.Modals[0].ID != modalConfirm {
		t.Fatalf("d d did not open kill confirmation modal")
	}
	if len(killed) != 0 {
		t.Fatalf("killed before confirmation")
	}
	d.keys("y")
	if len(killed) != 1 || killed[0] != svc.PID {
		t.Fatalf("killed = %v, want [%d]", killed, svc.PID)
	}
}
