package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"syscall"
	"time"
)

// App owns discovery dependencies and the last snapshot.
// A CLI call collects a fresh snapshot on first use; the TUI keeps the snapshot
// it last landed and replaces it only through service.refresh.
type App struct {
	in          io.Reader
	out, errOut io.Writer
	scan        scanner
	metadata    func(context.Context) metadata
	opener      func(context.Context, string) error
	killer      func(context.Context, Service, syscall.Signal) error
	clipboard   func(string) error

	snapshot   Snapshot
	loaded     bool
	loadOnOpen bool
	provenance bool
}

func newApp(
	in io.Reader,
	out, errOut io.Writer,
	scan scanner,
	meta func(context.Context) metadata,
	opener func(context.Context, string) error,
) *App {
	return &App{
		in:         in,
		out:        out,
		errOut:     errOut,
		scan:       scan,
		metadata:   meta,
		opener:     opener,
		killer:     killProcess,
		clipboard:  copyToClipboard,
		loadOnOpen: true,
		provenance: true,
	}
}

func (a *App) collect(ctx context.Context, old Snapshot, provenance bool) Snapshot {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	next := a.scan.Discover(ctx)
	var meta metadata
	if provenance && a.metadata != nil {
		meta = a.metadata(ctx)
		enrich(&next, meta, a.scan.Process)
	}
	next = reconcile(old, next, provenance)
	if provenance && a.metadata != nil {
		refreshRetainedContext(&next, meta)
	}
	return next
}

func (a *App) apply(s Snapshot) {
	a.snapshot, a.loaded = s, true
}

// current returns the loaded snapshot, discovering once if not yet loaded.
func (a *App) current(ctx context.Context) (Snapshot, error) {
	if !a.loaded {
		a.apply(a.collect(ctx, Snapshot{}, a.provenance))
	}
	return a.snapshot, nil
}

func (a *App) summary() map[string]any {
	return map[string]any{
		"observed_at": a.snapshot.At.Format(time.RFC3339),
		"complete":    a.snapshot.Complete,
		"problems":    nonNil(a.snapshot.Problems),
		"restricted":  a.snapshot.Restricted,
		"services":    len(a.snapshot.Services),
		"endpoints":   len(a.snapshot.Endpoints),
	}
}

func nonNil(s []string) []string {
	if s == nil {
		return []string{}
	}
	return s
}

func (s Snapshot) service(id string) (Service, bool) {
	for _, svc := range s.Services {
		if svc.ID == id {
			return svc, true
		}
	}
	return Service{}, false
}

func (s Snapshot) endpoint(id string) (Service, Endpoint, error) {
	for _, e := range s.Endpoints {
		if e.ID == id {
			svc, ok := s.service(e.Service)
			if !ok {
				break
			}
			return svc, e, nil
		}
	}
	return Service{}, Endpoint{}, fmt.Errorf("endpoint %q is not present; list endpoints or refresh", id)
}

func (a *App) validateAndOpen(ctx context.Context, svc Service, e Endpoint, scheme string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	target, err := validatedURL(ctx, svc, e, scheme, a.scan)
	if err != nil {
		return "", err
	}
	if a.opener == nil {
		return "", errors.New("no browser opener configured")
	}
	if err := a.opener(ctx, target); err != nil {
		return "", err
	}
	return target, nil
}

func (a *App) validateAndKill(ctx context.Context, svc Service, sig syscall.Signal) error {
	if svc.Stale {
		return errors.New("selected service is stale; refresh successfully before signalling")
	}
	if !svc.Verified() {
		return errors.New("selected service has no verified process birth")
	}
	now, err := a.scan.Process(svc.PID)
	if err != nil || now.Birth != svc.Birth {
		return errors.New("selected process exited or changed identity")
	}
	if a.killer == nil {
		return errors.New("no process signaller configured")
	}
	return a.killer(ctx, svc, sig)
}

func killProcess(_ context.Context, svc Service, sig syscall.Signal) error {
	proc, err := os.FindProcess(svc.PID)
	if err != nil {
		return err
	}
	return proc.Signal(sig)
}

func parseSignal(name string) (syscall.Signal, error) {
	s := strings.ToUpper(strings.TrimSpace(name))
	s = strings.TrimPrefix(s, "SIG")
	switch s {
	case "", "TERM":
		return syscall.SIGTERM, nil
	case "INT":
		return syscall.SIGINT, nil
	case "HUP":
		return syscall.SIGHUP, nil
	case "KILL":
		return syscall.SIGKILL, nil
	default:
		return 0, fmt.Errorf("unsupported signal %q (use TERM, INT, HUP, or KILL)", name)
	}
}

func copyToClipboard(text string) error {
	var cmd *exec.Cmd
	switch runtime.GOOS {
	case "darwin":
		cmd = exec.Command("pbcopy")
	case "linux":
		if _, err := exec.LookPath("wl-copy"); err == nil {
			cmd = exec.Command("wl-copy")
		} else if _, err := exec.LookPath("xclip"); err == nil {
			cmd = exec.Command("xclip", "-selection", "clipboard")
		} else if _, err := exec.LookPath("xsel"); err == nil {
			cmd = exec.Command("xsel", "--clipboard", "--input")
		} else {
			return errors.New("no clipboard utility found (wl-copy, xclip, or xsel)")
		}
	default:
		return fmt.Errorf("clipboard unsupported on %s", runtime.GOOS)
	}
	cmd.Stdin = strings.NewReader(text)
	return cmd.Run()
}

func endpointLabel(e Endpoint) string {
	host := e.Address
	if strings.Contains(host, ":") {
		host = "[" + host + "]"
	}
	return e.Transport + " " + host + ":" + strconv.Itoa(int(e.Port))
}

func endpointYankText(e Endpoint) string {
	if e.Transport == "tcp" {
		if u, err := browserURL(e, "http"); err == nil {
			return u
		}
	}
	return endpointLabel(e)
}

func shortRef(ref string) string {
	if i := strings.LastIndex(ref, "/"); i >= 0 && i+1 < len(ref) {
		return ref[i+1:]
	}
	return ref
}

func originCells(svc Service) (pane, agent, project string) {
	if svc.Origin == nil {
		return "unknown", "unknown", "unknown"
	}
	pane, agent, project = shortRef(svc.Origin.Pane), "unknown", "unknown"
	if svc.Origin.Harness != "" {
		agent = svc.Origin.Harness
	}
	if svc.Origin.Project != "" {
		project = shortRef(svc.Origin.Project)
	}
	return pane, agent, project
}

func endpointData(s Snapshot, svc Service, e Endpoint) map[string]any {
	d := serviceData(s, svc)
	delete(d, "endpoints")
	d["id"], d["service"] = e.ID, svc.ID
	d["label"] = svc.Command + " " + endpointLabel(e)
	d["transport"], d["family"], d["address"], d["port"], d["status"] = e.Transport, e.Family, e.Address, int(e.Port), e.Status
	if e.Transport == "tcp" {
		u, _ := browserURL(e, "http")
		d["url_hint"] = strings.TrimPrefix(u, "http://") + " (choose http or https when opening)"
	} else {
		d["url_hint"] = "not openable: UDP bound socket"
	}
	return d
}

func serviceData(s Snapshot, svc Service) map[string]any {
	d := map[string]any{
		"id":                   svc.ID,
		"label":                svc.Command,
		"program":              svc.Command,
		"pid":                  svc.PID,
		"cwd":                  svc.CWD,
		"cwd_status":           svc.CWDStatus,
		"identity_status":      svc.IdentityStatus,
		"stale":                svc.Stale,
		"observed_at":          svc.ObservedAt.Format(time.RFC3339),
		"provenance_status":    svc.ProvenanceStatus,
		"scan_complete":        s.Complete,
		"scan_restricted":      s.Restricted,
		"scan_problems":        strings.Join(s.Problems, "; "),
		"origin_pane":          "unknown",
		"origin_agent":         "unknown",
		"origin_harness":       "unknown",
		"origin_project":       "unknown",
		"current_pane":         svc.Current.Pane,
		"current_project":      svc.Current.Project,
		"current_conversation": svc.Current.Conversation,
		"current_status":       svc.Current.Status,
	}
	if svc.Verified() {
		d["birth"] = map[string]any{
			"boot_id":     svc.BootID,
			"start_kind":  svc.StartKind,
			"start_value": svc.StartValue,
		}
	}
	if o := svc.Origin; o != nil {
		d["origin_pane"] = o.Pane
		d["origin_source"] = o.Source
		d["origin_observed_at"] = o.At.Format(time.RFC3339)
		if o.Agent != "" {
			d["origin_agent"] = o.Agent
			d["origin_harness"] = o.Harness
		}
		if o.Project != "" {
			d["origin_project"] = o.Project
		}
	}
	var eps []string
	for _, e := range s.Endpoints {
		if e.Service == svc.ID {
			eps = append(eps, endpointLabel(e))
		}
	}
	sort.Strings(eps)
	d["endpoints"] = eps
	return d
}

func cwdDisplay(svc Service) string {
	if svc.CWDStatus == "available" && svc.CWD != "" {
		return svc.CWD
	}
	if svc.CWDStatus != "" {
		return "(" + svc.CWDStatus + ")"
	}
	return "(unavailable)"
}

func endpointMarkdown(s Snapshot, svc Service, e Endpoint) string {
	var b strings.Builder
	title := svc.Command
	if svc.Stale {
		title = "(stale) " + title
	}
	fmt.Fprintf(&b, "# %s · %s\n\n", title, endpointLabel(e))
	if svc.Stale {
		b.WriteString("> **Stale** — retained from an earlier scan after an incomplete refresh; press `r` to refresh before opening or signalling.\n\n")
	}

	b.WriteString("## Endpoint\n\n")
	fmt.Fprintf(&b, "- **Transport:** `%s` (%s)\n", e.Transport, e.Family)
	fmt.Fprintf(&b, "- **Address:** `%s:%d`\n", e.Address, e.Port)
	fmt.Fprintf(&b, "- **State:** `%s`\n", e.Status)
	if e.Transport == "tcp" {
		if u, err := browserURL(e, "http"); err == nil {
			fmt.Fprintf(&b, "- **URL Hint:** `%s` _(choose http or https when opening with `w`)_\n", strings.TrimPrefix(u, "http://"))
		}
	} else {
		b.WriteString("- **URL Hint:** _not openable (UDP bound socket)_\n")
	}
	fmt.Fprintf(&b, "- **ID:** `%s`\n", e.ID)

	b.WriteString("\n## Process\n\n")
	fmt.Fprintf(&b, "- **Program:** `%s`\n", svc.Command)
	fmt.Fprintf(&b, "- **PID:** `%d`\n", svc.PID)
	fmt.Fprintf(&b, "- **CWD:** `%s` _(%s)_\n", cwdDisplay(svc), svc.CWDStatus)
	fmt.Fprintf(&b, "- **Identity:** `%s`\n", svc.IdentityStatus)
	if svc.Verified() {
		fmt.Fprintf(&b, "- **Birth:** `%s` · `%s=%s`\n", svc.BootID, svc.StartKind, svc.StartValue)
	}
	if !svc.ObservedAt.IsZero() {
		fmt.Fprintf(&b, "- **Observed:** `%s`\n", svc.ObservedAt.Format(time.RFC3339))
	}

	// Sibling endpoints on this same process.
	var siblings []string
	for _, other := range s.Endpoints {
		if other.Service == svc.ID && other.ID != e.ID {
			siblings = append(siblings, endpointLabel(other))
		}
	}
	if len(siblings) > 0 {
		sort.Strings(siblings)
		fmt.Fprintf(&b, "- **Other Endpoints:** `%s`\n", strings.Join(siblings, "`, `"))
	}

	b.WriteString("\n## Provenance\n\n")
	fmt.Fprintf(&b, "- **Status:** %s\n", svc.ProvenanceStatus)
	if o := svc.Origin; o != nil {
		fmt.Fprintf(&b, "- **Origin Pane:** `%s`\n", o.Pane)
		if o.Harness != "" {
			fmt.Fprintf(&b, "- **Origin Agent:** `%s` (`%s`)\n", o.Harness, o.Agent)
		} else {
			b.WriteString("- **Origin Agent:** unknown\n")
		}
		if o.Project != "" {
			fmt.Fprintf(&b, "- **Origin Project:** `%s`\n", o.Project)
		} else {
			b.WriteString("- **Origin Project:** unknown\n")
		}
		fmt.Fprintf(&b, "- **Origin Source:** `%s` (%s)\n", o.Source, o.At.Format(time.RFC3339))
	} else {
		b.WriteString("- **Origin Pane:** unknown\n")
		b.WriteString("- **Origin Agent:** unknown\n")
		b.WriteString("- **Origin Project:** unknown\n")
	}
	if svc.Current.Pane != "" || svc.Current.Status != "" {
		if svc.Current.Pane != "" {
			fmt.Fprintf(&b, "- **Current Pane:** `%s`\n", svc.Current.Pane)
		}
		if svc.Current.Project != "" {
			fmt.Fprintf(&b, "- **Current Project:** `%s`\n", svc.Current.Project)
		}
		if svc.Current.Conversation != "" {
			fmt.Fprintf(&b, "- **Current Conversation:** `%s`\n", svc.Current.Conversation)
		}
		if svc.Current.Status != "" {
			fmt.Fprintf(&b, "- **Current Context:** %s\n", svc.Current.Status)
		}
	}

	if !s.Complete || s.Restricted > 0 {
		b.WriteString("\n## Scan Notes\n\n")
		fmt.Fprintf(&b, "- **Complete:** `%v`\n", s.Complete)
		if s.Restricted > 0 {
			fmt.Fprintf(&b, "- **Restricted Processes:** %d _(not readable by this user)_\n", s.Restricted)
		}
		for _, prob := range s.Problems {
			fmt.Fprintf(&b, "- **Problem:** %s\n", prob)
		}
	}

	return strings.TrimRight(b.String(), "\n")
}
