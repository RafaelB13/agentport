// Package portscan lists the TCP ports that are listening on the machine the
// MCP server runs on, together with the process that owns each one. It is the
// data source behind an agent-driven "Ports" view, similar to the one in VS
// Code.
//
// Scan reads the kernel's socket tables: /proc/net/tcp and /proc/net/tcp6 on
// Linux (owners are resolved by walking /proc/<pid>/fd), and lsof on macOS.
// Other platforms return ErrUnsupported. The parsers are pure functions and
// the procfs root is a parameter, so the logic is tested with fixtures under
// testdata/ on every platform.
//
// Results are deduplicated by port (an IPv4 and an IPv6 socket on the same
// port become one entry, preferring the more specific bind address), filtered
// by Options, and sorted by port. Processes the caller cannot inspect keep
// PID 0 and an empty Process instead of producing an error.
//
// Each listener is then named (name.go). When one may belong to a container
// (a proxy process such as docker-proxy, rootlesskit or com.docker.backend, an
// owner this user cannot see, or a container id in /proc/<pid>/cgroup), the
// running containers are listed once, through the Engine API on a local
// socket or else the docker or podman CLI, within 1.5 s and with a short
// cache; published host ports and cgroup ids map listeners to containers, with
// their image and compose labels. Other listeners get the project around their
// working directory (a few stats, no directory listing) and the framework
// their command line shows. DisplayName picks the name to show from all that.
// A missing engine, a denied socket or a timeout leaves the fields empty.
//
// Last, the scan reads what each owner uses (usage.go): the container's cgroup
// or the listening process (procfs on Linux, one ps call on macOS) gives the
// resident memory and the CPU time, and the CPU share is the CPU time used
// since the previous scan of the same process or container. The first scan
// has memory only; KeepUsageSamples keeps the samples of a short-lived
// process in a file.
//
// The package is self-contained: it imports nothing from the rest of the
// repository.
package portscan
