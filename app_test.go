package main

import (
	"bytes"
	"context"
	"encoding/json"
	"strings"
	"syscall"
	"testing"
)

// testApp runs the real CLI app over a fixture host, with its config under a
// temp dir so no owner settings are read and no real browser/process/clipboard
// actions occur.
func testApp(t *testing.T, f fixtureScanner, meta func(context.Context) metadata, opened *[]string) (*App, *bytes.Buffer) {
	t.Helper()
	dir := t.TempDir()
	t.Setenv("HOME", dir)
	t.Setenv("XDG_CONFIG_HOME", dir+"/config")
	t.Setenv("XDG_STATE_HOME", dir+"/state")
	t.Setenv("XDG_DATA_HOME", dir+"/data")
	var out, errOut bytes.Buffer
	opener := func(_ context.Context, url string) error {
		if opened != nil {
			*opened = append(*opened, url)
		}
		return nil
	}
	a := newApp(strings.NewReader(""), &out, &errOut, f, meta, opener)
	a.killer = func(context.Context, Service, syscall.Signal) error { return nil }
	a.clipboard = func(string) error { return nil }
	return a, &out
}

func twoPortService() (fixtureScanner, Service, Endpoint, Endpoint, Endpoint) {
	birth := Birth{PID: 40, BootID: "boot", StartKind: "linux-ticks", StartValue: "10"}
	svc := Service{ID: birth.Key(), Process: Process{Birth: birth, Command: "server", CWD: "/srv", CWDStatus: "available"}, IdentityStatus: "verified"}
	a := Endpoint{ID: svc.ID + "/tcp/ipv4/127.0.0.1/8080", Service: svc.ID, Transport: "tcp", Family: "ipv4", Address: "127.0.0.1", Port: 8080, Status: "listen"}
	b := Endpoint{ID: svc.ID + "/tcp/ipv6/::/9090", Service: svc.ID, Transport: "tcp", Family: "ipv6", Address: "::", Port: 9090, Status: "listen"}
	u := Endpoint{ID: svc.ID + "/udp/ipv4/0.0.0.0/5353", Service: svc.ID, Transport: "udp", Family: "ipv4", Address: "0.0.0.0", Port: 5353, Status: "bound"}
	f := fixtureScanner{snapshot: Snapshot{Complete: true, Services: []Service{svc}, Endpoints: []Endpoint{a, b, u}}, process: svc.Process}
	return f, svc, a, b, u
}

func noMetadata(t *testing.T) func(context.Context) metadata {
	return func(context.Context) metadata { t.Helper(); t.Error("metadata read"); return metadata{} }
}

// Opening the second port of a multi-port process opens that port, never
// the process's first one; UDP and unknown endpoints are refused.
func TestOpenUsesTheSelectedEndpoint(t *testing.T) {
	f, _, _, b, u := twoPortService()
	var opened []string
	a, _ := testApp(t, f, func(context.Context) metadata { return metadata{Problem: "no daemon"} }, &opened)
	if err := a.RunCLI([]string{"endpoint", "open", b.ID, "http", "--yes"}); err != nil {
		t.Fatal(err)
	}
	if len(opened) != 1 || opened[0] != "http://[::1]:9090/" {
		t.Fatalf("opened %v, want the selected IPv6 endpoint", opened)
	}
	for _, args := range [][]string{
		{"endpoint", "open", u.ID, "http", "--yes"},
		{"endpoint", "open", "missing/tcp/ipv4/127.0.0.1/1", "http", "--yes"},
		{"endpoint", "open", b.ID, "--yes"},
		{"open", u.ID, "https", "--yes"},
	} {
		if err := a.RunCLI(args); err == nil {
			t.Errorf("%v opened", args)
		}
	}
	if len(opened) != 1 {
		t.Fatalf("a refused request reached the opener: %v", opened)
	}
}

// A process that changed birth between listing and opening is refused,
// even though its PID and port are the same.
func TestOpenRefusesAReplacedProcess(t *testing.T) {
	f, _, a8080, _, _ := twoPortService()
	var opened []string
	a, _ := testApp(t, f, func(context.Context) metadata { return metadata{} }, &opened)
	if _, err := a.current(context.Background()); err != nil {
		t.Fatal(err)
	}
	f.process.StartValue = "11"
	a.scan = f
	if err := a.RunCLI([]string{"endpoint", "open", a8080.ID, "http", "--yes"}); err == nil || len(opened) != 0 {
		t.Fatalf("replacement opened: err=%v opened=%v", err, opened)
	}
}

// --no-provenance makes no metadata call and says so on each row.
func TestProvenanceSettingOff(t *testing.T) {
	f, _, _, _, _ := twoPortService()
	var opened []string
	a, out := testApp(t, f, noMetadata(t), &opened)
	if err := a.RunCLI([]string{"endpoint", "list", "--no-provenance", "--json"}); err != nil {
		t.Fatal(err)
	}
	var rows []map[string]any
	if err := json.Unmarshal(out.Bytes(), &rows); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	if len(rows) != 3 {
		t.Fatalf("rows = %d, want one per endpoint", len(rows))
	}
	for _, r := range rows {
		if r["provenance_status"] != "disabled" || r["origin_pane"] != "unknown" {
			t.Fatalf("row with provenance off: %v", r)
		}
	}
}

// An unreachable TUIOS leaves every row listed, with provenance unknown and
// the reason, never an empty listing.
func TestMissingProducerKeepsRowsUnknown(t *testing.T) {
	f, _, _, _, _ := twoPortService()
	var opened []string
	a, out := testApp(t, f, func(context.Context) metadata { return metadata{Problem: "mtm agent scan: not running"} }, &opened)
	if err := a.RunCLI([]string{"list", "--json"}); err != nil {
		t.Fatal(err)
	}
	var rows []map[string]any
	if err := json.Unmarshal(out.Bytes(), &rows); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	if len(rows) != 3 {
		t.Fatalf("rows = %d, want 3", len(rows))
	}
	if !strings.Contains(out.String(), "unknown: mtm agent scan: not running") {
		t.Fatalf("listing hid provenance reason: %s", out)
	}
}

func TestPaneProjects(t *testing.T) {
	got, err := paneProjects([]byte(`[{"id":"w1","label":"a","project":"p1"},{"id":"pane/w2","data":{"project":"p2"}},{"id":"w3","project":""}]`))
	if err != nil || len(got) != 2 || got["w1"] != "p1" || got["w2"] != "p2" {
		t.Fatalf("projects = %v, %v", got, err)
	}
	if _, err := paneProjects([]byte(`{"error":"x"}`)); err == nil {
		t.Fatal("non-row answer accepted")
	}
}

func TestPortsAndShowResolveByPort(t *testing.T) {
	f, _, _, _, _ := twoPortService()
	a, out := testApp(t, f, func(context.Context) metadata { return metadata{} }, nil)
	if err := a.RunCLI([]string{"ports", "--transport", "tcp", "--json"}); err != nil {
		t.Fatal(err)
	}
	var ports []map[string]any
	if err := json.Unmarshal(out.Bytes(), &ports); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	if len(ports) != 2 {
		t.Fatalf("tcp ports = %d, want 2", len(ports))
	}
	out.Reset()
	if err := a.RunCLI([]string{"show", "8080", "--json"}); err != nil {
		t.Fatal(err)
	}
	var detail map[string]any
	if err := json.Unmarshal(out.Bytes(), &detail); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	if int(detail["port"].(float64)) != 8080 {
		t.Fatalf("show 8080 returned port %v", detail["port"])
	}
}

func TestKillValidatesBirthBeforeSignalling(t *testing.T) {
	f, svc, _, _, _ := twoPortService()
	a, out := testApp(t, f, func(context.Context) metadata { return metadata{} }, nil)
	var killed []int
	a.killer = func(_ context.Context, s Service, sig syscall.Signal) error {
		killed = append(killed, s.PID)
		if sig != syscall.SIGTERM {
			t.Errorf("got signal %v, want SIGTERM", sig)
		}
		return nil
	}
	if err := a.RunCLI([]string{"kill", svc.ID, "--yes", "--json"}); err != nil {
		t.Fatal(err)
	}
	if len(killed) != 1 || killed[0] != svc.PID {
		t.Fatalf("killed = %v, want [%d]", killed, svc.PID)
	}
	// Mutated birth must be refused.
	out.Reset()
	f.process.StartValue = "999"
	a.scan = f
	if err := a.RunCLI([]string{"kill", svc.ID, "--yes"}); err == nil {
		t.Fatal("mutated birth was signalled")
	}
}

func TestExtensionProtocolAndBindingsCheck(t *testing.T) {
	f, _, _, _, _ := twoPortService()
	a, out := testApp(t, f, func(context.Context) metadata { return metadata{} }, nil)

	if err := a.RunCLI([]string{"binding", "check", "--json"}); err != nil {
		t.Fatalf("binding check failed: %v\n%s", err, out.String())
	}
	var report struct {
		OK       bool `json:"ok"`
		Errors   int  `json:"errors"`
		Warnings int  `json:"warnings"`
	}
	if err := json.Unmarshal(out.Bytes(), &report); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	if !report.OK || report.Errors != 0 {
		t.Fatalf("binding check report = %+v", report)
	}

	out.Reset()
	if err := a.RunCLI([]string{"catalog"}); err != nil {
		t.Fatalf("catalog failed: %v", err)
	}
	if !strings.Contains(out.String(), `"services.service"`) || !strings.Contains(out.String(), `"services.endpoint"`) {
		t.Fatalf("catalog missing expected schemas: %s", out)
	}

	out.Reset()
	if err := a.RunCLI([]string{"query", "--kind", "services.service", "server"}); err != nil {
		t.Fatalf("query failed: %v", err)
	}
	if !strings.Contains(out.String(), `"services.service"`) {
		t.Fatalf("query output missing services.service: %s", out)
	}

	out.Reset()
	if err := a.RunCLI([]string{"query", "--kind", "services.endpoint", "8080"}); err != nil {
		t.Fatalf("endpoint query failed: %v", err)
	}
	if !strings.Contains(out.String(), `"services.endpoint"`) {
		t.Fatalf("endpoint query output missing services.endpoint: %s", out)
	}

	out.Reset()
	if err := a.RunCLI([]string{"inspect", "actions", "--json"}); err != nil {
		t.Fatalf("inspect actions failed: %v", err)
	}
	if !strings.Contains(out.String(), `"endpoint.open"`) || !strings.Contains(out.String(), `"input.kill.word.back"`) {
		t.Fatalf("inspect actions missing expected specs: %s", out)
	}

	out.Reset()
	if err := a.RunCLI([]string{"--version"}); err != nil {
		t.Fatalf("--version failed: %v", err)
	}
	if !strings.Contains(out.String(), "o-services "+version) {
		t.Fatalf("unexpected version output: %s", out)
	}

	out.Reset()
	if err := a.RunCLI([]string{"--smoke"}); err != nil {
		t.Fatalf("--smoke failed: %v\n%s", err, out.String())
	}
	if !strings.Contains(out.String(), "checks passed") {
		t.Fatalf("unexpected smoke output: %s", out)
	}
}
