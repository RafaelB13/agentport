package monitor

import (
	"os/exec"
	"runtime"
	"strings"
)

// maxNotifyText bounds what a notification carries; the rest is cut.
const maxNotifyText = 256

// appleNotifyScript reads the title and the text from argv, so they are never
// parsed as AppleScript: nothing in them can end a string or run a command.
var appleNotifyScript = []string{
	"-e", "on run argv",
	"-e", "display notification (item 2 of argv) with title (item 1 of argv)",
	"-e", "end run",
}

// NotifyCommand returns the program and arguments that show a desktop
// notification on goos, or ok false where there is none: on Windows (no
// notifier without extra modules), and on Linux without notify-send.
// hasProgram reports whether a program is on the PATH.
func NotifyCommand(goos, title, body string, hasProgram func(string) bool) (name string, args []string, ok bool) {
	title, body = notifyText(title), notifyText(body)
	switch goos {
	case "darwin":
		if !hasProgram("osascript") {
			return "", nil, false
		}
		args = append(append([]string{}, appleNotifyScript...), "--", title, body)
		return "osascript", args, true
	case "windows":
		return "", nil, false
	default:
		if !hasProgram("notify-send") {
			return "", nil, false
		}
		return "notify-send", []string{"--app-name=agentport", "--", title, body}, true
	}
}

// notifyText keeps one short line: control characters become spaces.
func notifyText(s string) string {
	s = strings.Map(func(r rune) rune {
		if r < 0x20 || r == 0x7f {
			return ' '
		}
		return r
	}, s)
	if len([]rune(s)) > maxNotifyText {
		s = string([]rune(s)[:maxNotifyText-1]) + "…"
	}
	return s
}

// Notifier shows desktop notifications with the platform's tool. Run starts a
// program without waiting for it; tests inject it.
type Notifier struct {
	GOOS       string
	HasProgram func(string) bool
	Run        func(name string, args ...string) error
}

// DesktopNotifier is the Notifier of this machine.
func DesktopNotifier() *Notifier {
	return &Notifier{
		GOOS: runtime.GOOS,
		HasProgram: func(name string) bool {
			_, err := exec.LookPath(name)
			return err == nil
		},
		Run: runDetached,
	}
}

// Available reports whether this machine can show a notification.
func (n *Notifier) Available() bool {
	_, _, ok := NotifyCommand(n.GOOS, "", "", n.HasProgram)
	return ok
}

// Notify shows one notification. Where there is no notifier it does nothing:
// notifications are best effort.
func (n *Notifier) Notify(title, body string) error {
	name, args, ok := NotifyCommand(n.GOOS, title, body, n.HasProgram)
	if !ok {
		return nil
	}
	return n.Run(name, args...)
}

func runDetached(name string, args ...string) error {
	command := exec.Command(name, args...)
	if err := command.Start(); err != nil {
		return err
	}
	// Reap the child so it does not stay a zombie; the result does not matter.
	go func() { _ = command.Wait() }()
	return nil
}
