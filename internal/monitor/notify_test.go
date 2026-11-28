package monitor

import (
	"reflect"
	"slices"
	"strings"
	"testing"
)

func have(names ...string) func(string) bool {
	return func(name string) bool { return slices.Contains(names, name) }
}

func TestMacOSPassesTheTextAsArgumentsNotAsScript(t *testing.T) {
	body := `evil" & do shell script "rm -rf ~" & "`
	name, args, ok := NotifyCommand("darwin", "agentport", body, have("osascript"))
	if !ok || name != "osascript" {
		t.Fatalf("command = %q ok=%v", name, ok)
	}
	want := []string{
		"-e", "on run argv",
		"-e", "display notification (item 2 of argv) with title (item 1 of argv)",
		"-e", "end run",
		"--", "agentport", body,
	}
	if !reflect.DeepEqual(args, want) {
		t.Fatalf("args = %q", args)
	}
	// The script is fixed: no argument text ever reaches an -e statement.
	for i, arg := range args {
		if i > 0 && args[i-1] == "-e" && strings.Contains(arg, "rm -rf") {
			t.Fatalf("text in the script: %q", arg)
		}
	}
}

func TestTheTextIsOneShortLine(t *testing.T) {
	_, args, _ := NotifyCommand("darwin", "agent\nport", "a\tb\x00c"+strings.Repeat("x", 400), have("osascript"))
	title, body := args[len(args)-2], args[len(args)-1]
	if title != "agent port" {
		t.Fatalf("title = %q", title)
	}
	if strings.ContainsAny(body, "\t\x00\n") || len([]rune(body)) != maxNotifyText || !strings.HasPrefix(body, "a b c") {
		t.Fatalf("body = %q (%d runes)", body, len([]rune(body)))
	}
}

func TestLinuxUsesNotifySendWhenPresent(t *testing.T) {
	name, args, ok := NotifyCommand("linux", "agentport", "-n :3025 is down", have("notify-send"))
	if !ok || name != "notify-send" {
		t.Fatalf("command = %q ok=%v", name, ok)
	}
	if want := []string{"--app-name=agentport", "--", "agentport", "-n :3025 is down"}; !reflect.DeepEqual(args, want) {
		t.Fatalf("args = %q", args)
	}
	if _, _, ok := NotifyCommand("linux", "a", "b", have()); ok {
		t.Fatal("notify-send missing, yet a command")
	}
}

func TestWindowsHasNoNotifier(t *testing.T) {
	if _, _, ok := NotifyCommand("windows", "a", "b", have("powershell")); ok {
		t.Fatal("windows got a command")
	}
}

func TestNotifierRunsTheCommandItBuilt(t *testing.T) {
	var ran []string
	n := &Notifier{GOOS: "linux", HasProgram: have("notify-send"), Run: func(name string, args ...string) error {
		ran = append([]string{name}, args...)
		return nil
	}}
	if !n.Available() {
		t.Fatal("not available")
	}
	if err := n.Notify("agentport", ":3025 is down"); err != nil {
		t.Fatal(err)
	}
	if want := []string{"notify-send", "--app-name=agentport", "--", "agentport", ":3025 is down"}; !reflect.DeepEqual(ran, want) {
		t.Fatalf("ran = %q", ran)
	}
	ran = nil
	n.HasProgram = have()
	if n.Available() {
		t.Fatal("available without notify-send")
	}
	if err := n.Notify("a", "b"); err != nil || ran != nil {
		t.Fatalf("err = %v, ran = %q", err, ran)
	}
}
