package companion

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/rafaelb13/agentport/internal/ports"
)

func TestPresetsLiveNextToThePortStateAndArePerProfile(t *testing.T) {
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	t.Setenv("HOME", t.TempDir())
	state, _ := portStatePath("dev")
	file, err := PresetsPath("dev")
	if err != nil {
		t.Fatal(err)
	}
	if filepath.Dir(file) != filepath.Dir(state) || filepath.Base(file) != "dev.presets.json" {
		t.Fatalf("presets file = %s, state file = %s", file, state)
	}
	if _, err := PresetsPath("../x"); err == nil {
		t.Fatal("a path-like profile name must be refused")
	}

	dev, err := NewPortManager(portProfile(), nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := dev.Presets.Create(ports.Preset{Name: "shop", Entries: []ports.PresetEntry{{RemotePort: 3002}}}, false); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(file)
	if err != nil {
		t.Fatal(err)
	}
	if runtime.GOOS != "windows" && info.Mode().Perm() != 0o600 {
		t.Fatalf("presets file mode = %v", info.Mode().Perm())
	}
	other := portProfile()
	other.Name = "lab"
	lab, err := NewPortManager(other, nil)
	if err != nil {
		t.Fatal(err)
	}
	if got := lab.Presets.List(); len(got) != 0 {
		t.Fatalf("profile lab sees the presets of dev: %+v", got)
	}
	restarted, err := NewPortManager(portProfile(), nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := restarted.Presets.Get("shop"); err != nil {
		t.Fatalf("presets must survive a restart: %v", err)
	}
}

func TestACorruptPresetsFileIsReportedNotFatal(t *testing.T) {
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	t.Setenv("HOME", t.TempDir())
	file, _ := PresetsPath("dev")
	if err := os.MkdirAll(filepath.Dir(file), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(file, []byte("garbage"), 0o600); err != nil {
		t.Fatal(err)
	}
	var reported []error
	manager, err := NewPortManager(portProfile(), func(err error) { reported = append(reported, err) })
	if err != nil {
		t.Fatalf("a corrupt presets file must not stop the Companion: %v", err)
	}
	if len(reported) != 1 || len(manager.Presets.List()) != 0 {
		t.Fatalf("reported = %v", reported)
	}
	if _, err := os.Stat(file + ".corrupt"); errors.Is(err, os.ErrNotExist) {
		t.Fatal("the corrupt file must be kept aside")
	}
}
