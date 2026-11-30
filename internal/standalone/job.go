package standalone

import (
	"context"
	"strings"
	"sync"
	"time"
	"unicode/utf8"
)

// Job states.
const (
	jobRunning = "running"
	// jobWaiting: ssh asked a question (a password) and waits for the panel.
	jobWaiting = "waiting"
	jobDone    = "done"
	jobFailed  = "failed"
)

// Limits of one setup job.
const (
	maxJobLines   = 500
	maxLineLength = 500
	// maxPrompts bounds how many questions one job may ask, so a server that
	// keeps refusing a password cannot loop.
	maxPrompts = 3
	// promptTimeout bounds how long ssh waits for an answer.
	promptTimeout = 3 * time.Minute
)

// job is one setup: its progress lines, the question ssh asks, and its end.
type job struct {
	id          string
	destination string
	profile     string
	// askToken lets this job's ssh (through `agentport` as SSH_ASKPASS) ask the
	// panel a question. It is never sent to the page.
	askToken string

	mu      sync.Mutex
	state   string
	lines   []string
	partial strings.Builder
	version int
	changed chan struct{}

	prompt  string
	secret  bool
	prompts int
	answer  chan answer

	url     string
	err     string
	started time.Time
}

// answer is the panel's reply to a prompt: text, or a refusal.
type answer struct {
	text   []byte
	cancel bool
}

func newJob(id, destination, profile, askToken string) *job {
	return &job{id: id, destination: destination, profile: profile, askToken: askToken, state: jobRunning, changed: make(chan struct{}), started: time.Now().UTC()}
}

// touch records a change and wakes the panels waiting for one. The caller holds mu.
func (j *job) touch() {
	j.version++
	close(j.changed)
	j.changed = make(chan struct{})
}

// Write takes the output of the setup steps. Complete lines become progress
// lines; control characters are dropped, so nothing can paint the panel.
func (j *job) Write(payload []byte) (int, error) {
	j.mu.Lock()
	defer j.mu.Unlock()
	for _, character := range strings.ToValidUTF8(string(payload), "�") {
		switch {
		case character == '\n' || character == '\r':
			j.flushLine()
		case character == '\t':
			j.partial.WriteByte(' ')
		case character < 0x20 || character == 0x7f:
		default:
			if j.partial.Len() < maxLineLength {
				j.partial.WriteRune(character)
			}
		}
	}
	j.touch()
	return len(payload), nil
}

// flushLine ends the partial line. The caller holds mu.
func (j *job) flushLine() {
	line := strings.TrimSpace(j.partial.String())
	j.partial.Reset()
	if line == "" {
		return
	}
	if len(j.lines) >= maxJobLines {
		j.lines = append(j.lines[1:], line)
		return
	}
	j.lines = append(j.lines, line)
}

// finish records the end of the setup.
func (j *job) finish(url string, err error) {
	j.mu.Lock()
	defer j.mu.Unlock()
	j.flushLine()
	if err != nil {
		j.state = jobFailed
		j.err = cleanText(err.Error(), 600)
	} else {
		j.state = jobDone
		j.url = url
	}
	j.prompt, j.secret, j.answer = "", false, nil
	j.touch()
}

// ask shows prompt in the panel and waits for the answer. It returns false when
// the panel refused, the job ended, too many questions were asked, or no answer
// came in time.
func (j *job) ask(ctx context.Context, prompt string) ([]byte, bool) {
	j.mu.Lock()
	if j.state != jobRunning || j.prompts >= maxPrompts {
		j.mu.Unlock()
		return nil, false
	}
	j.prompts++
	reply := make(chan answer, 1)
	j.state, j.prompt, j.answer = jobWaiting, cleanText(prompt, 200), reply
	j.secret = !confirmationPrompt(prompt)
	j.touch()
	j.mu.Unlock()

	timer := time.NewTimer(promptTimeout)
	defer timer.Stop()
	var result answer
	select {
	case result = <-reply:
	case <-ctx.Done():
		result.cancel = true
	case <-timer.C:
		result.cancel = true
	}
	j.mu.Lock()
	if j.answer == reply {
		j.state, j.prompt, j.secret, j.answer = jobRunning, "", false, nil
		j.touch()
	}
	j.mu.Unlock()
	if result.cancel {
		return nil, false
	}
	return result.text, true
}

// reply hands the panel's answer to the waiting prompt.
func (j *job) reply(value answer) bool {
	j.mu.Lock()
	defer j.mu.Unlock()
	if j.state != jobWaiting || j.answer == nil {
		return false
	}
	j.answer <- value
	j.state, j.prompt, j.secret, j.answer = jobRunning, "", false, nil
	j.touch()
	return true
}

// jobView is what the panel reads about a job.
type jobView struct {
	ID          string   `json:"id"`
	Destination string   `json:"destination"`
	Profile     string   `json:"profile"`
	State       string   `json:"state"`
	Lines       []string `json:"lines"`
	// Next is the number of lines read so far; Version changes with every update.
	Next    int    `json:"next"`
	Version int    `json:"version"`
	Prompt  string `json:"prompt,omitempty"`
	Secret  bool   `json:"secret,omitempty"`
	URL     string `json:"url,omitempty"`
	Error   string `json:"error,omitempty"`
}

// view returns the lines after the first `after`, waiting up to wait for a
// change when the panel has already seen version.
func (j *job) view(ctx context.Context, after, version int, wait time.Duration) jobView {
	j.mu.Lock()
	if j.version == version && (j.state == jobRunning || j.state == jobWaiting) && wait > 0 {
		changed := j.changed
		j.mu.Unlock()
		timer := time.NewTimer(wait)
		select {
		case <-changed:
		case <-timer.C:
		case <-ctx.Done():
		}
		timer.Stop()
		j.mu.Lock()
	}
	defer j.mu.Unlock()
	if after < 0 || after > len(j.lines) {
		after = 0
	}
	lines := append([]string{}, j.lines[after:]...)
	return jobView{
		ID: j.id, Destination: j.destination, Profile: j.profile, State: j.state,
		Lines: lines, Next: len(j.lines), Version: j.version,
		Prompt: j.prompt, Secret: j.secret, URL: j.url, Error: j.err,
	}
}

func (j *job) active() bool {
	j.mu.Lock()
	defer j.mu.Unlock()
	return j.state == jobRunning || j.state == jobWaiting
}

// confirmationPrompt reports whether ssh asks a yes/no question (a new host
// key) rather than a secret.
func confirmationPrompt(prompt string) bool {
	lower := strings.ToLower(prompt)
	return strings.Contains(lower, "(yes/no") || strings.Contains(lower, "yes/no/[fingerprint]")
}

// cleanText drops control characters except line breaks and bounds the length.
func cleanText(text string, limit int) string {
	var builder strings.Builder
	for _, character := range strings.ToValidUTF8(text, "�") {
		if (character < 0x20 && character != '\n') || character == 0x7f {
			continue
		}
		if builder.Len()+utf8.RuneLen(character) > limit {
			builder.WriteString("…")
			break
		}
		builder.WriteRune(character)
	}
	return strings.TrimSpace(builder.String())
}
