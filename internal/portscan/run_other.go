//go:build !windows

package portscan

import (
	"context"
	"os/exec"
)

// runTool runs a command-line tool and returns its standard output.
func runTool(ctx context.Context, name string, args ...string) ([]byte, error) {
	return exec.CommandContext(ctx, name, args...).Output()
}
