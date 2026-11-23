package main

import (
	"context"
	"fmt"
	"io"
	"regexp"
	"strings"
	"syscall"
	"time"

	tea "charm.land/bubbletea/v2"

	otea "ofam.dev/ochazuke/tea"
	"ofam.dev/ochazuke/ui"
	"ofam.dev/oden"
)

// driver drives an otea.Shell synchronously without a TTY.
type driver struct{ sh *otea.Shell }

func newDriver(sh *otea.Shell, initCmd tea.Cmd, w, h int) *driver {
	sh.Engine.PrefixTimeout = 0
	sh.MaxFPS = 0
	d := &driver{sh: sh}
	d.send(tea.WindowSizeMsg{Width: w, Height: h})
	d.pump(initCmd)
	return d
}

func (d *driver) send(msg tea.Msg) {
	_, cmd := d.sh.Update(msg)
	d.pump(cmd)
}

func (d *driver) pump(cmd tea.Cmd) {
	if cmd == nil {
		return
	}
	done := make(chan tea.Msg, 1)
	go func() { done <- cmd() }()
	var m tea.Msg
	select {
	case m = <-done:
	case <-time.After(5 * time.Second):
		return
	}
	switch m := m.(type) {
	case tea.BatchMsg:
		for _, c := range m {
			d.pump(c)
		}
	case tea.QuitMsg, nil:
	default:
		d.send(m)
	}
}

func (d *driver) keys(names ...string) {
	for _, n := range names {
		d.send(keyMsg(n))
	}
}

func (d *driver) typeText(s string) {
	for _, r := range s {
		if r == ' ' {
			d.send(keyMsg("space"))
		} else {
			d.send(tea.KeyPressMsg{Code: r, Text: string(r)})
		}
	}
}

var namedKeys = map[string]rune{
	"enter": tea.KeyEnter, "esc": tea.KeyEscape, "tab": tea.KeyTab, "backspace": tea.KeyBackspace,
	"up": tea.KeyUp, "down": tea.KeyDown, "left": tea.KeyLeft, "right": tea.KeyRight,
	"pgup": tea.KeyPgUp, "pgdown": tea.KeyPgDown, "home": tea.KeyHome, "end": tea.KeyEnd,
	"delete": tea.KeyDelete,
}

func keyMsg(n string) tea.KeyPressMsg {
	var mod tea.KeyMod
	for {
		if rest, ok := strings.CutPrefix(n, "ctrl+"); ok && len(rest) > 0 {
			mod, n = mod|tea.ModCtrl, rest
		} else if rest, ok := strings.CutPrefix(n, "alt+"); ok && len(rest) > 0 {
			mod, n = mod|tea.ModAlt, rest
		} else if rest, ok := strings.CutPrefix(n, "shift+"); ok && len(rest) > 0 {
			mod, n = mod|tea.ModShift, rest
		} else {
			break
		}
	}
	if r, ok := namedKeys[n]; ok {
		return tea.KeyPressMsg{Code: r, Mod: mod}
	}
	if n == "space" {
		return tea.KeyPressMsg{Code: tea.KeySpace, Text: " ", Mod: mod}
	}
	r := []rune(n)[0]
	if mod != 0 {
		return tea.KeyPressMsg{Code: r, Mod: mod}
	}
	return tea.KeyPressMsg{Code: r, Text: n}
}

var ansiRe = regexp.MustCompile(`\x1b\[[0-9;:?]*[A-Za-z]|\x1b\][^\a\x1b]*(\a|\x1b\\)`)

func plain(s string) string { return ansiRe.ReplaceAllString(s, "") }

func maxLineW(s string) int {
	w := 0
	for _, l := range strings.Split(s, "\n") {
		w = max(w, textW(l))
	}
	return w
}

// smokeScanner is a deterministic offline fixture scanner (never touches real host sockets, browsers, or processes).
type smokeScanner struct {
	snap  Snapshot
	procs map[int]Process
}

func (s smokeScanner) Discover(context.Context) Snapshot { return s.snap }
func (s smokeScanner) Process(pid int) (Process, error) {
	p, ok := s.procs[pid]
	if !ok {
		return Process{}, errProcessGone
	}
	return p, nil
}

func newSmokeApp() *App {
	now := time.Date(2026, 11, 23, 12, 0, 0, 0, time.UTC)
	paneBirth := Birth{PID: 100, BootID: "smoke-boot", StartKind: "darwin-epoch-microseconds", StartValue: "1000"}
	agentBirth := Birth{PID: 200, BootID: "smoke-boot", StartKind: "darwin-epoch-microseconds", StartValue: "2000"}
	webBirth := Birth{PID: 301, BootID: "smoke-boot", StartKind: "darwin-epoch-microseconds", StartValue: "3000"}
	apiBirth := Birth{PID: 302, BootID: "smoke-boot", StartKind: "darwin-epoch-microseconds", StartValue: "4000"}

	procs := map[int]Process{
		100: {Birth: paneBirth, Parent: 1, Command: "zsh", CWD: "/srv/web", CWDStatus: "available"},
		200: {Birth: agentBirth, Parent: 100, Command: "claude", CWD: "/srv/web", CWDStatus: "available"},
		301: {Birth: webBirth, Parent: 200, Command: "vite", CWD: "/srv/web", CWDStatus: "available"},
		302: {Birth: apiBirth, Parent: 1, Command: "postgres", CWD: "/var/db", CWDStatus: "available"},
	}

	snap := Snapshot{At: now, Complete: true}
	snap.add(procs[301], []Endpoint{
		{Transport: "tcp", Family: "ipv4", Address: "127.0.0.1", Port: 5173},
		{Transport: "udp", Family: "ipv4", Address: "0.0.0.0", Port: 5353},
	})
	snap.add(procs[302], []Endpoint{
		{Transport: "tcp", Family: "ipv6", Address: "::1", Port: 5432},
	})
	snap.sort()

	meta := metadata{
		Namespace: "tuios/smoke",
		Panes: []paneMetadata{{
			Window:       "pane-1",
			Session:      "dev",
			PaneProcess:  &processesBirth{Birth: paneBirth},
			AgentProcess: &agentProcess{Birth: agentBirth, Harness: "claude", Source: "hook-lineage"},
		}},
		Projects: map[string]string{"pane-1": "webapp"},
	}

	a := newApp(strings.NewReader(""), io.Discard, io.Discard,
		smokeScanner{snap: snap, procs: procs},
		func(context.Context) metadata { return meta },
		func(context.Context, string) error { return nil },
	)
	a.killer = func(context.Context, Service, syscall.Signal) error { return nil }
	a.clipboard = func(string) error { return nil }
	return a
}

func runSmoke(out io.Writer, dump bool) error {
	a := newSmokeApp()
	u := newUI(a, UIConfig{LoadOnOpen: true, Provenance: true})
	sh, initCmd := newShell(u)
	d := newDriver(sh, initCmd, 120, 32)

	page := func() Page { return pageOf(sh.State) }
	frame := func() string { return plain(sh.View().Content) }

	var results []string
	fails := 0
	check := func(name string, ok bool) {
		mark := "ok  "
		if !ok {
			mark, fails = "FAIL", fails+1
		}
		results = append(results, mark+" "+name)
	}

	f := frame()
	check("frame is 120x32", len(strings.Split(f, "\n")) == 32 && maxLineW(f) <= 120)
	check("initial async load populated endpoints", page().Loaded && len(page().Snapshot.Endpoints) == 3 && len(page().Grid.Rows) == 3)
	check("markdown detail pane renders focused endpoint", page().Detail && strings.Contains(f, "vite") && strings.Contains(f, "Provenance"))

	d.keys("j")
	pg := page()
	ent, ok := pg.focusedEntry()
	check("j moves to second endpoint (udp 5353)", ok && ent.Endpoint.Port == 5353)

	d.keys("/")
	d.typeText("postx")
	check("/ filters while typing", page().Typing && len(page().Grid.Rows) == 0)
	d.keys("backspace")
	check("backspace refines filter to postgres", page().Query == "post" && len(page().Grid.Rows) == 1)
	d.keys("ctrl+a", "ctrl+k")
	check("readline ctrl+a ctrl+k clears filter", page().Query == "" && len(page().Grid.Rows) == 3)
	d.typeText("vite")
	d.keys("enter")
	check("enter keeps filter in normal mode", !page().Typing && page().Query == "vite" && len(page().Grid.Rows) == 2)
	d.keys("esc")
	check("esc clears filter", page().Query == "" && len(page().Grid.Rows) == 3)

	d.keys("o")
	check("o cycles sort to program", page().Sort == "program")
	d.keys("O")
	check("O reverses sort", page().Desc)
	d.keys("O")
	// Cycle sort back to port
	for range len(sortKeys) - 1 {
		d.keys("o")
	}
	check("sort cycles back to port", page().Sort == "port")

	d.keys("g", "b")
	check("g b groups by transport", page().Grid.GroupField == "transport")
	for range len(groupKeys) - 1 {
		d.keys("g", "b")
	}
	check("g b cycles back to ungrouped", page().Grid.GroupField == "")

	d.keys("g", "g")
	d.keys("y")
	check("y yanks focused endpoint URL", strings.Contains(page().Status, "yanked http://127.0.0.1:5173/"))

	d.keys("w")
	check("w opens scheme form modal for TCP endpoint", len(sh.State.Modals) == 1 && sh.State.Modals[0].ID == modalForm)
	d.keys("enter")
	check("submitting scheme opens URL confirmation modal", len(sh.State.Modals) == 1 && sh.State.Modals[0].ID == modalConfirm && strings.Contains(frame(), "http://127.0.0.1:5173/"))
	d.keys("esc")
	check("esc cancels open confirmation", len(sh.State.Modals) == 0)

	d.keys("d", "d")
	check("d d opens kill confirmation modal", len(sh.State.Modals) == 1 && sh.State.Modals[0].ID == modalConfirm && strings.Contains(frame(), "SIGTERM"))
	d.keys("n")
	check("n cancels kill confirmation", len(sh.State.Modals) == 0)

	d.keys(":")
	check(": opens command palette", len(sh.State.Modals) == 1 && sh.State.Modals[0].ID == modalPalette)
	d.keys("esc", "?")
	check("? opens help overlay", len(sh.State.Modals) == 1 && strings.Contains(frame(), "endpoint.open"))
	d.keys("esc")

	d.keys("g", "t")
	check("g t cycles theme", page().ThemeIdx == 1)
	d.keys("g", "d")
	check("g d cycles density", page().Density == ui.DensityCompact)
	d.keys("g", "t", "g", "t", "g", "d", "g", "d")

	if dump {
		f = frame()
		for _, line := range strings.Split(f, "\n") {
			fmt.Fprintln(out, strings.TrimRight(line, " "))
		}
		fmt.Fprintln(out)
	}
	for _, r := range results {
		fmt.Fprintln(out, r)
	}
	fmt.Fprintf(out, "smoke: %d/%d checks passed · %d endpoints · %d renders\n", len(results)-fails, len(results), len(page().Snapshot.Endpoints), sh.Renders)
	if fails > 0 {
		return &oden.ExitError{Code: 1, Err: fmt.Errorf("smoke: %d check(s) failed", fails)}
	}
	return nil
}
