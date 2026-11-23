package main

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"
	"syscall"

	tea "charm.land/bubbletea/v2"

	"ofam.dev/ochazuke/config"
	"ofam.dev/ochazuke/core"
	otea "ofam.dev/ochazuke/tea"
	"ofam.dev/ochazuke/ui"
	"ofam.dev/ochazuke/widgets/form"
	"ofam.dev/ochazuke/widgets/input"
	"ofam.dev/ochazuke/widgets/markdown"
	"ofam.dev/ochazuke/widgets/picker"
	"ofam.dev/ochazuke/widgets/table"
)

// Frame and node IDs for the Ochazuke v2 TUI.
const (
	pageID       = "main"
	nodeGrid     = "grid"
	nodeFilter   = "filter"
	nodeDetail   = "detail"
	modalPalette = "palette"
	modalHelp    = "help"
	modalConfirm = "confirm"
	modalForm    = "form"
)

var (
	sortKeys  = []string{"port", "program", "pid", "transport", "address", "pane", "project"}
	groupKeys = []string{"", "transport", "program", "pane", "project"}
	densities = []string{ui.DensityBalanced, ui.DensityCompact, ui.DensitySpacious}
	tuiModes  = []core.Mode{
		{Name: "normal"},
		{Name: "input"},
		{Name: "palette"},
		{Name: "help"},
		{Name: "confirm"},
		{Name: "form"},
	}
	defaultSettings = map[string]any{
		"matchMode":   "substring",
		"detail":      true,
		"detailRatio": 0.58,
		"stackWidth":  100,
		"density":     "balanced",
	}
)

// Page is the Services TUI state stored by value in the page frame's Data.
type Page struct {
	Snapshot   Snapshot
	Loaded     bool
	Loading    bool
	Provenance bool

	base       []table.Row
	byEndpoint map[string]endpointEntry
	Grid       table.Model

	Query     string
	QueryLine input.Line
	Typing    bool
	Match     table.MatchMode
	FilterErr string

	Sort string
	Desc bool

	Detail    bool
	Ratio     float64
	DetailOff int
	detailRow string
	MD        *markdown.Model

	ThemeIdx int
	Density  string

	Status, Tone string
}

type endpointEntry struct {
	Service  Service
	Endpoint Endpoint
	Pane     string
	Agent    string
	Project  string
}

func (p Page) clone() Page {
	p.Grid = p.Grid.Copy()
	p.QueryLine.Text = slices.Clone(p.QueryLine.Text)
	if p.MD != nil {
		cp := *p.MD
		p.MD = &cp
	}
	return p
}

func pageOf(s core.State) Page {
	p, _ := s.Pages[pageID].Data.(Page)
	return p
}

func withPage(s core.State, p Page) core.State {
	f := s.Pages[pageID]
	f.Data = p
	s.Pages = maps.Clone(s.Pages)
	s.Pages[pageID] = f
	return s
}

func (p *Page) note(msg string) { p.Status, p.Tone = msg, "success" }
func (p *Page) info(msg string) { p.Status, p.Tone = msg, "info" }
func (p *Page) warn(msg string) { p.Status, p.Tone = msg, "warning" }
func (p *Page) fail(msg string) { p.Status, p.Tone = msg, "error" }

var gridColumns = []table.Column{
	{Key: "program", Title: "program"},
	{Key: "pid", Title: "pid", Align: "right"},
	{Key: "endpoint", Title: "endpoint"},
	{Key: "cwd", Title: "cwd"},
	{Key: "pane", Title: "pane"},
	{Key: "agent", Title: "agent"},
	{Key: "project", Title: "project"},
}

func (p *Page) rebuild() {
	p.base = make([]table.Row, 0, len(p.Snapshot.Endpoints))
	p.byEndpoint = make(map[string]endpointEntry, len(p.Snapshot.Endpoints))
	for _, e := range p.Snapshot.Endpoints {
		svc, ok := p.Snapshot.service(e.Service)
		if !ok {
			continue
		}
		pane, agent, project := originCells(svc)
		p.byEndpoint[e.ID] = endpointEntry{
			Service:  svc,
			Endpoint: e,
			Pane:     pane,
			Agent:    agent,
			Project:  project,
		}
		prog := svc.Command
		if svc.Stale {
			prog = "(stale) " + prog
		}
		p.base = append(p.base, table.Row{
			ID:  e.ID,
			Ref: &core.Ref{Kind: "services.endpoint", ID: e.ID},
			Cells: map[string]any{
				"program":   prog,
				"pid":       strconv.Itoa(svc.PID),
				"endpoint":  endpointLabel(e),
				"cwd":       cwdDisplay(svc),
				"pane":      pane,
				"agent":     agent,
				"project":   project,
				"transport": e.Transport,
				"address":   e.Address,
				"port":      strconv.Itoa(int(e.Port)),
				"status":    e.Status,
			},
		})
	}
	p.Grid.Columns = gridColumns
}

func (p *Page) reproject() {
	keep, onRow := p.focusedID()
	tmp := table.Model{Columns: gridColumns, Rows: p.base, Query: p.Query, MatchMode: p.Match}
	rows := tmp.Filtered()
	p.FilterErr = tmp.FilterErr
	if p.FilterErr != "" {
		rows = nil
	}
	rows = slices.Clone(rows)
	slices.SortStableFunc(rows, func(x, y table.Row) int {
		c := p.compare(x.ID, y.ID)
		if p.Desc {
			return -c
		}
		return c
	})
	p.Grid.Rows = rows
	if onRow {
		p.focusID(keep)
	}
	p.Grid.Focused()
}

func (p *Page) compare(x, y string) int {
	a, b := p.byEndpoint[x], p.byEndpoint[y]
	switch p.Sort {
	case "program":
		if c := strings.Compare(strings.ToLower(a.Service.Command), strings.ToLower(b.Service.Command)); c != 0 {
			return c
		}
	case "pid":
		if a.Service.PID != b.Service.PID {
			if a.Service.PID < b.Service.PID {
				return -1
			}
			return 1
		}
	case "transport":
		if c := strings.Compare(a.Endpoint.Transport, b.Endpoint.Transport); c != 0 {
			return c
		}
	case "address":
		if c := strings.Compare(a.Endpoint.Address, b.Endpoint.Address); c != 0 {
			return c
		}
	case "pane":
		if c := strings.Compare(a.Pane, b.Pane); c != 0 {
			return c
		}
	case "project":
		if c := strings.Compare(a.Project, b.Project); c != 0 {
			return c
		}
	}
	if a.Endpoint.Port != b.Endpoint.Port {
		if a.Endpoint.Port < b.Endpoint.Port {
			return -1
		}
		return 1
	}
	if c := strings.Compare(a.Endpoint.Address, b.Endpoint.Address); c != 0 {
		return c
	}
	if c := strings.Compare(a.Endpoint.Transport, b.Endpoint.Transport); c != 0 {
		return c
	}
	return strings.Compare(a.Endpoint.ID, b.Endpoint.ID)
}

func (p *Page) focusedID() (string, bool) {
	r, ok := p.Grid.FocusedRow()
	return r.ID, ok
}

func (p *Page) focusedEntry() (endpointEntry, bool) {
	id, ok := p.focusedID()
	if !ok {
		return endpointEntry{}, false
	}
	ent, ok := p.byEndpoint[id]
	return ent, ok
}

func (p *Page) focusID(id string) bool {
	for i, it := range p.Grid.Items() {
		if !it.Header && it.Row.ID == id {
			p.Grid.SelectedIdx = i
			p.Grid.Focused()
			return true
		}
	}
	return false
}

// UIConfig holds optional startup overrides for the TUI.
type UIConfig struct {
	Bindings   []core.Binding
	Theme      *ui.Theme
	Settings   *config.Settings
	LoadOnOpen bool
	Provenance bool
	Notes      []string
}

// UI is the immutable TUI configuration shared by handlers and the view.
type UI struct {
	App        *App
	Km         *core.Keymap
	Bindings   []core.Binding
	Specs      []core.CommandSpec
	Themes     []ui.Theme
	Match      table.MatchMode
	Ratio      float64
	StackW     int
	Detail     bool
	Density    string
	LoadOnOpen bool
	Provenance bool
	Notes      []string
}

func newUI(a *App, cfg UIConfig) *UI {
	u := &UI{
		App:        a,
		LoadOnOpen: cfg.LoadOnOpen,
		Provenance: cfg.Provenance,
		Notes:      cfg.Notes,
	}
	base := ui.DefaultDarkTheme()
	if cfg.Theme != nil {
		base = *cfg.Theme
	}
	u.Themes = []ui.Theme{base, ui.DefaultLightTheme(), ui.HighContrastDarkTheme()}
	set := cfg.Settings
	if set == nil {
		set, _ = config.LoadSettings(nil, defaultSettings)
	}
	switch m := table.MatchMode(set.String("matchMode", "substring")); m {
	case table.MatchSubstring, table.MatchFuzzy, table.MatchRegex:
		u.Match = m
	default:
		u.Match = table.MatchSubstring
	}
	u.Ratio = min(max(set.Float("detailRatio", 0.58), 0.2), 0.8)
	u.StackW = set.Int("stackWidth", 100)
	u.Detail = set.Bool("detail", true)
	u.Density = set.String("density", ui.DensityBalanced)
	if !slices.Contains(densities, u.Density) {
		u.Density = ui.DensityBalanced
	}
	u.Specs = commandSpecs()
	u.Bindings = config.MergeBindings(defaultBindings(), cfg.Bindings)
	km, err := core.NewKeymap(tuiModes, u.Bindings, u.Specs...)
	if err != nil {
		u.Notes = append(u.Notes, "bindings: "+strings.ReplaceAll(err.Error(), "\n", "; "))
		if km == nil {
			km, _ = core.NewKeymap(tuiModes, defaultBindings(), u.Specs...)
		}
	}
	u.Km = km
	return u
}

func (u *UI) theme(p *Page) ui.Theme {
	t := u.Themes[p.ThemeIdx%len(u.Themes)]
	t.Density = p.Density
	return t
}

func commandSpecs() []core.CommandSpec {
	user := func(id, desc string) core.CommandSpec {
		return core.CommandSpec{ID: id, Description: desc, Tags: []string{"user"}}
	}
	internal := func(id, desc string) core.CommandSpec {
		return core.CommandSpec{ID: id, Description: desc}
	}
	specs := []core.CommandSpec{
		user("filter.open", "Filter endpoints across all columns"),
		user("filter.clear", "Clear active filter"),
		user("filter.mode.cycle", "Cycle filter match mode: substring, fuzzy, regex"),
		user("sort.cycle", "Cycle sort column: port, program, pid, transport, address, pane, project"),
		user("sort.reverse", "Reverse sort order"),
		user("group.cycle", "Cycle grouping: none, transport, program, pane, project"),
		user("group.collapse", "Collapse or expand focused group"),
		user("detail.toggle", "Show or hide Markdown detail pane"),
		user("detail.scroll.down", "Scroll detail pane down"),
		user("detail.scroll.up", "Scroll detail pane up"),
		user("split.grow", "Widen endpoints table"),
		user("split.shrink", "Narrow endpoints table"),
		user("split.reset", "Reset detail split ratio"),
		user("service.refresh", "Discover local TCP listeners and bound UDP sockets again"),
		user("service.provenance.toggle", "Toggle TUIOS/mtm provenance lookups and refresh"),
		user("endpoint.open", "Open selected TCP endpoint in browser (asks scheme + confirms)"),
		user("endpoint.yank", "Copy selected endpoint URL or address to clipboard"),
		user("service.kill", "Send SIGTERM to selected birth-verified process (asks first)"),
		user("theme.cycle", "Cycle theme: dark, light, high contrast"),
		user("density.cycle", "Cycle density: balanced, compact, spacious"),
		user("palette.open", "Open command palette"),
		user("help.open", "Show active key bindings"),
		user("app.close", "Quit"),

		internal("endpoint.open.apply", "Revalidate and open TCP endpoint after confirmation"),
		internal("service.kill.apply", "Revalidate and signal service process after confirmation"),
		internal("scan.done", "Service discovery completed"),
		internal("action.done", "Async service action completed"),
		internal("input.insert", "Insert text into filter"),
		internal("input.backspace", "Delete character before cursor in filter"),
		internal("input.accept", "Keep filter and return to normal mode"),
		internal("input.cancel", "Clear filter and return to normal mode"),
		internal("palette.insert", "Insert text into palette query"),
		internal("palette.backspace", "Delete character before cursor in palette"),
		internal("palette.close", "Close command palette"),
		internal(picker.CmdConfirm, "Run selected palette command"),
		internal(picker.CmdModeCycle, "Cycle palette match mode"),
		internal("help.close", "Close help overlay"),
		internal("confirm.yes", "Confirm action"),
		internal("confirm.no", "Cancel confirmation"),
		internal(form.CmdInsert, "Insert text into active form field"),
		internal(form.CmdBackspace, "Delete character before cursor in form"),
		internal(form.CmdToggle, "Toggle bool or cycle enum field"),
		internal(form.CmdSubmit, "Submit form"),
		internal(form.CmdCancel, "Cancel form"),
	}
	specs = append(specs, input.ReadlineSpecs()...)
	specs = append(specs, core.MotionSpecs()...)
	return specs
}

func kb(mode, keys, cmd, hint string) core.Binding {
	return core.Binding{Mode: mode, Keys: strings.Fields(keys), Command: cmd, Hint: hint}
}

func kbClass(mode, cls, cmd string, args map[string]any, hint string) core.Binding {
	return core.Binding{Mode: mode, Class: cls, Command: cmd, Args: args, Hint: hint}
}

var unusedMotions = []string{
	"motion.left", "motion.right", "motion.start", "motion.end",
	"motion.word.next", "motion.word.prev", "motion.word.end",
	"motion.group.next", "motion.group.prev",
}

func standardMotions(mode string) []core.Binding {
	var out []core.Binding
	for _, bd := range core.StandardBindings(mode) {
		if !slices.Contains(unusedMotions, bd.Command) {
			out = append(out, bd)
		}
	}
	return out
}

func defaultBindings() []core.Binding {
	text := map[string]any{"text": "$text"}
	out := []core.Binding{
		kb("normal", "/", "filter.open", "filter"),
		kb("normal", "esc", "filter.clear", "clear filter"),
		kb("normal", "alt+m", "filter.mode.cycle", "match mode"),
		kb("normal", "o", "sort.cycle", "sort"),
		kb("normal", "O", "sort.reverse", "reverse sort"),
		kb("normal", "g b", "group.cycle", "group"),
		kb("normal", "z a", "group.collapse", "fold group"),
		kb("normal", "enter", "detail.toggle", "detail"),
		kb("normal", "J", "detail.scroll.down", "scroll detail down"),
		kb("normal", "K", "detail.scroll.up", "scroll detail up"),
		kb("normal", ">", "split.grow", "wider table"),
		kb("normal", "<", "split.shrink", "narrower table"),
		kb("normal", "=", "split.reset", "reset split"),
		kb("normal", "r", "service.refresh", "refresh"),
		kb("normal", "R", "service.refresh", "refresh"),
		kb("normal", "p", "service.provenance.toggle", "provenance"),
		kb("normal", "w", "endpoint.open", "open in browser"),
		kb("normal", "y", "endpoint.yank", "yank endpoint"),
		kb("normal", "d d", "service.kill", "kill process"),
		kb("normal", "g t", "theme.cycle", "theme"),
		kb("normal", "g d", "density.cycle", "density"),
		kb("normal", ":", "palette.open", "commands"),
		kb("normal", "?", "help.open", "help"),
		kb("normal", "q", "app.close", "quit"),
	}
	out = append(out, standardMotions("normal")...)
	out = append(out,
		kbClass("input", core.ClassPrintable, "input.insert", text, "type"),
		kbClass("input", core.ClassPaste, "input.insert", text, "paste"),
		kb("input", "backspace", "input.backspace", "delete"),
		kb("input", "enter", "input.accept", "keep filter"),
		kb("input", "esc", "input.cancel", "clear filter"),
		kb("input", "alt+m", "filter.mode.cycle", "match mode"),
		kb("input", "tab", "filter.mode.cycle", "match mode"),
		kb("input", "down", "motion.down", "next row"),
		kb("input", "ctrl+n", "motion.down", "next row"),
		kb("input", "up", "motion.up", "previous row"),
		kb("input", "ctrl+p", "motion.up", "previous row"),

		kbClass("palette", core.ClassPrintable, "palette.insert", text, "type"),
		kbClass("palette", core.ClassPaste, "palette.insert", text, "paste"),
		kb("palette", "backspace", "palette.backspace", "delete"),
		kb("palette", "enter", picker.CmdConfirm, "run"),
		kb("palette", "esc", "palette.close", "close"),
		kb("palette", "alt+m", picker.CmdModeCycle, "match mode"),
		kb("palette", "tab", picker.CmdModeCycle, "match mode"),
		kb("palette", "down", "motion.down", "next"),
		kb("palette", "ctrl+n", "motion.down", "next"),
		kb("palette", "up", "motion.up", "previous"),
		kb("palette", "ctrl+p", "motion.up", "previous"),

		kbClass("form", core.ClassPrintable, form.CmdInsert, text, "type"),
		kbClass("form", core.ClassPaste, form.CmdInsert, text, "paste"),
		kb("form", "backspace", form.CmdBackspace, "delete"),
		kb("form", "tab", "motion.down", "next field"),
		kb("form", "down", "motion.down", "next field"),
		kb("form", "shift+tab", "motion.up", "previous field"),
		kb("form", "up", "motion.up", "previous field"),
		kb("form", "enter", form.CmdSubmit, "submit"),
		kb("form", "esc", form.CmdCancel, "cancel"),

		kb("confirm", "y", "confirm.yes", "confirm"),
		kb("confirm", "Y", "confirm.yes", "confirm"),
		kb("confirm", "n", "confirm.no", "cancel"),
		kb("confirm", "N", "confirm.no", "cancel"),
		kb("confirm", "esc", "confirm.no", "cancel"),
		kb("confirm", "q", "confirm.no", "cancel"),

		kb("help", "esc", "help.close", "close"),
		kb("help", "q", "help.close", "close"),
		kb("help", "?", "help.close", "close"),
	)
	// Attach full Readline bindings to input, palette, and form modes without collisions.
	for _, mode := range []string{"input", "palette", "form"} {
		taken := map[string]bool{}
		for _, bd := range out {
			if bd.Mode == mode && len(bd.Keys) > 0 {
				taken[strings.Join(bd.Keys, " ")] = true
			}
		}
		for _, rb := range input.ReadlineBindings(mode, "") {
			if k := strings.Join(rb.Keys, " "); !taken[k] {
				taken[k] = true
				out = append(out, rb)
			}
		}
	}
	for _, mode := range []string{"help", "confirm"} {
		out = append(out, standardMotions(mode)...)
	}
	return out
}

// --- engine & handlers ---------------------------------------------------------------

type pageFn func(s core.State, p *Page, c core.Command) (core.State, []core.Effect)

type confirmData struct {
	Title, Text string
	Off         int
	Action      core.Command
}

type openFormData struct {
	Service  Service
	Endpoint Endpoint
	M        *form.Model
}

type actionResult struct {
	Msg    string
	Reload bool
}

func (u *UI) wrap(f pageFn) core.Handler {
	return func(s core.State, c core.Command) core.StepResult {
		p := pageOf(s).clone()
		if c.Actor.Kind != "system" {
			p.Status, p.Tone = "", ""
		}
		p.Grid.PageSize = u.geometry(&p, s.Width, s.Height).rows
		s, effects := f(s, &p, c)
		if !p.Detail {
			p.DetailOff = 0
		} else if id, _ := p.focusedID(); id != p.detailRow {
			p.detailRow, p.DetailOff = id, 0
			u.syncMarkdown(&p)
		}
		return core.Next(withPage(s, p), effects...)
	}
}

func (u *UI) syncMarkdown(p *Page) {
	if p.MD == nil {
		p.MD = markdown.New("Detail", "")
	}
	it, ok := p.Grid.Focused()
	switch {
	case !p.Loaded && p.Loading:
		p.MD.Title = "Detail"
		p.MD.SetSource("_Discovering local listening services..._")
	case !p.Loaded:
		p.MD.Title = "Detail"
		p.MD.SetSource("_Not loaded: initial discovery is off._\n\nPress `r` to discover local TCP listeners and bound UDP sockets.")
	case !ok:
		p.MD.Title = "Detail"
		p.MD.SetSource("_No endpoints match the current filter._\n\nPress `esc` to clear the filter or `r` to refresh.")
	case it.Header:
		p.MD.Title = "Group"
		p.MD.SetSource(fmt.Sprintf("## %s: %s\n\n**%d** endpoint(s) in this group.\n\nPress `z a` to fold or unfold.", p.Grid.GroupField, it.Group, it.Count))
	default:
		ent := p.byEndpoint[it.Row.ID]
		p.MD.Title = ent.Service.Command + " · " + endpointLabel(ent.Endpoint)
		p.MD.SetSource(endpointMarkdown(p.Snapshot, ent.Service, ent.Endpoint))
	}
	p.MD.Offset = p.DetailOff
}

func setPage(s core.State, mode, focus string) core.State {
	f := s.Pages[pageID]
	f.Mode, f.FocusID = mode, focus
	s.Pages = maps.Clone(s.Pages)
	s.Pages[pageID] = f
	return s
}

func openModal(s core.State, id, mode string, data any) core.State {
	s = closeModal(s, id)
	s.Modals = append(slices.Clone(s.Modals), core.Frame{ID: id, Kind: core.FrameModal, Mode: mode, FocusID: id, Data: data})
	return s
}

func closeModal(s core.State, id string) core.State {
	if i := slices.IndexFunc(s.Modals, func(f core.Frame) bool { return f.ID == id }); i >= 0 {
		s.Modals = slices.Delete(slices.Clone(s.Modals), i, i+1)
	}
	return s
}

func modalData(s core.State, id string) any {
	if i := slices.IndexFunc(s.Modals, func(f core.Frame) bool { return f.ID == id }); i >= 0 {
		return s.Modals[i].Data
	}
	return nil
}

func setModalData(s core.State, id string, data any) core.State {
	if i := slices.IndexFunc(s.Modals, func(f core.Frame) bool { return f.ID == id }); i >= 0 {
		s.Modals = slices.Clone(s.Modals)
		s.Modals[i].Data = data
	}
	return s
}

func dispatchCmd(c core.Command) core.Effect { return core.CustomEffect{Kind: "dispatch", Data: c} }

func newEngine(u *UI) *core.Engine {
	e := core.NewEngine(u.Km)
	h := func(id string, f pageFn) { e.Handle(id, u.wrap(f)) }
	scoped := func(scope, id string, f pageFn) { e.HandleScope(scope, id, u.wrap(f)) }

	for _, id := range []string{
		"motion.down", "motion.up", "motion.top", "motion.bottom",
		"motion.page.down", "motion.page.up", "motion.half.down", "motion.half.up",
		"motion.block.next", "motion.block.prev",
	} {
		scoped("grid", id, func(s core.State, p *Page, c core.Command) (core.State, []core.Effect) {
			if (c.ID == "motion.bottom" || c.ID == "motion.top") && c.Count > 0 {
				p.Grid.SelectedIdx = c.Count - 1
				p.Grid.Focused()
				return s, nil
			}
			p.Grid.HandleCommand(c)
			return s, nil
		})
		scoped("palette", id, u.paletteCmd)
		scoped("help", id, u.scrollModal(modalHelp))
		scoped("confirm", id, u.scrollModal(modalConfirm))
		scoped("form", id, u.formCmd)
	}

	// Filter & Readline
	h("filter.open", func(s core.State, p *Page, _ core.Command) (core.State, []core.Effect) {
		p.Typing = true
		p.QueryLine.Sync(p.Query)
		return setPage(s, "input", nodeFilter), nil
	})
	h("filter.clear", func(s core.State, p *Page, _ core.Command) (core.State, []core.Effect) {
		p.Query = ""
		p.QueryLine.Set("")
		p.reproject()
		u.syncMarkdown(p)
		return s, nil
	})
	h("filter.mode.cycle", func(s core.State, p *Page, _ core.Command) (core.State, []core.Effect) {
		m := table.Model{MatchMode: p.Match}
		m.CycleMatchMode()
		p.Match = m.MatchMode
		p.reproject()
		u.syncMarkdown(p)
		p.info("match mode: " + string(p.Match))
		return s, nil
	})
	h("input.insert", func(s core.State, p *Page, c core.Command) (core.State, []core.Effect) {
		p.QueryLine.Sync(p.Query)
		p.QueryLine.Insert(c.Arg("text"))
		p.Query = p.QueryLine.Value()
		p.reproject()
		u.syncMarkdown(p)
		return s, nil
	})
	h("input.backspace", func(s core.State, p *Page, _ core.Command) (core.State, []core.Effect) {
		p.QueryLine.Sync(p.Query)
		p.QueryLine.HandleCommand(core.Command{ID: input.CmdBackspace})
		p.Query = p.QueryLine.Value()
		p.reproject()
		u.syncMarkdown(p)
		return s, nil
	})
	h("input.accept", func(s core.State, p *Page, _ core.Command) (core.State, []core.Effect) {
		p.Typing = false
		return setPage(s, "normal", nodeGrid), nil
	})
	h("input.cancel", func(s core.State, p *Page, _ core.Command) (core.State, []core.Effect) {
		p.Typing = false
		p.Query = ""
		p.QueryLine.Set("")
		p.reproject()
		u.syncMarkdown(p)
		return setPage(s, "normal", nodeGrid), nil
	})

	for _, id := range input.ReadlineCommandIDs() {
		scoped("grid", id, func(s core.State, p *Page, c core.Command) (core.State, []core.Effect) {
			if !p.Typing {
				return s, nil
			}
			p.QueryLine.Sync(p.Query)
			if changed, _ := p.QueryLine.HandleCommand(c); changed {
				p.Query = p.QueryLine.Value()
				p.reproject()
				u.syncMarkdown(p)
			}
			return s, nil
		})
		scoped("palette", id, u.paletteCmd)
		scoped("form", id, u.formCmd)
	}

	// Sort & group
	h("sort.cycle", func(s core.State, p *Page, _ core.Command) (core.State, []core.Effect) {
		i := slices.Index(sortKeys, p.Sort)
		p.Sort = sortKeys[(i+1)%len(sortKeys)]
		p.reproject()
		u.syncMarkdown(p)
		p.info("sort: " + p.Sort)
		return s, nil
	})
	h("sort.reverse", func(s core.State, p *Page, _ core.Command) (core.State, []core.Effect) {
		p.Desc = !p.Desc
		p.reproject()
		u.syncMarkdown(p)
		return s, nil
	})
	h("group.cycle", func(s core.State, p *Page, _ core.Command) (core.State, []core.Effect) {
		i := slices.Index(groupKeys, p.Grid.GroupField)
		p.Grid.GroupField = groupKeys[(i+1)%len(groupKeys)]
		p.Grid.Collapsed = map[string]bool{}
		p.Grid.Focused()
		u.syncMarkdown(p)
		if p.Grid.GroupField == "" {
			p.info("ungrouped")
		} else {
			p.info("grouped by " + p.Grid.GroupField)
		}
		return s, nil
	})
	h("group.collapse", func(s core.State, p *Page, _ core.Command) (core.State, []core.Effect) {
		p.Grid.ToggleGroup()
		u.syncMarkdown(p)
		return s, nil
	})

	// Detail & split
	h("detail.toggle", func(s core.State, p *Page, _ core.Command) (core.State, []core.Effect) {
		p.Detail = !p.Detail
		if p.Detail {
			u.syncMarkdown(p)
		}
		return s, nil
	})
	h("detail.scroll.down", func(s core.State, p *Page, c core.Command) (core.State, []core.Effect) {
		step := max(c.Count, 1) * 3
		p.DetailOff += step
		if p.MD != nil {
			p.MD.Offset = p.DetailOff
		}
		return s, nil
	})
	h("detail.scroll.up", func(s core.State, p *Page, c core.Command) (core.State, []core.Effect) {
		step := max(c.Count, 1) * 3
		p.DetailOff = max(0, p.DetailOff-step)
		if p.MD != nil {
			p.MD.Offset = p.DetailOff
		}
		return s, nil
	})
	h("split.grow", func(s core.State, p *Page, _ core.Command) (core.State, []core.Effect) {
		p.Ratio = min(0.8, p.Ratio+0.05)
		return s, nil
	})
	h("split.shrink", func(s core.State, p *Page, _ core.Command) (core.State, []core.Effect) {
		p.Ratio = max(0.2, p.Ratio-0.05)
		return s, nil
	})
	h("split.reset", func(s core.State, p *Page, _ core.Command) (core.State, []core.Effect) {
		p.Ratio = u.Ratio
		return s, nil
	})

	// Theme & density
	h("theme.cycle", func(s core.State, p *Page, _ core.Command) (core.State, []core.Effect) {
		p.ThemeIdx = (p.ThemeIdx + 1) % len(u.Themes)
		th := u.theme(p)
		p.info("theme: " + th.Name)
		return s, []core.Effect{core.CustomEffect{Kind: "theme", Data: th}}
	})
	h("density.cycle", func(s core.State, p *Page, _ core.Command) (core.State, []core.Effect) {
		i := slices.Index(densities, p.Density)
		p.Density = densities[(i+1)%len(densities)]
		th := u.theme(p)
		p.info("density: " + p.Density)
		return s, []core.Effect{core.CustomEffect{Kind: "theme", Data: th}}
	})

	// Discovery & service actions
	h("service.refresh", func(s core.State, p *Page, _ core.Command) (core.State, []core.Effect) {
		p.Loading = true
		return s, []core.Effect{u.loadEffect(p.Snapshot, p.Provenance)}
	})
	h("service.provenance.toggle", func(s core.State, p *Page, _ core.Command) (core.State, []core.Effect) {
		p.Provenance = !p.Provenance
		p.Loading = true
		if p.Provenance {
			p.info("provenance enabled; refreshing...")
		} else {
			p.info("provenance disabled; refreshing...")
		}
		return s, []core.Effect{u.loadEffect(p.Snapshot, p.Provenance)}
	})
	h("scan.done", func(s core.State, p *Page, c core.Command) (core.State, []core.Effect) {
		p.Loading = false
		p.Loaded = true
		if err, ok := c.Args["error"].(error); ok && err != nil {
			p.fail("discovery failed: " + err.Error())
			return s, nil
		}
		if snap, ok := c.Args["value"].(Snapshot); ok {
			p.Snapshot = snap
			u.App.apply(snap)
			p.rebuild()
			p.reproject()
			u.syncMarkdown(p)
			if !snap.Complete {
				p.fail("incomplete discovery: " + strings.Join(snap.Problems, "; "))
			}
		}
		return s, nil
	})
	h("action.done", func(s core.State, p *Page, c core.Command) (core.State, []core.Effect) {
		if err, ok := c.Args["error"].(error); ok && err != nil {
			p.fail(err.Error())
			return s, nil
		}
		if res, ok := c.Args["value"].(actionResult); ok {
			if res.Msg != "" {
				p.note(res.Msg)
			}
			if res.Reload {
				p.Loading = true
				return s, []core.Effect{u.loadEffect(p.Snapshot, p.Provenance)}
			}
		}
		return s, nil
	})

	// Open endpoint in browser: explicit scheme form -> confirm exact URL -> revalidate & open
	h("endpoint.open", func(s core.State, p *Page, _ core.Command) (core.State, []core.Effect) {
		ent, ok := p.focusedEntry()
		if !ok {
			p.warn("no endpoint selected")
			return s, nil
		}
		if ent.Service.Stale || !ent.Service.Verified() {
			p.fail("endpoint identity is unavailable or stale; refresh before opening")
			return s, nil
		}
		if ent.Endpoint.Transport != "tcp" {
			p.fail("only TCP endpoints can be opened in a browser; UDP is a bound socket")
			return s, nil
		}
		specs := []core.ParamSpec{
			{
				Name:        "scheme",
				Type:        core.ParamString,
				Required:    true,
				Enum:        []string{"http", "https"},
				Default:     "http",
				Description: "Web scheme to open (a port does not advertise http vs https)",
			},
		}
		m := form.New("Open "+endpointLabel(ent.Endpoint), specs, map[string]any{"scheme": "http"})
		m.Editing = false
		return openModal(s, modalForm, "form", openFormData{
			Service:  ent.Service,
			Endpoint: ent.Endpoint,
			M:        m,
		}), nil
	})
	for _, id := range []string{form.CmdInsert, form.CmdBackspace, form.CmdToggle, form.CmdSubmit, form.CmdCancel} {
		scoped("form", id, u.formCmd)
	}
	h("endpoint.open.apply", func(s core.State, p *Page, c core.Command) (core.State, []core.Effect) {
		svc, _ := c.Args["service"].(Service)
		ep, _ := c.Args["endpoint"].(Endpoint)
		scheme := c.Arg("scheme")
		return s, []core.Effect{u.asyncAction(func(ctx context.Context) (actionResult, error) {
			target, err := u.App.validateAndOpen(ctx, svc, ep, scheme)
			if err != nil {
				return actionResult{}, err
			}
			return actionResult{Msg: "opened " + target}, nil
		})}
	})

	// Yank endpoint URL/address to clipboard
	h("endpoint.yank", func(s core.State, p *Page, _ core.Command) (core.State, []core.Effect) {
		ent, ok := p.focusedEntry()
		if !ok {
			p.warn("no endpoint selected")
			return s, nil
		}
		text := endpointYankText(ent.Endpoint)
		if u.App.clipboard != nil {
			if err := u.App.clipboard(text); err != nil {
				p.fail("yank failed: " + err.Error())
				return s, nil
			}
		}
		p.note("yanked " + text)
		return s, nil
	})

	// Kill service process: confirm with PID & birth -> revalidate & signal
	h("service.kill", func(s core.State, p *Page, _ core.Command) (core.State, []core.Effect) {
		ent, ok := p.focusedEntry()
		if !ok {
			p.warn("no service selected")
			return s, nil
		}
		if ent.Service.Stale || !ent.Service.Verified() {
			p.fail("selected service has no verified process birth or is stale; refresh first")
			return s, nil
		}
		msg := fmt.Sprintf("Send SIGTERM to %s (PID %d)?\n\nEndpoint: %s\nBirth: %s (%s=%s)\n\nProcess birth is re-verified immediately before signalling.",
			ent.Service.Command, ent.Service.PID, endpointLabel(ent.Endpoint),
			ent.Service.BootID, ent.Service.StartKind, ent.Service.StartValue)
		return openModal(s, modalConfirm, "confirm", confirmData{
			Title: "Signal Service Process",
			Text:  msg,
			Action: core.Command{
				ID:   "service.kill.apply",
				Args: map[string]any{"service": ent.Service},
			},
		}), nil
	})
	h("service.kill.apply", func(s core.State, _ *Page, c core.Command) (core.State, []core.Effect) {
		svc, _ := c.Args["service"].(Service)
		return s, []core.Effect{u.asyncAction(func(ctx context.Context) (actionResult, error) {
			if err := u.App.validateAndKill(ctx, svc, syscall.SIGTERM); err != nil {
				return actionResult{}, err
			}
			return actionResult{
				Msg:    fmt.Sprintf("sent SIGTERM to %s (pid %d)", svc.Command, svc.PID),
				Reload: true,
			}, nil
		})}
	})

	// Palette, help, confirm, close
	h("palette.open", func(s core.State, p *Page, _ core.Command) (core.State, []core.Effect) {
		var items []picker.Item
		for _, sp := range u.Specs {
			if !slices.Contains(sp.Tags, "user") {
				continue
			}
			items = append(items, picker.Item{ID: sp.ID, Title: sp.ID, Subtitle: sp.Description})
		}
		m := picker.New("Commands", items)
		m.MatchMode = picker.MatchMode(p.Match)
		return openModal(s, modalPalette, "palette", m), nil
	})
	for _, id := range []string{"palette.insert", "palette.backspace", "palette.close", picker.CmdConfirm, picker.CmdModeCycle} {
		scoped("palette", id, u.paletteCmd)
	}
	h("help.open", func(s core.State, _ *Page, _ core.Command) (core.State, []core.Effect) {
		return openModal(s, modalHelp, "help", 0), nil
	})
	h("help.close", func(s core.State, _ *Page, _ core.Command) (core.State, []core.Effect) {
		return closeModal(s, modalHelp), nil
	})
	h("confirm.yes", func(s core.State, _ *Page, _ core.Command) (core.State, []core.Effect) {
		d, ok := modalData(s, modalConfirm).(confirmData)
		s = closeModal(s, modalConfirm)
		if !ok {
			return s, nil
		}
		return s, []core.Effect{dispatchCmd(d.Action)}
	})
	h("confirm.no", func(s core.State, p *Page, _ core.Command) (core.State, []core.Effect) {
		p.info("cancelled")
		return closeModal(s, modalConfirm), nil
	})
	h("app.close", func(s core.State, _ *Page, _ core.Command) (core.State, []core.Effect) {
		return s, []core.Effect{core.QuitEffect{}}
	})

	return e
}

func (u *UI) loadEffect(old Snapshot, provenance bool) core.Effect {
	return core.AsyncEffect{
		Slot:    "scan",
		Command: "scan.done",
		Run: func(ctx context.Context) (any, error) {
			return u.App.collect(ctx, old, provenance), nil
		},
	}
}

func (u *UI) asyncAction(fn func(context.Context) (actionResult, error)) core.Effect {
	return core.AsyncEffect{
		Command: "action.done",
		Run: func(ctx context.Context) (any, error) {
			return fn(ctx)
		},
	}
}

func (u *UI) scrollModal(id string) pageFn {
	return func(s core.State, _ *Page, c core.Command) (core.State, []core.Effect) {
		step := max(c.Count, 1)
		delta := 0
		switch c.ID {
		case "motion.down":
			delta = step
		case "motion.up":
			delta = -step
		case "motion.page.down", "motion.half.down":
			delta = 10 * step
		case "motion.page.up", "motion.half.up":
			delta = -10 * step
		case "motion.top":
			delta = -1 << 20
		case "motion.bottom":
			delta = 1 << 20
		}
		switch d := modalData(s, id).(type) {
		case int:
			return setModalData(s, id, max(0, d+delta)), nil
		case confirmData:
			d.Off = max(0, d.Off+delta)
			return setModalData(s, id, d), nil
		}
		return s, nil
	}
}

func (u *UI) paletteCmd(s core.State, _ *Page, c core.Command) (core.State, []core.Effect) {
	if c.ID == "palette.close" {
		return closeModal(s, modalPalette), nil
	}
	orig, ok := modalData(s, modalPalette).(*picker.Model)
	if !ok || orig == nil {
		return s, nil
	}
	m := *orig
	switch c.ID {
	case "palette.insert":
		c = core.Command{ID: input.CmdInsert, Args: c.Args}
	case "palette.backspace":
		c = core.Command{ID: input.CmdBackspace}
	}
	picked, _ := m.HandleCommand(c)
	if picked != nil {
		s = closeModal(s, modalPalette)
		return s, []core.Effect{dispatchCmd(core.Command{ID: picked.ID, Source: "palette", Actor: core.Actor{Kind: "user"}})}
	}
	return setModalData(s, modalPalette, &m), nil
}

func (u *UI) formCmd(s core.State, p *Page, c core.Command) (core.State, []core.Effect) {
	fd, ok := modalData(s, modalForm).(openFormData)
	if !ok || fd.M == nil {
		return s, nil
	}
	m := *fd.M
	m.Values = maps.Clone(fd.M.Values)
	m.Errors = maps.Clone(fd.M.Errors)
	fd.M = &m
	if c.ID == form.CmdInsert && c.Arg("text") == " " && (m.KindAt(m.ActiveIdx) == form.KindBool || m.KindAt(m.ActiveIdx) == form.KindEnum) {
		c = core.Command{ID: form.CmdToggle}
	}
	res, _ := m.HandleCommand(c)
	switch {
	case res.Cancelled:
		p.info("cancelled")
		return closeModal(s, modalForm), nil
	case res.Submitted:
		s = closeModal(s, modalForm)
		scheme := strings.TrimSpace(fmt.Sprint(res.Values["scheme"]))
		target, err := browserURL(fd.Endpoint, scheme)
		if err != nil {
			p.fail(err.Error())
			return s, nil
		}
		return openModal(s, modalConfirm, "confirm", confirmData{
			Title: "Confirm Browser Open",
			Text:  "Open " + target + " in the browser?\n\nThe process birth and listening socket are checked again first.",
			Action: core.Command{
				ID: "endpoint.open.apply",
				Args: map[string]any{
					"service":  fd.Service,
					"endpoint": fd.Endpoint,
					"scheme":   scheme,
				},
			},
		}), nil
	case len(res.ErrorFields) > 0:
		var msgs []string
		for _, name := range res.ErrorFields {
			msgs = append(msgs, name+": "+m.Errors[name])
		}
		p.fail("form error: " + strings.Join(msgs, "; "))
	}
	return setModalData(s, modalForm, fd), nil
}

func newShell(u *UI) (*otea.Shell, tea.Cmd) {
	p := Page{
		Match:      u.Match,
		Ratio:      u.Ratio,
		Detail:     u.Detail,
		Density:    u.Density,
		Provenance: u.Provenance,
		Sort:       "port",
		MD:         markdown.New("Detail", ""),
	}
	p.Grid = *table.New(gridColumns, nil)
	if len(u.Notes) > 0 {
		p.warn(strings.Join(u.Notes, " · "))
	}
	u.syncMarkdown(&p)
	initial := core.NewState(core.Frame{ID: pageID, FocusID: nodeGrid, Mode: "normal", Data: p})
	sh := otea.New(newEngine(u), initial, u.view, u.theme(&p))
	sh.OnPassThrough = func(e core.PassToWidgetEffect) tea.Cmd {
		if e.Mouse == nil || e.NodeID != nodeGrid {
			return nil
		}
		id := map[string]string{"wheeldown": "motion.down", "wheelup": "motion.up"}[e.Mouse.Button]
		if id == "" {
			return nil
		}
		return func() tea.Msg { return core.CommandEvent{Command: core.Command{ID: id, Count: 3, Source: "mouse"}} }
	}
	sh.OnCustom = func(e core.CustomEffect) tea.Cmd {
		switch d := e.Data.(type) {
		case core.Command:
			if e.Kind == "dispatch" {
				return func() tea.Msg { return core.CommandEvent{Command: d} }
			}
		case ui.Theme:
			sh.Theme = d
		}
		return nil
	}
	var cmd tea.Cmd
	if u.LoadOnOpen {
		_, cmd = sh.Update(core.CommandEvent{Command: core.Command{ID: "service.refresh", Source: "startup", Actor: core.Actor{Kind: "system"}}})
	}
	return sh, cmd
}

type startupModel struct {
	*otea.Shell
	cmd tea.Cmd
}

func (s startupModel) Init() tea.Cmd { return s.cmd }

func (a *App) runTUI(cfg UIConfig) error {
	sh, cmd := newShell(newUI(a, cfg))
	_, err := tea.NewProgram(startupModel{sh, cmd}, tea.WithInput(a.in), tea.WithOutput(a.out)).Run()
	if errors.Is(err, tea.ErrProgramKilled) {
		return nil
	}
	return err
}
