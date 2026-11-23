// Command o-services lists the local processes that listen on TCP ports or
// hold bound UDP sockets, with each process's PID, cwd and, where TUIOS can
// prove it, the pane, agent and project that started it. A selected TCP
// endpoint opens in the browser with an explicit http or https scheme.
package main

import (
	"io"
	"os"

	"ofam.dev/oden"
)

var version = "0.2.0"

func main() {
	os.Exit(oden.Report(os.Stderr, progName(), Main(os.Args[1:], os.Stdin, os.Stdout, os.Stderr)))
}

func progName() string {
	if parent := os.Getenv("ODEN_PARENT"); parent != "" {
		return parent + " services"
	}
	return "o-services"
}

// Main runs one CLI call or the TUI against the real host.
func Main(args []string, in io.Reader, out, errOut io.Writer) error {
	a := newApp(in, out, errOut, newSystem(), readMetadata, openBrowser)
	return a.RunCLI(args)
}
