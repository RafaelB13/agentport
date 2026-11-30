// The logic of the logs view: following without repeating lines, the buffer
// cap, the timestamp of a line and the download name. It is plain JavaScript
// so the Go tests can run it in Node as is (internal/companion/service_ui_test.go).

// MAX_LINES is how many lines the view keeps; older ones are dropped.
export const MAX_LINES = 10000;

// followStart says what a follow resumes from: the snapshot's cursor (a unix
// second on the server's clock) and the lines of that second already shown,
// which the follow prints again.
export function followStart(lines, boundary) {
  const count = Math.max(0, Math.min(boundary || 0, lines.length));
  return { pending: lines.slice(lines.length - count) };
}

// dropRepeated removes from incoming the lines still pending (each one once),
// and returns the lines to show and what is still pending.
export function dropRepeated(pending, incoming) {
  if (!pending.length) return { lines: incoming, pending };
  const left = pending.slice();
  const lines = [];
  for (const line of incoming) {
    const at = left.indexOf(line);
    if (at >= 0) {
      left.splice(at, 1);
    } else {
      lines.push(line);
    }
  }
  return { lines, pending: left };
}

// appendCapped adds lines to the buffer and keeps the newest max of them.
export function appendCapped(buffer, lines, max = MAX_LINES) {
  const next = lines.length ? buffer.concat(lines) : buffer;
  return next.length > max ? next.slice(next.length - max) : next;
}

// The timestamp a line starts with: docker's RFC 3339 (2026-11-27T19:47:50.123456789Z)
// or journalctl's short-iso (2026-11-27T19:47:50+0000).
const STAMP = /^(\d{4}-\d{2}-\d{2}T\d{2}:\d{2}:\d{2}(?:\.\d+)?(?:Z|[+-]\d{2}:?\d{2})) /;

// splitStamp splits a line into its timestamp and the rest; the timestamp is
// '' when the line has none.
export function splitStamp(line) {
  const match = STAMP.exec(line);
  if (!match) return ['', line];
  return [match[1], line.slice(match[0].length)];
}

// logFileName is the name of a downloaded log: the service, the port and the
// time, in characters every file system accepts.
export function logFileName(name, port, date) {
  const safe = String(name || 'service')
    .toLowerCase()
    .replace(/[^a-z0-9_-]+/g, '-')
    .replace(/^-+|-+$/g, '')
    .slice(0, 48) || 'service';
  const pad = (n) => String(n).padStart(2, '0');
  const stamp =
    date.getFullYear() + pad(date.getMonth() + 1) + pad(date.getDate()) + '-' + pad(date.getHours()) + pad(date.getMinutes()) + pad(date.getSeconds());
  return 'agentport-' + safe + '-' + port + '-' + stamp + '.txt';
}
