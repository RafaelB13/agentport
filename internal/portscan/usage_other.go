//go:build !linux && !darwin

package portscan

import "context"

// readUsage reads nothing on this platform: no CPU or memory is reported.
func readUsage(context.Context, []Listener) []usageReading {
	return nil
}
