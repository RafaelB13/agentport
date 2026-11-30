//go:build linux

package portscan

import (
	"context"
	"os"
	"path/filepath"
	"strconv"
	"sync"
)

const cgroupRoot = "/sys/fs/cgroup"

var (
	clockOnce  sync.Once
	clockTicks int64 = 100
)

// readUsage reads procfs and the containers' cgroups; it runs no command.
func readUsage(_ context.Context, ls []Listener) []usageReading {
	clockOnce.Do(func() {
		if auxv, err := os.ReadFile(filepath.Join(procfsRoot, "self", "auxv")); err == nil {
			clockTicks = parseAuxvClockTicks(auxv, strconv.IntSize/8)
		}
	})
	return readUsageAt(procfsRoot, cgroupRoot, os.Getuid(), clockTicks, ls)
}
