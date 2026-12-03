package main

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"time"

	"ofam.dev/ochazuke/cli"
	"ofam.dev/ochazuke/core"
	"ofam.dev/oden"
)

// RunCLI builds the uniform Ochazuke v2 / Oden v2 CLI app and executes args.
func (a *App) RunCLI(args []string) error {
	app := a.newOdenApp(args)
	return app.Run(context.Background())
}

func (a *App) newOdenApp(args []string) *oden.App {
	info := cli.AppInfo{
		Name:         "o-services",
		Version:      Version,
		Summary:      "List local listening TCP/UDP services with birth-qualified identity and TUIOS provenance",
		Modes:        func() []core.Mode { return tuiModes },
		Bindings:     func() []core.Binding { return defaultBindings() },
		Specs:        func() []core.CommandSpec { return commandSpecs() },
		ExportConfig: a.exportConfig,
		RunTUI:       a.runTUIFromCLI,
		RunSmoke:     runSmoke,
		Manifest:     servicesManifest(),
		Capabilities: &oden.Capabilities{
			Name:         "o-services",
			Version:      Version,
			Summary:      "Local listening services and bound ports with birth-qualified identity and TUIOS provenance",
			Capabilities: []string{"query", "catalog", "tui"},
		},
		Query: a.servicesQuery,
	}

	app := cli.NewApp(info, args, oden.WithStdio(a.in, a.out, a.errOut))

	app.Add(
		a.cmdList(),
		a.cmdPorts(),
		a.cmdShow(),
		a.cmdOpen(),
		a.cmdKill(),
		a.cmdRefresh(),
		a.cmdEndpoint(),
		a.cmdService(),
		a.cmdTUI(),
	)

	app.HelpText = `o-services — local listening TCP/UDP services with birth-qualified identity and provenance

Usage:
  o-services [tui|view] [--no-load] [--no-provenance]
  o-services list [--services] [--transport tcp|udp] [--port N] [--no-provenance] [--json]
  o-services ports [--transport tcp|udp] [--no-provenance] [--json]
  o-services show ID [--no-provenance] [--json]
  o-services open ID http|https [--yes] [--no-provenance] [--json]
  o-services kill ID [--signal TERM|INT|HUP|KILL] [--yes] [--json]
  o-services refresh [--no-provenance] [--json]
  o-services endpoint list|show|open ...
  o-services service list|show|refresh|kill ...

Notes:
  list, ports, and show discover the current state on every call; nothing is cached between calls.
  open ID http|https asks before opening (--yes accepts) and revalidates process birth and socket first.
  Provenance is unknown unless TUIOS proves the process descends from a pane (pane_process) or agent (agent_process).
`
	return app
}

// --- extension protocol: manifest + query + config export -------------------------

func servicesManifest() *oden.ExtManifest {
	return &oden.ExtManifest{
		Name:    "o-services",
		Version: Version,
		Schemas: []oden.ExtSchema{
			{
				Kind:           "services.service",
				Title:          "Service",
				Plural:         "Services",
				DefaultColumns: []string{"program", "pid", "endpoints", "cwd", "provenance_status"},
				SummaryField:   "program",
				UniqueFields:   []string{"id"},
				Fields: []oden.ExtField{
					{Name: "id", Type: "string", Required: true, Description: "Birth-qualified service ID"},
					{Name: "program", Type: "string", Required: true, Description: "Kernel short process name"},
					{Name: "pid", Type: "int", Required: true, Description: "Process ID"},
					{Name: "endpoints", Type: "list", Description: "Listening TCP and bound UDP endpoints"},
					{Name: "cwd", Type: "string", Description: "Process working directory"},
					{Name: "cwd_status", Type: "string", Description: "Whether cwd was readable"},
					{Name: "identity_status", Type: "string", Description: "verified or unavailable"},
					{Name: "stale", Type: "bool", Description: "Retained from an earlier scan after incomplete refresh"},
					{Name: "observed_at", Type: "string", Description: "Observation timestamp (RFC 3339)"},
					{Name: "provenance_status", Type: "string", Description: "Provenance verification status"},
					{Name: "origin_pane", Type: "string", Description: "Verified origin TUIOS pane"},
					{Name: "origin_agent", Type: "string", Description: "Verified origin agent process"},
					{Name: "origin_harness", Type: "string", Description: "Verified origin agent harness"},
					{Name: "origin_project", Type: "string", Description: "Verified origin mtm project"},
				},
			},
			{
				Kind:           "services.endpoint",
				Title:          "Endpoint",
				Plural:         "Endpoints",
				DefaultColumns: []string{"program", "pid", "transport", "address", "port", "cwd", "origin_pane"},
				SummaryField:   "label",
				UniqueFields:   []string{"id"},
				Fields: []oden.ExtField{
					{Name: "id", Type: "string", Required: true, Description: "Endpoint ID"},
					{Name: "service", Type: "string", Required: true, Description: "Owning service ID"},
					{Name: "program", Type: "string", Required: true, Description: "Kernel short process name"},
					{Name: "pid", Type: "int", Required: true, Description: "Process ID"},
					{Name: "transport", Type: "string", Required: true, Description: "tcp or udp"},
					{Name: "family", Type: "string", Description: "ipv4 or ipv6"},
					{Name: "address", Type: "string", Description: "Local bound address"},
					{Name: "port", Type: "int", Required: true, Description: "Local port number"},
					{Name: "status", Type: "string", Description: "listen or bound"},
					{Name: "url_hint", Type: "string", Description: "Browser URL hint for TCP endpoints"},
					{Name: "cwd", Type: "string", Description: "Process working directory"},
					{Name: "origin_pane", Type: "string", Description: "Verified origin TUIOS pane"},
					{Name: "origin_project", Type: "string", Description: "Verified origin mtm project"},
				},
			},
		},
		Commands: []oden.ExtCommand{
			{ID: "services.endpoint.list", Description: "List local listening TCP and bound UDP endpoints", Tags: []string{"read"}},
			{ID: "services.endpoint.show", Description: "Show one endpoint with process, cwd, and provenance", Tags: []string{"read"}},
			{ID: "services.endpoint.open", Description: "Open a TCP endpoint in the browser with explicit http or https scheme", Tags: []string{"write"}},
			{ID: "services.service.list", Description: "List processes with listening or bound sockets", Tags: []string{"read"}},
			{ID: "services.service.show", Description: "Show one service process with endpoints and provenance", Tags: []string{"read"}},
			{ID: "services.service.refresh", Description: "Discover local TCP listeners and bound UDP sockets again", Tags: []string{"read"}},
			{ID: "services.service.kill", Description: "Send a signal to a birth-verified service process", Tags: []string{"destructive"}},
		},
	}
}

func (a *App) servicesQuery(ctx context.Context, kind string, args []string) (oden.ExtQueryResult, error) {
	s, err := a.current(ctx)
	if err != nil {
		return oden.ExtQueryResult{}, err
	}
	needle := strings.ToLower(strings.TrimSpace(strings.Join(args, " ")))
	matches := func(hay ...string) bool {
		if needle == "" {
			return true
		}
		for _, h := range hay {
			if strings.Contains(strings.ToLower(h), needle) {
				return true
			}
		}
		return false
	}

	switch kind {
	case "", "services.service", "service":
		items := make([]oden.ExtRecord, 0, len(s.Services))
		for _, svc := range s.Services {
			d := serviceData(s, svc)
			eps, _ := d["endpoints"].([]string)
			pane, agent, project := originCells(svc)
			if !matches(svc.ID, svc.Command, strconv.Itoa(svc.PID), svc.CWD, strings.Join(eps, " "), pane, agent, project) {
				continue
			}
			items = append(items, oden.ExtRecord{
				Kind:   "services.service",
				ID:     svc.ID,
				Fields: d,
			})
		}
		return oden.ExtQueryResult{Items: items, Total: len(items)}, nil

	case "services.endpoint", "endpoint":
		items := make([]oden.ExtRecord, 0, len(s.Endpoints))
		for _, e := range s.Endpoints {
			svc, ok := s.service(e.Service)
			if !ok {
				continue
			}
			d := endpointData(s, svc, e)
			pane, agent, project := originCells(svc)
			if !matches(e.ID, svc.Command, strconv.Itoa(svc.PID), endpointLabel(e), strconv.Itoa(int(e.Port)), svc.CWD, pane, agent, project) {
				continue
			}
			items = append(items, oden.ExtRecord{
				Kind:   "services.endpoint",
				ID:     e.ID,
				Fields: d,
			})
		}
		return oden.ExtQueryResult{Items: items, Total: len(items)}, nil

	default:
		return oden.ExtQueryResult{}, fmt.Errorf("unknown kind %q (expected services.service or services.endpoint)", kind)
	}
}

func (a *App) exportConfig(jsonl bool) ([]byte, error) {
	cfg := map[string]any{
		"name":       "o-services",
		"version":    Version,
		"provenance": a.provenance,
		"loadOnOpen": a.loadOnOpen,
		"settings":   defaultSettings,
	}
	if jsonl {
		var b strings.Builder
		for _, k := range []string{"name", "version", "provenance", "loadOnOpen", "settings"} {
			line, err := json.Marshal(map[string]any{"key": k, "value": cfg[k]})
			if err != nil {
				return nil, err
			}
			b.Write(line)
			b.WriteByte('\n')
		}
		return []byte(b.String()), nil
	}
	return json.MarshalIndent(cfg, "", "  ")
}

// --- candidate resolution ---------------------------------------------------------

type endpointCandidate struct {
	Service  Service
	Endpoint Endpoint
}

func endpointCandidates(s Snapshot) []oden.Candidate {
	out := make([]oden.Candidate, 0, len(s.Endpoints))
	for _, e := range s.Endpoints {
		svc, ok := s.service(e.Service)
		if !ok {
			continue
		}
		out = append(out, oden.Candidate{
			ID:       e.ID,
			Title:    fmt.Sprintf("%s %s", svc.Command, endpointLabel(e)),
			Subtitle: fmt.Sprintf("pid %d · %s", svc.PID, cwdDisplay(svc)),
			Badges:   []string{e.Transport, strconv.Itoa(int(e.Port))},
			Data:     endpointCandidate{Service: svc, Endpoint: e},
		})
	}
	return out
}

func serviceCandidates(s Snapshot) []oden.Candidate {
	out := make([]oden.Candidate, 0, len(s.Services))
	for _, svc := range s.Services {
		d := serviceData(s, svc)
		eps, _ := d["endpoints"].([]string)
		out = append(out, oden.Candidate{
			ID:       svc.ID,
			Title:    fmt.Sprintf("%s (pid %d)", svc.Command, svc.PID),
			Subtitle: strings.Join(eps, ", "),
			Badges:   []string{strconv.Itoa(svc.PID)},
			Data:     svc,
		})
	}
	return out
}

func (a *App) resolveEndpoint(c *oden.Ctx, s Snapshot, query string) (Service, Endpoint, error) {
	if svc, e, err := s.endpoint(query); err == nil {
		return svc, e, nil
	}
	cand, err := c.Resolve(query, endpointCandidates(s), "endpoint")
	if err != nil {
		return Service{}, Endpoint{}, err
	}
	ec := cand.Data.(endpointCandidate)
	return ec.Service, ec.Endpoint, nil
}

func (a *App) resolveService(c *oden.Ctx, s Snapshot, query string) (Service, error) {
	if svc, ok := s.service(query); ok {
		return svc, nil
	}
	cand, err := c.Resolve(query, serviceCandidates(s), "service")
	if err != nil {
		return Service{}, err
	}
	return cand.Data.(Service), nil
}

// --- snapshot loading helper for CLI ----------------------------------------------

func (a *App) snapshotForCLI(ctx context.Context, noProvenance bool) (Snapshot, error) {
	if noProvenance {
		a.provenance = false
		a.loaded = false
	}
	return a.current(ctx)
}

func (a *App) writeEndpointsOutput(c *oden.Ctx, s Snapshot, format, transport string, portFilter int) error {
	transport = strings.ToLower(strings.TrimSpace(transport))
	var records []map[string]any
	var rows [][]string
	for _, e := range s.Endpoints {
		if transport != "" && e.Transport != transport {
			continue
		}
		if portFilter > 0 && int(e.Port) != portFilter {
			continue
		}
		svc, ok := s.service(e.Service)
		if !ok {
			continue
		}
		records = append(records, endpointData(s, svc, e))
		pane, agent, project := originCells(svc)
		prog := svc.Command
		if svc.Stale {
			prog = "(stale) " + prog
		}
		rows = append(rows, []string{
			prog,
			strconv.Itoa(svc.PID),
			endpointLabel(e),
			cwdDisplay(svc),
			pane,
			agent,
			project,
		})
	}
	if records == nil {
		records = []map[string]any{}
	}
	if format == "json" {
		return c.WriteJSON(records)
	}
	return c.WriteTable([]string{"program", "pid", "endpoint", "cwd", "pane", "agent", "project"}, rows)
}

func (a *App) writeServicesOutput(c *oden.Ctx, s Snapshot, format string) error {
	records := make([]map[string]any, 0, len(s.Services))
	rows := make([][]string, 0, len(s.Services))
	for _, svc := range s.Services {
		d := serviceData(s, svc)
		records = append(records, d)
		eps, _ := d["endpoints"].([]string)
		prog := svc.Command
		if svc.Stale {
			prog = "(stale) " + prog
		}
		rows = append(rows, []string{
			prog,
			strconv.Itoa(svc.PID),
			strings.Join(eps, ", "),
			cwdDisplay(svc),
			svc.ProvenanceStatus,
		})
	}
	if format == "json" {
		return c.WriteJSON(records)
	}
	return c.WriteTable([]string{"program", "pid", "endpoints", "cwd", "provenance"}, rows)
}

func (a *App) confirmCLI(c *oden.Ctx, prompt string) (bool, error) {
	if _, err := fmt.Fprintf(c.Stderr, "%s [y/N]: ", prompt); err != nil {
		return false, err
	}
	sc := bufio.NewScanner(c.Stdin)
	if !sc.Scan() {
		return false, sc.Err()
	}
	ans := strings.ToLower(strings.TrimSpace(sc.Text()))
	return ans == "y" || ans == "yes", nil
}

// --- CLI commands -----------------------------------------------------------------

func (a *App) cmdList() oden.Command {
	params := []oden.Parameter{
		{Name: "services", Type: "bool", Description: "Group by process (one row per service instead of per endpoint)"},
		{Name: "transport", Type: "string", Description: "Filter by transport (tcp or udp)"},
		{Name: "port", Type: "int", Description: "Filter by local port number"},
		{Name: "no-provenance", Type: "bool", Description: "Skip TUIOS/mtm provenance lookups"},
	}
	return oden.Command{
		Name:       "list",
		Aliases:    []string{"ls"},
		Summary:    "list local listening endpoints or services",
		Usage:      "[--services] [--transport tcp|udp] [--port N] [--no-provenance] [--json]",
		Parameters: params,
		Handle: func(c *oden.Ctx) error {
			p, err := c.Parse(params)
			if err != nil {
				return err
			}
			s, err := a.snapshotForCLI(c.Context, p.Bool("no-provenance"))
			if err != nil {
				return err
			}
			if p.Bool("services") {
				return a.writeServicesOutput(c, s, p.Format())
			}
			return a.writeEndpointsOutput(c, s, p.Format(), p.String("transport"), p.Int("port"))
		},
	}
}

func (a *App) cmdPorts() oden.Command {
	params := []oden.Parameter{
		{Name: "transport", Type: "string", Description: "Filter by transport (tcp or udp)"},
		{Name: "no-provenance", Type: "bool", Description: "Skip TUIOS/mtm provenance lookups"},
	}
	return oden.Command{
		Name:       "ports",
		Summary:    "list listening ports sorted by port number",
		Usage:      "[--transport tcp|udp] [--no-provenance] [--json]",
		Parameters: params,
		Handle: func(c *oden.Ctx) error {
			p, err := c.Parse(params)
			if err != nil {
				return err
			}
			s, err := a.snapshotForCLI(c.Context, p.Bool("no-provenance"))
			if err != nil {
				return err
			}
			transport := strings.ToLower(strings.TrimSpace(p.String("transport")))
			type portRow struct {
				Port      int    `json:"port"`
				Transport string `json:"transport"`
				Address   string `json:"address"`
				Program   string `json:"program"`
				PID       int    `json:"pid"`
				Status    string `json:"status"`
				ID        string `json:"id"`
			}
			var items []portRow
			for _, e := range s.Endpoints {
				if transport != "" && e.Transport != transport {
					continue
				}
				svc, ok := s.service(e.Service)
				if !ok {
					continue
				}
				items = append(items, portRow{
					Port:      int(e.Port),
					Transport: e.Transport,
					Address:   e.Address,
					Program:   svc.Command,
					PID:       svc.PID,
					Status:    e.Status,
					ID:        e.ID,
				})
			}
			sort.Slice(items, func(i, j int) bool {
				if items[i].Port != items[j].Port {
					return items[i].Port < items[j].Port
				}
				return items[i].ID < items[j].ID
			})
			if items == nil {
				items = []portRow{}
			}
			if p.Format() == "json" {
				return c.WriteJSON(items)
			}
			rows := make([][]string, 0, len(items))
			for _, it := range items {
				rows = append(rows, []string{
					strconv.Itoa(it.Port),
					it.Transport,
					it.Address,
					it.Program,
					strconv.Itoa(it.PID),
					it.Status,
				})
			}
			return c.WriteTable([]string{"port", "transport", "address", "program", "pid", "status"}, rows)
		},
	}
}

func (a *App) cmdShow() oden.Command {
	params := []oden.Parameter{
		{Name: "no-provenance", Type: "bool", Description: "Skip TUIOS/mtm provenance lookups"},
	}
	return oden.Command{
		Name:       "show",
		Summary:    "show one endpoint or service by ID, port, or PID",
		Usage:      "ID [--no-provenance] [--json]",
		Parameters: params,
		Handle: func(c *oden.Ctx) error {
			p, err := c.Parse(params)
			if err != nil {
				return err
			}
			query := p.Arg(0, "")
			if query == "" {
				return errors.New("show requires an endpoint or service ID (or port / PID)")
			}
			s, err := a.snapshotForCLI(c.Context, p.Bool("no-provenance"))
			if err != nil {
				return err
			}
			if svc, e, err := s.endpoint(query); err == nil {
				return a.writeOneEndpoint(c, s, svc, e, p.Format())
			}
			if svc, ok := s.service(query); ok {
				return a.writeOneService(c, s, svc, p.Format())
			}
			// Try resolving against endpoints first, then services.
			if svc, e, err := a.resolveEndpoint(c, s, query); err == nil {
				return a.writeOneEndpoint(c, s, svc, e, p.Format())
			}
			svc, err := a.resolveService(c, s, query)
			if err != nil {
				return err
			}
			return a.writeOneService(c, s, svc, p.Format())
		},
	}
}

func (a *App) writeOneEndpoint(c *oden.Ctx, s Snapshot, svc Service, e Endpoint, format string) error {
	d := endpointData(s, svc, e)
	if format == "json" {
		return c.WriteJSON(d)
	}
	_, err := fmt.Fprintln(c.Stdout, endpointMarkdown(s, svc, e))
	return err
}

func (a *App) writeOneService(c *oden.Ctx, s Snapshot, svc Service, format string) error {
	d := serviceData(s, svc)
	if format == "json" {
		return c.WriteJSON(d)
	}
	eps, _ := d["endpoints"].([]string)
	rows := [][]string{
		{"id", svc.ID},
		{"program", svc.Command},
		{"pid", strconv.Itoa(svc.PID)},
		{"endpoints", strings.Join(eps, ", ")},
		{"cwd", cwdDisplay(svc)},
		{"identity_status", svc.IdentityStatus},
		{"stale", strconv.FormatBool(svc.Stale)},
		{"observed_at", svc.ObservedAt.Format(time.RFC3339)},
		{"provenance_status", svc.ProvenanceStatus},
	}
	if o := svc.Origin; o != nil {
		rows = append(rows,
			[]string{"origin_pane", o.Pane},
			[]string{"origin_harness", o.Harness},
			[]string{"origin_project", o.Project},
		)
	}
	return c.WriteTable([]string{"field", "value"}, rows)
}

func (a *App) cmdOpen() oden.Command {
	params := []oden.Parameter{
		{Name: "yes", Short: "y", Type: "bool", Description: "Accept confirmation without prompting"},
		{Name: "no-provenance", Type: "bool", Description: "Skip TUIOS/mtm provenance lookups"},
	}
	return oden.Command{
		Name:       "open",
		Summary:    "open a TCP endpoint in the browser with an explicit http or https scheme",
		Usage:      "ID http|https [--yes] [--no-provenance] [--json]",
		Parameters: params,
		Handle: func(c *oden.Ctx) error {
			return a.handleOpen(c, params)
		},
	}
}

func (a *App) handleOpen(c *oden.Ctx, params []oden.Parameter) error {
	p, err := c.Parse(params)
	if err != nil {
		return err
	}
	id := p.Arg(0, "")
	scheme := p.Arg(1, "")
	if id == "" {
		return errors.New("open requires an endpoint ID and explicit scheme (http or https)")
	}
	if scheme == "" {
		return errors.New("choose scheme http or https; a port does not advertise a web protocol")
	}
	s, err := a.snapshotForCLI(c.Context, p.Bool("no-provenance"))
	if err != nil {
		return err
	}
	svc, e, err := a.resolveEndpoint(c, s, id)
	if err != nil {
		return err
	}
	if svc.Stale || !svc.Verified() {
		return errors.New("endpoint identity is unavailable or stale; refresh before opening")
	}
	preview, err := browserURL(e, scheme)
	if err != nil {
		return err
	}
	if !p.Bool("yes") {
		ok, err := a.confirmCLI(c, "Open "+preview+" in the browser? The endpoint is checked again first.")
		if err != nil {
			return err
		}
		if !ok {
			return errors.New("cancelled")
		}
	}
	target, err := a.validateAndOpen(c.Context, svc, e, scheme)
	if err != nil {
		return err
	}
	if p.Format() == "json" {
		return c.WriteJSON(map[string]string{"opened": target})
	}
	return c.Printf("opened %s\n", target)
}

func (a *App) cmdKill() oden.Command {
	params := []oden.Parameter{
		{Name: "signal", Short: "s", Type: "string", Default: "TERM", Description: "Signal to send (TERM, INT, HUP, KILL)"},
		{Name: "yes", Short: "y", Type: "bool", Description: "Confirm signalling without prompting"},
		{Name: "no-provenance", Type: "bool", Description: "Skip TUIOS/mtm provenance lookups"},
	}
	return oden.Command{
		Name:       "kill",
		Summary:    "send a signal to a birth-verified service process",
		Usage:      "ID [--signal TERM|INT|HUP|KILL] [--yes] [--json]",
		Parameters: params,
		Handle: func(c *oden.Ctx) error {
			return a.handleKill(c, params)
		},
	}
}

func (a *App) handleKill(c *oden.Ctx, params []oden.Parameter) error {
	p, err := c.Parse(params)
	if err != nil {
		return err
	}
	id := p.Arg(0, "")
	if id == "" {
		return errors.New("kill requires a service ID or PID")
	}
	sig, err := parseSignal(p.String("signal"))
	if err != nil {
		return err
	}
	s, err := a.snapshotForCLI(c.Context, p.Bool("no-provenance"))
	if err != nil {
		return err
	}
	svc, err := a.resolveService(c, s, id)
	if err != nil {
		// Allow passing an endpoint ID as well.
		if esvc, _, eerr := s.endpoint(id); eerr == nil {
			svc = esvc
		} else {
			return err
		}
	}
	if !p.Bool("yes") {
		ok, err := a.confirmCLI(c, fmt.Sprintf("Send SIG%s to %s (PID %d)? Process birth is re-verified first.", strings.TrimPrefix(strings.ToUpper(p.String("signal")), "SIG"), svc.Command, svc.PID))
		if err != nil {
			return err
		}
		if !ok {
			return errors.New("cancelled")
		}
	}
	if err := a.validateAndKill(c.Context, svc, sig); err != nil {
		return err
	}
	res := map[string]any{
		"signalled": svc.ID,
		"program":   svc.Command,
		"pid":       svc.PID,
		"signal":    sig.String(),
	}
	if p.Format() == "json" {
		return c.WriteJSON(res)
	}
	return c.Printf("sent %s to %s (pid %d)\n", sig.String(), svc.Command, svc.PID)
}

func (a *App) cmdRefresh() oden.Command {
	params := []oden.Parameter{
		{Name: "no-provenance", Type: "bool", Description: "Skip TUIOS/mtm provenance lookups"},
	}
	return oden.Command{
		Name:       "refresh",
		Summary:    "discover local TCP listeners and bound UDP sockets again",
		Usage:      "[--no-provenance] [--json]",
		Parameters: params,
		Handle: func(c *oden.Ctx) error {
			p, err := c.Parse(params)
			if err != nil {
				return err
			}
			prov := a.provenance && !p.Bool("no-provenance")
			a.apply(a.collect(c.Context, a.snapshot, prov))
			sum := a.summary()
			if p.Format() == "json" {
				return c.WriteJSON(sum)
			}
			return c.Printf("observed %d endpoints across %d services (complete=%v)\n",
				len(a.snapshot.Endpoints), len(a.snapshot.Services), a.snapshot.Complete)
		},
	}
}

// --- v1 noun-verb compatibility commands ------------------------------------------

func (a *App) cmdEndpoint() oden.Command {
	listParams := []oden.Parameter{
		{Name: "transport", Type: "string", Description: "Filter by transport (tcp or udp)"},
		{Name: "port", Type: "int", Description: "Filter by local port number"},
		{Name: "no-provenance", Type: "bool", Description: "Skip TUIOS/mtm provenance lookups"},
	}
	showParams := []oden.Parameter{
		{Name: "no-provenance", Type: "bool", Description: "Skip TUIOS/mtm provenance lookups"},
	}
	openParams := []oden.Parameter{
		{Name: "yes", Short: "y", Type: "bool", Description: "Accept confirmation without prompting"},
		{Name: "no-provenance", Type: "bool", Description: "Skip TUIOS/mtm provenance lookups"},
	}
	return oden.Command{
		Name:    "endpoint",
		Summary: "inspect and open local listening endpoints",
		Children: []oden.Command{
			{
				Name:       "list",
				Summary:    "list local endpoints (one row per listening TCP or bound UDP socket)",
				Usage:      "[--transport tcp|udp] [--port N] [--no-provenance] [--json]",
				Parameters: listParams,
				Handle: func(c *oden.Ctx) error {
					p, err := c.Parse(listParams)
					if err != nil {
						return err
					}
					s, err := a.snapshotForCLI(c.Context, p.Bool("no-provenance"))
					if err != nil {
						return err
					}
					return a.writeEndpointsOutput(c, s, p.Format(), p.String("transport"), p.Int("port"))
				},
			},
			{
				Name:       "show",
				Summary:    "show an endpoint with its process, cwd and provenance",
				Usage:      "ID [--no-provenance] [--json]",
				Parameters: showParams,
				Handle: func(c *oden.Ctx) error {
					p, err := c.Parse(showParams)
					if err != nil {
						return err
					}
					id := p.Arg(0, "")
					if id == "" {
						return errors.New("endpoint show requires an endpoint ID")
					}
					s, err := a.snapshotForCLI(c.Context, p.Bool("no-provenance"))
					if err != nil {
						return err
					}
					svc, e, err := a.resolveEndpoint(c, s, id)
					if err != nil {
						return err
					}
					return a.writeOneEndpoint(c, s, svc, e, p.Format())
				},
			},
			{
				Name:       "open",
				Summary:    "open a TCP endpoint in the browser with an explicit http or https scheme",
				Usage:      "ID http|https [--yes] [--no-provenance] [--json]",
				Parameters: openParams,
				Handle: func(c *oden.Ctx) error {
					return a.handleOpen(c, openParams)
				},
			},
		},
	}
}

func (a *App) cmdService() oden.Command {
	noProv := []oden.Parameter{
		{Name: "no-provenance", Type: "bool", Description: "Skip TUIOS/mtm provenance lookups"},
	}
	killParams := []oden.Parameter{
		{Name: "signal", Short: "s", Type: "string", Default: "TERM", Description: "Signal to send (TERM, INT, HUP, KILL)"},
		{Name: "yes", Short: "y", Type: "bool", Description: "Confirm signalling without prompting"},
		{Name: "no-provenance", Type: "bool", Description: "Skip TUIOS/mtm provenance lookups"},
	}
	return oden.Command{
		Name:    "service",
		Summary: "inspect, refresh, and signal local service processes",
		Children: []oden.Command{
			{
				Name:       "list",
				Summary:    "list processes with at least one listening or bound socket",
				Usage:      "[--no-provenance] [--json]",
				Parameters: noProv,
				Handle: func(c *oden.Ctx) error {
					p, err := c.Parse(noProv)
					if err != nil {
						return err
					}
					s, err := a.snapshotForCLI(c.Context, p.Bool("no-provenance"))
					if err != nil {
						return err
					}
					return a.writeServicesOutput(c, s, p.Format())
				},
			},
			{
				Name:       "show",
				Summary:    "show a service process with its endpoints and provenance",
				Usage:      "ID [--no-provenance] [--json]",
				Parameters: noProv,
				Handle: func(c *oden.Ctx) error {
					p, err := c.Parse(noProv)
					if err != nil {
						return err
					}
					id := p.Arg(0, "")
					if id == "" {
						return errors.New("service show requires a service ID or PID")
					}
					s, err := a.snapshotForCLI(c.Context, p.Bool("no-provenance"))
					if err != nil {
						return err
					}
					svc, err := a.resolveService(c, s, id)
					if err != nil {
						return err
					}
					return a.writeOneService(c, s, svc, p.Format())
				},
			},
			{
				Name:       "refresh",
				Summary:    "discover local TCP listeners and bound UDP sockets again",
				Usage:      "[--no-provenance] [--json]",
				Parameters: noProv,
				Handle: func(c *oden.Ctx) error {
					p, err := c.Parse(noProv)
					if err != nil {
						return err
					}
					prov := a.provenance && !p.Bool("no-provenance")
					a.apply(a.collect(c.Context, a.snapshot, prov))
					if p.Format() == "json" {
						return c.WriteJSON(a.summary())
					}
					return c.Printf("observed %d endpoints across %d services (complete=%v)\n",
						len(a.snapshot.Endpoints), len(a.snapshot.Services), a.snapshot.Complete)
				},
			},
			{
				Name:       "kill",
				Summary:    "send a signal to a birth-verified service process",
				Usage:      "ID [--signal TERM|INT|HUP|KILL] [--yes] [--json]",
				Parameters: killParams,
				Handle: func(c *oden.Ctx) error {
					return a.handleKill(c, killParams)
				},
			},
		},
	}
}

func (a *App) cmdTUI() oden.Command {
	params := []oden.Parameter{
		{Name: "no-load", Type: "bool", Description: "Open without running initial discovery (press r to discover)"},
		{Name: "no-provenance", Type: "bool", Description: "Disable TUIOS/mtm provenance lookups"},
	}
	return oden.Command{
		Name:       "tui",
		Aliases:    []string{"view"},
		Summary:    "open the interactive Services TUI",
		Usage:      "[--no-load] [--no-provenance]",
		Parameters: params,
		Handle: func(c *oden.Ctx) error {
			p, err := c.Parse(params)
			if err != nil {
				return err
			}
			cfg := UIConfig{
				LoadOnOpen: a.loadOnOpen && !p.Bool("no-load"),
				Provenance: a.provenance && !p.Bool("no-provenance"),
			}
			return a.runTUI(cfg)
		},
	}
}

func (a *App) runTUIFromCLI(_ context.Context, rootArgs []string) error {
	cfg := UIConfig{
		LoadOnOpen: a.loadOnOpen,
		Provenance: a.provenance,
	}
	for _, arg := range rootArgs {
		switch arg {
		case "--no-load":
			cfg.LoadOnOpen = false
		case "--no-provenance":
			cfg.Provenance = false
		default:
			return fmt.Errorf("unknown flag %q", arg)
		}
	}
	return a.runTUI(cfg)
}
