package portscan

import (
	"bufio"
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"io"
	"math"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Resource use: how much CPU and memory the owner of each port takes, read
// during the scan with no extra process or engine call on Linux (procfs and
// the container's cgroup) and one ps call on macOS. CPU is a rate, so it needs
// two readings: the first scan of a process gives only its memory, and each
// later scan the CPU share since the one before.

// usageReading is one raw reading of what a listener's owner uses.
type usageReading struct {
	key     string // identifies the process (pid and start time) or the container
	cpuUsec int64  // CPU time used so far, user and system, in microseconds
	hasCPU  bool
	mem     int64 // resident memory in bytes; 0 when unknown
}

// cpuSample is the previous CPU reading of a key, and the share it gave.
type cpuSample struct {
	CPUUsec int64   `json:"cpu_usec"`
	At      int64   `json:"at"` // wall clock, Unix nanoseconds: samples may come from an earlier process
	Pct     float64 `json:"pct,omitempty"`
	HasPct  bool    `json:"has_pct,omitempty"`
}

const (
	// minCPUInterval: a rescan sooner than this repeats the last share rather
	// than measuring a noisy instant.
	minCPUInterval = 500 * time.Millisecond
	// maxCPUAge: an older sample is not used, so the share stays recent.
	maxCPUAge = 10 * time.Minute
	// maxUsageFile caps what is read from the samples file.
	maxUsageFile = 1 << 20
)

// usageSampler turns readings into CPU shares, keeping the previous sample of
// each process or container. A short-lived scanner (`agentport ports`, which
// the Companion runs over SSH for every scan) keeps the samples in a file
// between runs; a long-lived one keeps them in memory.
type usageSampler struct {
	read func(ctx context.Context, ls []Listener) []usageReading
	now  func() time.Time

	mu   sync.Mutex
	prev map[string]cpuSample
	file string
}

// defaultUsage is used by Scan.
var defaultUsage = &usageSampler{read: readUsage, now: time.Now}

// KeepUsageSamples makes Scan keep its CPU samples in the file at path, so a
// process that scans once and exits can still report CPU on its next run.
// An empty path keeps them in memory only.
func KeepUsageSamples(path string) {
	defaultUsage.mu.Lock()
	defer defaultUsage.mu.Unlock()
	defaultUsage.file = path
}

// fill sets MemBytes and CPUPercent on the listeners whose owner could be read.
func (s *usageSampler) fill(ctx context.Context, ls []Listener) {
	if len(ls) == 0 || s.read == nil {
		return
	}
	readings := s.read(ctx, ls)
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.file != "" {
		s.prev = loadSamples(s.file)
	}
	if s.prev == nil {
		s.prev = map[string]cpuSample{}
	}
	now := s.now()
	seen := map[string]cpuSample{}
	for i := range ls {
		if i >= len(readings) {
			break
		}
		r := readings[i]
		if r.mem > 0 {
			ls[i].MemBytes = r.mem
		}
		if !r.hasCPU || r.key == "" {
			continue
		}
		if pct, ok := s.cpu(r.key, r.cpuUsec, now); ok {
			ls[i].CPUPercent = &pct
		}
		seen[r.key] = s.prev[r.key]
	}
	s.prev = seen // processes that are gone are forgotten
	if s.file != "" {
		saveSamples(s.file, seen)
	}
}

// cpu records a reading and returns the CPU share since the previous one, in
// percent of one core (a busy multi-threaded process can pass 100).
func (s *usageSampler) cpu(key string, cpuUsec int64, now time.Time) (float64, bool) {
	prev, ok := s.prev[key]
	elapsed := time.Duration(now.UnixNano() - prev.At)
	if ok && elapsed >= 0 && elapsed < minCPUInterval && cpuUsec >= prev.CPUUsec {
		return prev.Pct, prev.HasPct // too soon: keep the older sample and its share
	}
	next := cpuSample{CPUUsec: cpuUsec, At: now.UnixNano()}
	if ok && elapsed > 0 && elapsed <= maxCPUAge && cpuUsec >= prev.CPUUsec {
		next.Pct = cpuPercent(cpuUsec-prev.CPUUsec, elapsed)
		next.HasPct = true
	}
	s.prev[key] = next
	return next.Pct, next.HasPct
}

// cpuPercent is the share of one core that used CPU time over elapsed wall
// time, rounded to a tenth.
func cpuPercent(usedUsec int64, elapsed time.Duration) float64 {
	if elapsed <= 0 || usedUsec < 0 {
		return 0
	}
	pct := float64(usedUsec) / float64(elapsed.Microseconds()) * 100
	return math.Round(pct*10) / 10
}

func loadSamples(path string) map[string]cpuSample {
	file, err := os.Open(path)
	if err != nil {
		return nil
	}
	defer file.Close()
	var samples map[string]cpuSample
	if json.NewDecoder(io.LimitReader(file, maxUsageFile)).Decode(&samples) != nil {
		return nil
	}
	return samples
}

// saveSamples writes the samples privately and atomically. It is best effort.
func saveSamples(path string, samples map[string]cpuSample) {
	data, err := json.Marshal(samples)
	if err != nil {
		return
	}
	dir := filepath.Dir(path)
	if os.MkdirAll(dir, 0o700) != nil {
		return
	}
	tmp, err := os.CreateTemp(dir, ".usage-*.json")
	if err != nil {
		return
	}
	_, werr := tmp.Write(data)
	cerr := tmp.Close()
	if werr != nil || cerr != nil || os.Rename(tmp.Name(), path) != nil {
		_ = os.Remove(tmp.Name())
	}
}

// procStat is what /proc/<pid>/stat says about CPU time and start time, in
// clock ticks.
type procStat struct {
	utime, stime, starttime uint64
}

// parseProcStat reads /proc/<pid>/stat. The command name, field 2, sits in
// parentheses and may itself hold spaces and parentheses, so the fields are
// counted from the last ")": utime and stime are fields 14 and 15, starttime 22.
func parseProcStat(data string) (procStat, bool) {
	end := strings.LastIndexByte(data, ')')
	if end < 0 {
		return procStat{}, false
	}
	fields := strings.Fields(data[end+1:])
	// fields[0] is field 3 (state).
	if len(fields) < 20 {
		return procStat{}, false
	}
	utime, err1 := strconv.ParseUint(fields[11], 10, 64)
	stime, err2 := strconv.ParseUint(fields[12], 10, 64)
	start, err3 := strconv.ParseUint(fields[19], 10, 64)
	if err1 != nil || err2 != nil || err3 != nil {
		return procStat{}, false
	}
	return procStat{utime: utime, stime: stime, starttime: start}, true
}

// parseStatusRSS reads VmRSS from /proc/<pid>/status, in bytes. Kernel
// threads have none.
func parseStatusRSS(data string) (int64, bool) {
	for _, line := range strings.Split(data, "\n") {
		rest, ok := strings.CutPrefix(line, "VmRSS:")
		if !ok {
			continue
		}
		fields := strings.Fields(rest)
		if len(fields) == 0 {
			return 0, false
		}
		kb, err := strconv.ParseInt(fields[0], 10, 64)
		if err != nil || kb <= 0 {
			return 0, false
		}
		return kb * 1024, true
	}
	return 0, false
}

// atClkTck is the auxiliary vector entry that holds the clock tick rate.
const atClkTck = 17

// parseAuxvClockTicks finds AT_CLKTCK in /proc/self/auxv, a list of
// native-endian (type, value) words. It returns 100, the rate of every common
// Linux build, when the entry is missing.
func parseAuxvClockTicks(auxv []byte, wordSize int) int64 {
	pair := 2 * wordSize
	for i := 0; i+pair <= len(auxv); i += pair {
		var key, value uint64
		if wordSize == 8 {
			key = binary.NativeEndian.Uint64(auxv[i:])
			value = binary.NativeEndian.Uint64(auxv[i+8:])
		} else {
			key = uint64(binary.NativeEndian.Uint32(auxv[i:]))
			value = uint64(binary.NativeEndian.Uint32(auxv[i+4:]))
		}
		if key == 0 {
			break
		}
		if key == atClkTck && value > 0 && value < 1e6 {
			return int64(value)
		}
	}
	return 100
}

// cgroupUsage reads the memory and the CPU time of a cgroup. In a v2 (unified)
// hierarchy dir holds memory.current, memory.stat and cpu.stat (usage_usec);
// in v1 the memory controller has memory.usage_in_bytes and memory.stat, and
// cpuDir (the cpuacct controller) cpuacct.usage in nanoseconds. Memory leaves
// out the inactive page cache, as docker stats does.
func cgroupUsage(v2 bool, dir, cpuDir string) (mem int64, cpuUsec int64, hasMem, hasCPU bool) {
	if v2 {
		if current, ok := readInt(filepath.Join(dir, "memory.current")); ok {
			mem, hasMem = current-statValue(filepath.Join(dir, "memory.stat"), "inactive_file", current), true
		}
		if usage, ok := statKey(filepath.Join(dir, "cpu.stat"), "usage_usec"); ok {
			cpuUsec, hasCPU = usage, true
		}
		return mem, cpuUsec, hasMem, hasCPU
	}
	if usage, ok := readInt(filepath.Join(dir, "memory.usage_in_bytes")); ok {
		mem, hasMem = usage-statValue(filepath.Join(dir, "memory.stat"), "total_inactive_file", usage), true
	}
	if ns, ok := readInt(filepath.Join(cpuDir, "cpuacct.usage")); ok {
		cpuUsec, hasCPU = ns/1000, true
	}
	return mem, cpuUsec, hasMem, hasCPU
}

// statValue returns key from a "key value" stat file, or 0 when it is missing
// or not below limit (so subtracting it never makes memory negative).
func statValue(path, key string, limit int64) int64 {
	if v, ok := statKey(path, key); ok && v >= 0 && v < limit {
		return v
	}
	return 0
}

// statKey reads one key of a "key value" file such as cpu.stat or memory.stat.
func statKey(path, key string) (int64, bool) {
	data, err := os.ReadFile(path)
	if err != nil {
		return 0, false
	}
	sc := bufio.NewScanner(bytes.NewReader(data))
	for sc.Scan() {
		k, v, ok := strings.Cut(sc.Text(), " ")
		if ok && k == key {
			n, err := strconv.ParseInt(strings.TrimSpace(v), 10, 64)
			return n, err == nil
		}
	}
	return 0, false
}

// readInt reads a file holding one integer, such as memory.current.
func readInt(path string) (int64, bool) {
	data, err := os.ReadFile(path)
	if err != nil {
		return 0, false
	}
	n, err := strconv.ParseInt(strings.TrimSpace(string(data)), 10, 64)
	return n, err == nil
}

// psUsage is one row of `ps -o pid=,rss=,time=,lstart= -p ...`.
type psUsage struct {
	rssKB   int64
	cpuUsec int64
	started string
}

// parsePsUsage reads `ps -o pid=,rss=,time=,lstart=` rows: the pid, the
// resident size in KiB, the CPU time ("1:02.50", "12:01:02" or "2-03:04:05")
// and the start time, which is five words ("Thu Nov 27 10:00:00 2026").
func parsePsUsage(out string) map[int]psUsage {
	rows := map[int]psUsage{}
	for _, line := range strings.Split(out, "\n") {
		f := strings.Fields(line)
		if len(f) < 8 {
			continue
		}
		pid, err1 := strconv.Atoi(f[0])
		rss, err2 := strconv.ParseInt(f[1], 10, 64)
		cpu, ok := parseCPUTime(f[2])
		if err1 != nil || err2 != nil || !ok {
			continue
		}
		rows[pid] = psUsage{rssKB: rss, cpuUsec: cpu, started: strings.Join(f[3:8], " ")}
	}
	return rows
}

// parseCPUTime reads a ps CPU time: [[days-]hours:]minutes:seconds[.fraction].
func parseCPUTime(s string) (int64, bool) {
	var days int64
	if d, rest, ok := strings.Cut(s, "-"); ok {
		n, err := strconv.ParseInt(d, 10, 64)
		if err != nil {
			return 0, false
		}
		days, s = n, rest
	}
	parts := strings.Split(s, ":")
	if len(parts) < 2 || len(parts) > 3 {
		return 0, false
	}
	seconds, err := strconv.ParseFloat(parts[len(parts)-1], 64)
	if err != nil || seconds < 0 {
		return 0, false
	}
	total := seconds
	unit := 60.0
	for i := len(parts) - 2; i >= 0; i-- {
		n, err := strconv.ParseInt(parts[i], 10, 64)
		if err != nil || n < 0 {
			return 0, false
		}
		total += float64(n) * unit
		unit *= 60
	}
	total += float64(days) * 86400
	return int64(math.Round(total * 1e6)), true
}

// usageFromPs matches ps rows to listeners. A container proxy's own use says
// nothing about the container, so it is skipped.
func usageFromPs(ls []Listener, rows map[int]psUsage) []usageReading {
	out := make([]usageReading, len(ls))
	for i, l := range ls {
		row, ok := rows[l.PID]
		if !ok || l.PID <= 0 || isContainerProxy(l.Process, l.Cmdline) {
			continue
		}
		out[i] = usageReading{key: "pid:" + strconv.Itoa(l.PID) + ":" + row.started, cpuUsec: row.cpuUsec, hasCPU: true,
			mem: row.rssKB * 1024}
	}
	return out
}

// usagePIDs lists the distinct pids whose use can be read, leaving out
// container proxies.
func usagePIDs(ls []Listener) []string {
	seen := map[int]bool{}
	var pids []string
	for _, l := range ls {
		if l.PID > 0 && !seen[l.PID] && !isContainerProxy(l.Process, l.Cmdline) {
			seen[l.PID] = true
			pids = append(pids, strconv.Itoa(l.PID))
		}
	}
	return pids
}

// readUsageAt reads each listener's use from a procfs tree and a cgroup tree
// (parameters, so tests use fixtures). A container is read from its cgroup,
// which covers all its processes; when that is not readable, a container's
// own process (host network) falls back to the process. Other listeners read
// the listening process only, not its children.
func readUsageAt(procRoot, cgRoot string, uid int, clk int64, ls []Listener) []usageReading {
	out := make([]usageReading, len(ls))
	procs := map[int]usageReading{}
	groups := map[string]usageReading{}
	for i, l := range ls {
		if l.fullID != "" {
			r, seen := groups[l.fullID]
			if !seen {
				r = readContainerCgroup(cgRoot, l.fullID, uid)
				groups[l.fullID] = r
			}
			if r.mem > 0 || r.hasCPU {
				out[i] = r
				continue
			}
		}
		if l.PID <= 0 || isContainerProxy(l.Process, l.Cmdline) {
			continue
		}
		r, seen := procs[l.PID]
		if !seen {
			r = readProcUsage(procRoot, l.PID, clk)
			procs[l.PID] = r
		}
		out[i] = r
	}
	return out
}

// readProcUsage reads one process's CPU time and resident memory.
func readProcUsage(procRoot string, pid int, clk int64) usageReading {
	dir := filepath.Join(procRoot, strconv.Itoa(pid))
	var r usageReading
	if data, err := os.ReadFile(filepath.Join(dir, "stat")); err == nil {
		if st, ok := parseProcStat(string(data)); ok && clk > 0 {
			r.key = "pid:" + strconv.Itoa(pid) + ":" + strconv.FormatUint(st.starttime, 10)
			r.cpuUsec = int64((st.utime + st.stime) * 1e6 / uint64(clk))
			r.hasCPU = true
		}
	}
	if data, err := os.ReadFile(filepath.Join(dir, "status")); err == nil {
		if rss, ok := parseStatusRSS(string(data)); ok {
			r.mem = rss
		}
	}
	return r
}

// readContainerCgroup finds a container's cgroup among the places docker
// (systemd and cgroupfs drivers, rootless), podman and nerdctl put it, with a
// few stats and no directory listing, and reads it.
func readContainerCgroup(cgRoot, id string, uid int) usageReading {
	_, err := os.Stat(filepath.Join(cgRoot, "cgroup.controllers"))
	v2 := err == nil
	user := "user.slice/user-" + strconv.Itoa(uid) + ".slice/user@" + strconv.Itoa(uid) + ".service/user.slice/"
	rels := []string{
		"system.slice/docker-" + id + ".scope",
		"docker/" + id,
		"machine.slice/libpod-" + id + ".scope",
		"system.slice/nerdctl-" + id + ".scope",
		user + "docker-" + id + ".scope",
		user + "libpod-" + id + ".scope",
	}
	for _, rel := range rels {
		dir, cpuDir := filepath.Join(cgRoot, rel), ""
		if !v2 {
			dir = filepath.Join(cgRoot, "memory", rel)
			cpuDir = filepath.Join(cgRoot, "cpuacct", rel)
			if _, err := os.Stat(cpuDir); err != nil {
				cpuDir = filepath.Join(cgRoot, "cpu,cpuacct", rel)
			}
		}
		if _, err := os.Stat(dir); err != nil {
			continue
		}
		mem, cpu, hasMem, hasCPU := cgroupUsage(v2, dir, cpuDir)
		if !hasMem && !hasCPU {
			continue
		}
		r := usageReading{key: "cg:" + id, cpuUsec: cpu, hasCPU: hasCPU}
		if hasMem && mem > 0 {
			r.mem = mem
		}
		return r
	}
	return usageReading{}
}
