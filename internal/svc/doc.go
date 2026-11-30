// Package svc reads the logs of the service behind a listening port, and
// restarts it, on the machine it runs on (the server). It backs
// `agentport svc`, which the Companion runs over SSH for the panel, and the
// read-only service_logs MCP tool.
//
// A port is resolved with the same scan as `agentport ports` (portscan):
//
//   - a docker or podman container (published port, or host network):
//     `docker logs` / `podman logs`, `docker restart`;
//   - a process in a systemd service unit, read from /proc/<pid>/cgroup (cgroup
//     v1 and v2): `journalctl -u`, with --user for a unit of the user's own
//     manager; only user units are restarted (`systemctl --user restart`), a
//     system unit gets the sudo command to run instead;
//   - any other process: no logs and no restart. Log files are never guessed.
//
// Every command is an argv run without a shell. Container ids are checked to
// be hex and unit names to be plain systemd names before they reach one, and a
// restart resolves the port again and refuses when its owner changed.
package svc
