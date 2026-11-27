//go:build darwin

package portscan

import (
	"context"
	"os"
	"os/exec"
	"strings"
)

// readUsage asks ps once for the resident size, CPU time and start time of
// every listener's process. A container's use is not readable here: Docker
// Desktop runs containers in a VM.
func readUsage(ctx context.Context, ls []Listener) []usageReading {
	pids := usagePIDs(ls)
	if len(pids) == 0 {
		return nil
	}
	cmd := exec.CommandContext(ctx, "ps", "-o", "pid=", "-o", "rss=", "-o", "time=", "-o", "lstart=", "-p", strings.Join(pids, ","))
	cmd.Env = append(os.Environ(), "LC_ALL=C") // lstart in English, whatever the locale
	out, err := cmd.Output()
	if err != nil && len(out) == 0 {
		return nil
	}
	return usageFromPs(ls, parsePsUsage(string(out)))
}
