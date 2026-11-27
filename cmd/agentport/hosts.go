package main

import (
	"errors"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/rafaelb13/agentport/internal/control"
	"github.com/rafaelb13/agentport/internal/daemon"
	"github.com/rafaelb13/agentport/internal/i18n"
)

// runHosts prints /etc/hosts lines for the named addresses the bridge serves.
// It never writes the file.
func runHosts(args []string) error {
	if len(args) != 0 {
		return errors.New("usage: agentport hosts")
	}
	state, err := daemon.LoadState()
	if err != nil || !control.Healthy(state) {
		return errors.New("bridge: unavailable (start the Companion with `agentport companion start <profile>`)")
	}
	info, err := control.ProxyInfo(state)
	if err != nil {
		return fmt.Errorf("read the named addresses: %w", err)
	}
	return writeHosts(os.Stdout, info)
}

// writeHosts writes one 127.0.0.1 and one ::1 line per named address.
func writeHosts(w io.Writer, info daemon.ProxyInfo) error {
	if len(info.Hostnames) == 0 {
		_, err := fmt.Fprintln(w, i18n.T("No named addresses are open."))
		return err
	}
	var b strings.Builder
	fmt.Fprintln(&b, "# "+i18n.T("agentport named addresses: add these lines to /etc/hosts yourself (sudo). Browsers do not need them."))
	for _, host := range info.Hostnames {
		fmt.Fprintf(&b, "127.0.0.1\t%s\n::1\t%s\n", host, host)
	}
	_, err := io.WriteString(w, b.String())
	return err
}
