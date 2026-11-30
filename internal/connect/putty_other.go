//go:build !windows

package connect

import "context"

// puttySessions is empty outside Windows: PuTTY keeps its sessions in the
// Windows registry.
func puttySessions(context.Context, Runner) []PuTTYSession { return nil }
