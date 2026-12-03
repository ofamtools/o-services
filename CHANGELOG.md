# Changelog

## Unreleased

- Deps: ochazuke v1.31.0 and oden v1.1.0 (from v1.0.0). The help window's binding filters no longer read `Binding.Hidden` (removed in ochazuke v1.26). New `TestHelpWindowMoves` opens `?` and checks `j` and `G` scroll it.
- Fixed: `Version` (was the `version` var, fixed at `0.2.0`) is set by `-ldflags "-X main.Version=..."`, defaulting to the build's module version or VCS revision.

## v0.5.0

- Changed: requires ochazuke v0.134.0 and oden v0.5.1 (from v0.110.1 and v0.3.0). The lexicon word list is merged with ochazuke's. `service` and `endpoint` carry the standard noun scaffold (dynamic list, show, yank, history, watch) through their facts stores; they are read-only discovery snapshots, so archive, create and edit stay unavailable. A direct run from a pane records its pane and session through the library's `MTM_*` actor reading.
- Changed, breaking: the `TUIOS_*` fallback for pane variables is gone; only `MTM_*` is read (`MTM_SERVER` names the provenance namespace).
- The CLI has one command that is not a catalog verb, `view`; it only launches the TUI, so it stays a command.
