//go:build windows

package connect

import "context"

// puttyRegistryKey holds one subkey per saved PuTTY session.
const puttyRegistryKey = `HKCU\Software\SimonTatham\PuTTY\Sessions`

// puttySessions reads PuTTY's saved sessions with `reg query`, which only
// reads the registry.
func puttySessions(ctx context.Context, run Runner) []PuTTYSession {
	if run == nil {
		return nil
	}
	queryCtx, cancel := context.WithTimeout(ctx, resolveTimeout)
	defer cancel()
	stdout, _, code, err := run(queryCtx, "reg", "query", puttyRegistryKey, "/s")
	if err != nil || code != 0 {
		return nil
	}
	return ParsePuTTYRegistry(string(stdout))
}
