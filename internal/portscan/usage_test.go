package portscan

import (
	"context"
	"encoding/binary"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"
)

func readUsageFixture(t *testing.T, name string) string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join("testdata", "usage", name))
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func TestParseProcStat(t *testing.T) {
	st, ok := parseProcStat(readUsageFixture(t, "stat"))
	if !ok || st.utime != 1530 || st.stime != 470 || st.starttime != 987654 {
		t.Fatalf("parseProcStat = %+v, %v; want utime 1530, stime 470, starttime 987654", st, ok)
	}
	for _, bad := range []string{"", "4321 (node", "4321 (node) S 1 2 3", "4321 (x) S 1 1 1 0 -1 0 0 0 0 0 abc 470 0 0 20 0 1 0 5"} {
		if _, ok := parseProcStat(bad); ok {
			t.Errorf("parseProcStat(%q) accepted a broken line", bad)
		}
	}
}

func TestParseStatusRSS(t *testing.T) {
	if rss, ok := parseStatusRSS(readUsageFixture(t, "status")); !ok || rss != 84236*1024 {
		t.Errorf("VmRSS = %d, %v; want %d", rss, ok, 84236*1024)
	}
	if rss, ok := parseStatusRSS(readUsageFixture(t, "status_kthread")); ok || rss != 0 {
		t.Errorf("a kernel thread has no VmRSS, got %d, %v", rss, ok)
	}
	if _, ok := parseStatusRSS("VmRSS:\tlots kB\n"); ok {
		t.Error("a garbled VmRSS was accepted")
	}
}

func TestParseAuxvClockTicks(t *testing.T) {
	auxv := func(wordSize int, pairs ...uint64) []byte {
		out := make([]byte, len(pairs)*wordSize)
		for i, v := range pairs {
			if wordSize == 8 {
				binary.NativeEndian.PutUint64(out[i*8:], v)
			} else {
				binary.NativeEndian.PutUint32(out[i*4:], uint32(v))
			}
		}
		return out
	}
	if got := parseAuxvClockTicks(auxv(8, 6, 4096, atClkTck, 250, 0, 0), 8); got != 250 {
		t.Errorf("64-bit AT_CLKTCK = %d, want 250", got)
	}
	if got := parseAuxvClockTicks(auxv(4, 6, 4096, atClkTck, 1000, 0, 0), 4); got != 1000 {
		t.Errorf("32-bit AT_CLKTCK = %d, want 1000", got)
	}
	if got := parseAuxvClockTicks(auxv(8, 6, 4096, 0, 0, atClkTck, 250), 8); got != 100 {
		t.Errorf("an entry after AT_NULL was read: %d", got)
	}
	if got := parseAuxvClockTicks(nil, 8); got != 100 {
		t.Errorf("default = %d, want 100", got)
	}
}

func TestCPUPercent(t *testing.T) {
	tests := []struct {
		used    int64
		elapsed time.Duration
		want    float64
	}{
		{1_000_000, 2 * time.Second, 50},
		{3_000_000, time.Second, 300}, // three busy cores
		{12_345, time.Second, 1.2},
		{0, time.Second, 0},
		{100, 0, 0},
		{-5, time.Second, 0},
	}
	for _, tt := range tests {
		if got := cpuPercent(tt.used, tt.elapsed); got != tt.want {
			t.Errorf("cpuPercent(%d, %v) = %v, want %v", tt.used, tt.elapsed, got, tt.want)
		}
	}
}

// deref prints a CPU share or "none".
func deref(p *float64) any {
	if p == nil {
		return "none"
	}
	return *p
}

// fakeReadings is a usage reader that returns fixed readings.
type fakeReadings struct{ readings []usageReading }

func (f *fakeReadings) read(context.Context, []Listener) []usageReading { return f.readings }

func TestUsageSamplerFirstScanGivesMemoryOnly(t *testing.T) {
	clock := time.Unix(1000, 0)
	reads := &fakeReadings{readings: []usageReading{{key: "pid:10:555", cpuUsec: 4_000_000, hasCPU: true, mem: 84 << 20}}}
	s := &usageSampler{read: reads.read, now: func() time.Time { return clock }}

	ls := []Listener{{Port: 3000, PID: 10}}
	s.fill(context.Background(), ls)
	if ls[0].CPUPercent != nil || ls[0].MemBytes != 84<<20 {
		t.Fatalf("first scan = cpu %v, mem %d; want no CPU and the memory", ls[0].CPUPercent, ls[0].MemBytes)
	}

	// Two seconds later the process used half a second more: 25 %.
	clock = clock.Add(2 * time.Second)
	reads.readings[0].cpuUsec += 500_000
	ls = []Listener{{Port: 3000, PID: 10}}
	s.fill(context.Background(), ls)
	if ls[0].CPUPercent == nil || *ls[0].CPUPercent != 25 {
		t.Fatalf("second scan CPU = %v, want 25", ls[0].CPUPercent)
	}

	// A rescan 100 ms later repeats the share instead of measuring an instant.
	clock = clock.Add(100 * time.Millisecond)
	reads.readings[0].cpuUsec += 100_000
	ls = []Listener{{Port: 3000, PID: 10}}
	s.fill(context.Background(), ls)
	if ls[0].CPUPercent == nil || *ls[0].CPUPercent != 25 {
		t.Fatalf("quick rescan CPU = %v, want the last share, 25", ls[0].CPUPercent)
	}
	// The next real interval counts from the kept sample: 0.6 s over 2.1 s.
	clock = clock.Add(2 * time.Second)
	reads.readings[0].cpuUsec += 500_000
	ls = []Listener{{Port: 3000, PID: 10}}
	s.fill(context.Background(), ls)
	if ls[0].CPUPercent == nil || *ls[0].CPUPercent != 28.6 {
		t.Fatalf("CPU after a quick rescan = %v, want 28.6", deref(ls[0].CPUPercent))
	}
}

func TestUsageSamplerStartsOverWhenThePidIsReused(t *testing.T) {
	clock := time.Unix(1000, 0)
	reads := &fakeReadings{readings: []usageReading{{key: "pid:10:555", cpuUsec: 4_000_000, hasCPU: true}}}
	s := &usageSampler{read: reads.read, now: func() time.Time { return clock }}
	s.fill(context.Background(), []Listener{{Port: 1, PID: 10}})

	// Same pid, another process (new start time, lower counter).
	clock = clock.Add(2 * time.Second)
	reads.readings[0] = usageReading{key: "pid:10:999", cpuUsec: 10, hasCPU: true}
	ls := []Listener{{Port: 1, PID: 10}}
	s.fill(context.Background(), ls)
	if ls[0].CPUPercent != nil {
		t.Errorf("a reused pid got CPU %v from another process", *ls[0].CPUPercent)
	}
	if _, kept := s.prev["pid:10:555"]; kept {
		t.Error("the sample of a process that is gone was kept")
	}
}

func TestUsageSamplerIgnoresStaleAndBackwardSamples(t *testing.T) {
	clock := time.Unix(1000, 0)
	reads := &fakeReadings{readings: []usageReading{{key: "cg:abc", cpuUsec: 5_000_000, hasCPU: true}}}
	s := &usageSampler{read: reads.read, now: func() time.Time { return clock }}
	s.fill(context.Background(), []Listener{{Port: 1}})

	clock = clock.Add(maxCPUAge + time.Second)
	reads.readings[0].cpuUsec += 1_000_000
	ls := []Listener{{Port: 1}}
	s.fill(context.Background(), ls)
	if ls[0].CPUPercent != nil {
		t.Errorf("a sample older than %v gave CPU %v", maxCPUAge, *ls[0].CPUPercent)
	}

	clock = clock.Add(time.Second)
	reads.readings[0].cpuUsec -= 2_000_000 // a counter that went back (a restarted cgroup)
	ls = []Listener{{Port: 1}}
	s.fill(context.Background(), ls)
	if ls[0].CPUPercent != nil {
		t.Errorf("a counter that went back gave CPU %v", *ls[0].CPUPercent)
	}
}

func TestUsageSamplerKeepsSamplesInAFileBetweenRuns(t *testing.T) {
	path := filepath.Join(t.TempDir(), "cache", "usage-samples.json")
	clock := time.Unix(1000, 0)
	reading := []usageReading{{key: "pid:10:555", cpuUsec: 1_000_000, hasCPU: true, mem: 1 << 20}}
	first := &usageSampler{read: (&fakeReadings{reading}).read, now: func() time.Time { return clock }, file: path}
	first.fill(context.Background(), []Listener{{Port: 1, PID: 10}})
	// Windows has no owner-only mode bits: Perm reports 0666 or 0444 there.
	if info, err := os.Stat(path); err != nil || (runtime.GOOS != "windows" && info.Mode().Perm() != 0o600) {
		t.Fatalf("samples file: %v, %v", info, err)
	}

	// A new process, as each `agentport ports` run is.
	clock = clock.Add(4 * time.Second)
	reading[0].cpuUsec += 1_000_000
	second := &usageSampler{read: (&fakeReadings{reading}).read, now: func() time.Time { return clock }, file: path}
	ls := []Listener{{Port: 1, PID: 10}}
	second.fill(context.Background(), ls)
	if ls[0].CPUPercent == nil || *ls[0].CPUPercent != 25 {
		t.Fatalf("CPU from the saved sample = %v, want 25", ls[0].CPUPercent)
	}

	if err := os.WriteFile(path, []byte("not json"), 0o600); err != nil {
		t.Fatal(err)
	}
	ls = []Listener{{Port: 1, PID: 10}}
	second.fill(context.Background(), ls)
	if ls[0].CPUPercent != nil || ls[0].MemBytes != 1<<20 {
		t.Errorf("a broken samples file must count as a first scan: %+v", ls[0])
	}
}

func TestUsageSamplerSharesOneSampleAcrossPortsOfAProcess(t *testing.T) {
	clock := time.Unix(1000, 0)
	r := usageReading{key: "pid:10:555", cpuUsec: 1_000_000, hasCPU: true, mem: 1 << 20}
	reads := &fakeReadings{readings: []usageReading{r, r}}
	s := &usageSampler{read: reads.read, now: func() time.Time { return clock }}
	s.fill(context.Background(), []Listener{{Port: 1, PID: 10}, {Port: 2, PID: 10}})
	clock = clock.Add(time.Second)
	reads.readings[0].cpuUsec += 100_000
	reads.readings[1].cpuUsec += 100_000
	ls := []Listener{{Port: 1, PID: 10}, {Port: 2, PID: 10}}
	s.fill(context.Background(), ls)
	for _, l := range ls {
		if l.CPUPercent == nil || *l.CPUPercent != 10 {
			t.Errorf(":%d CPU = %v, want 10 on both ports", l.Port, l.CPUPercent)
		}
	}
}

// writeTree writes files under root.
func writeTree(t *testing.T, root string, files map[string]string) {
	t.Helper()
	for name, content := range files {
		path := filepath.Join(root, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

func TestReadContainerCgroupV2(t *testing.T) {
	root := t.TempDir()
	writeTree(t, root, map[string]string{
		"cgroup.controllers": "cpuset cpu io memory pids\n",
		"system.slice/docker-" + idA + ".scope/memory.current": "209715200\n",
		"system.slice/docker-" + idA + ".scope/memory.stat":    "anon 104857600\nfile 104857600\ninactive_file 52428800\nactive_file 52428800\n",
		"system.slice/docker-" + idA + ".scope/cpu.stat":       "usage_usec 7340032\nuser_usec 5000000\nsystem_usec 2340032\n",
		// Rootless podman under the user's systemd.
		"user.slice/user-1000.slice/user@1000.service/user.slice/libpod-" + idB + ".scope/memory.current": "1048576\n",
		"user.slice/user-1000.slice/user@1000.service/user.slice/libpod-" + idB + ".scope/cpu.stat":       "usage_usec 42\n",
	})
	r := readContainerCgroup(root, idA, 1000)
	if r.key != "cg:"+idA || r.mem != 209715200-52428800 || !r.hasCPU || r.cpuUsec != 7340032 {
		t.Errorf("docker v2 = %+v", r)
	}
	if r := readContainerCgroup(root, idB, 1000); r.mem != 1048576 || r.cpuUsec != 42 {
		t.Errorf("rootless podman v2 = %+v", r)
	}
	if r := readContainerCgroup(root, "0000000000000000000000000000000000000000000000000000000000000000", 1000); r.hasCPU || r.mem != 0 {
		t.Errorf("an unknown container read %+v", r)
	}
}

func TestReadContainerCgroupV1(t *testing.T) {
	root := t.TempDir()
	writeTree(t, root, map[string]string{
		"memory/docker/" + idA + "/memory.usage_in_bytes": "104857600\n",
		"memory/docker/" + idA + "/memory.stat":           "cache 4194304\ntotal_inactive_file 4194304\n",
		"cpuacct/docker/" + idA + "/cpuacct.usage":        "9000000000\n",
		// Some systems mount cpu and cpuacct together.
		"memory/system.slice/docker-" + idB + ".scope/memory.usage_in_bytes": "2048\n",
		"cpu,cpuacct/system.slice/docker-" + idB + ".scope/cpuacct.usage":    "5000\n",
	})
	if r := readContainerCgroup(root, idA, 0); r.mem != 104857600-4194304 || r.cpuUsec != 9_000_000 {
		t.Errorf("docker v1 = %+v", r)
	}
	if r := readContainerCgroup(root, idB, 0); r.mem != 2048 || r.cpuUsec != 5 {
		t.Errorf("docker v1 with cpu,cpuacct = %+v", r)
	}
}

func TestReadUsageAtPrefersTheContainerCgroup(t *testing.T) {
	procRoot, cgRoot := t.TempDir(), t.TempDir()
	writeTree(t, procRoot, map[string]string{
		"4321/stat":   readUsageFixture(t, "stat"),
		"4321/status": readUsageFixture(t, "status"),
		"77/stat":     readUsageFixture(t, "stat"),
		"77/status":   readUsageFixture(t, "status"),
	})
	writeTree(t, cgRoot, map[string]string{
		"cgroup.controllers":                "memory\n",
		"docker/" + idA + "/memory.current": "1000\n",
		"docker/" + idA + "/cpu.stat":       "usage_usec 3000000\n",
	})
	ls := []Listener{
		{Port: 3000, PID: 4321, Process: "node"},
		{Port: 15432, PID: 900, Process: "docker-proxy", fullID: idA},
		{Port: 8080, PID: 900, Process: "docker-proxy"},    // a proxy whose container is unknown
		{Port: 7000, PID: 77, Process: "api", fullID: idB}, // host network, cgroup not readable
		{Port: 9000}, // owner not visible
	}
	got := readUsageAt(procRoot, cgRoot, 1000, 100, ls)
	if r := got[0]; r.key != "pid:4321:987654" || r.cpuUsec != 20_000_000 || r.mem != 84236*1024 {
		t.Errorf("process = %+v; want (1530+470) ticks at 100 Hz = 20 s", r)
	}
	if r := got[1]; r.key != "cg:"+idA || r.mem != 1000 || r.cpuUsec != 3_000_000 {
		t.Errorf("container = %+v", r)
	}
	if r := got[2]; r.hasCPU || r.mem != 0 {
		t.Errorf("a proxy's own use was reported: %+v", r)
	}
	if r := got[3]; r.key != "pid:77:987654" {
		t.Errorf("a host network container without a readable cgroup must fall back to its process: %+v", r)
	}
	if r := got[4]; r.hasCPU || r.mem != 0 {
		t.Errorf("an unknown owner read %+v", r)
	}
}

func TestParsePsUsage(t *testing.T) {
	out := "  321  86016   1:02.50 Thu Nov 27 10:00:00 2026\n" +
		"    1   9504 252:40.86 Wed Sep 30 09:09:34 2026\n" +
		"  900   2048 2-03:04:05 Mon Nov 24 08:00:00 2026\n" +
		"garbage line\n"
	rows := parsePsUsage(out)
	if r := rows[321]; r.rssKB != 86016 || r.cpuUsec != 62_500_000 || r.started != "Thu Nov 27 10:00:00 2026" {
		t.Errorf("row 321 = %+v", r)
	}
	if r := rows[1]; r.cpuUsec != (252*60+40)*1_000_000+860_000 {
		t.Errorf("row 1 cpu = %d", r.cpuUsec)
	}
	if r := rows[900]; r.cpuUsec != (2*86400+3*3600+4*60+5)*1_000_000 {
		t.Errorf("row 900 cpu = %d", r.cpuUsec)
	}
	if len(rows) != 3 {
		t.Errorf("rows = %v", rows)
	}

	ls := []Listener{{Port: 3000, PID: 321, Process: "node"}, {Port: 5432, PID: 900, Process: "com.docker.backend"}, {Port: 1, PID: 5}}
	got := usageFromPs(ls, rows)
	if got[0].key != "pid:321:Thu Nov 27 10:00:00 2026" || got[0].mem != 86016*1024 || !got[0].hasCPU {
		t.Errorf("node = %+v", got[0])
	}
	if got[1].hasCPU || got[2].hasCPU {
		t.Errorf("a proxy or a missing row was read: %+v", got)
	}
	if pids := usagePIDs(ls); len(pids) != 2 || pids[0] != "321" || pids[1] != "5" {
		t.Errorf("usagePIDs = %v", pids)
	}
}

func TestParseCPUTime(t *testing.T) {
	tests := map[string]int64{
		"0:00.52":    520_000,
		"12:01:02":   (12*3600 + 62) * 1_000_000,
		"1-00:00:00": 86400 * 1_000_000,
		"3:07":       187 * 1_000_000,
	}
	for in, want := range tests {
		if got, ok := parseCPUTime(in); !ok || got != want {
			t.Errorf("parseCPUTime(%q) = %d, %v; want %d", in, got, ok, want)
		}
	}
	for _, bad := range []string{"", "12", "a:b", "1:2:3:4", "x-1:00"} {
		if _, ok := parseCPUTime(bad); ok {
			t.Errorf("parseCPUTime(%q) accepted", bad)
		}
	}
}
