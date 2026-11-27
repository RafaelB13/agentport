package portscan

import "testing"

const (
	idA = "8dfafdbc3a40b2c9c0a8e3e9f6d7c1b2a3f4e5d6c7b8a9f0e1d2c3b4a5f6e7d8"
	idB = "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
)

func TestParseCgroupContainer(t *testing.T) {
	tests := []struct {
		name, content, wantID, wantEngine string
	}{
		{"docker cgroup v1", "12:pids:/docker/" + idA + "\n11:memory:/docker/" + idA + "\n1:name=systemd:/docker/" + idA, idA, "docker"},
		{"docker cgroup v2 with systemd", "0::/system.slice/docker-" + idA + ".scope", idA, "docker"},
		{"docker cgroup v2 with cgroupfs", "0::/docker/" + idA, idA, "docker"},
		{"rootless docker", "0::/user.slice/user-1000.slice/user@1000.service/user.slice/docker-" + idA + ".scope", idA, "docker"},
		{"podman rootful", "0::/machine.slice/libpod-" + idB + ".scope", idB, "podman"},
		{"podman rootless, inner cgroup", "0::/user.slice/user-1000.slice/user@1000.service/user.slice/libpod-" + idB + ".scope/container", idB, "podman"},
		{"podman cgroup v1", "3:cpu,cpuacct:/machine.slice/libpod-" + idB + ".scope", idB, "podman"},
		{"podman cgroupfs", "0::/libpod_parent/libpod-" + idB, idB, "podman"},
		{"podman conmon is not the container", "0::/machine.slice/libpod-conmon-" + idB + ".scope", "", ""},
		{"containerd CRI", "0::/kubepods.slice/kubepods-burstable.slice/kubepods-burstable-pod1234.slice/cri-containerd-" + idA + ".scope", idA, "containerd"},
		{"nerdctl", "0::/system.slice/nerdctl-" + idA + ".scope", idA, "containerd"},
		{"containerd namespace", "0::/default/" + idA, idA, "containerd"},
		{"kubepods cgroup v1", "4:memory:/kubepods/burstable/pod0c1d2e3f-aaaa-bbbb-cccc-000000000000/" + idA, idA, "containerd"},
		{"CRI-O", "0::/kubepods.slice/crio-" + idB + ".scope", idB, "cri-o"},
		{"a user session", "0::/user.slice/user-1000.slice/session-3.scope", "", ""},
		{"a system service", "0::/system.slice/nginx.service", "", ""},
		{"inside a cgroup namespace", "0::/", "", ""},
		{"a short hex name is not an id", "0::/docker/8dfafdbc3a40", "", ""},
		{"uppercase hex is not an id", "0::/docker/8DFAFDBC3A40B2C9C0A8E3E9F6D7C1B2A3F4E5D6C7B8A9F0E1D2C3B4A5F6E7D8", "", ""},
		{"empty", "", "", ""},
		{"garbage", "not a cgroup file", "", ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			id, engine := parseCgroupContainer(tt.content)
			if id != tt.wantID || engine != tt.wantEngine {
				t.Errorf("parseCgroupContainer(%q) = (%q, %q), want (%q, %q)", tt.content, id, engine, tt.wantID, tt.wantEngine)
			}
		})
	}
}

func TestShortID(t *testing.T) {
	if got := shortID(idA); got != "8dfafdbc3a40" {
		t.Errorf("shortID = %q", got)
	}
	if got := shortID("abc"); got != "abc" {
		t.Errorf("shortID of a short id = %q", got)
	}
}
