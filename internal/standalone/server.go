package standalone

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/rafaelb13/agentport/internal/companion"
	"github.com/rafaelb13/agentport/internal/connect"
	"github.com/rafaelb13/agentport/internal/setup"
)

// DefaultIdleTimeout is how long the connect screen keeps running with no panel
// open and no setup in progress.
const DefaultIdleTimeout = 15 * time.Minute

// maxParallelTests bounds the tests running at once.
const maxParallelTests = 4

// discoverTimeout bounds one discovery.
const discoverTimeout = 15 * time.Second

// jobPollWait is how long a job poll waits for news; it stays under the
// server's write timeout.
const jobPollWait = 2 * time.Second

// SetupJob is one setup started from the connect screen.
type SetupJob struct {
	Destination string
	Profile     string
	// IdentityFile is the key of a VS Code host's own config file, empty when ssh
	// finds the key by itself.
	IdentityFile string
	// Out receives the progress lines that `agentport setup` prints.
	Out io.Writer
	// AskpassEnv, added to the environment of the one password login of the
	// setup, makes ssh ask the password through the panel.
	AskpassEnv []string
}

// Hooks are the effects of the connect screen. Tests replace them with fakes.
type Hooks struct {
	Version  string
	Discover func(ctx context.Context, options connect.Options) connect.Result
	Test     func(ctx context.Context, destination, configFile string) connect.TestResult
	// Setup runs `agentport setup` for the job and starts the Companion.
	Setup func(job SetupJob) error
	// Profiles lists the saved profiles for the "Servers on this computer" list.
	Profiles func() ([]companion.ProfileEntry, error)
	// OpenProfile returns the panel URL of a profile's Companion, starting it
	// when it is stopped.
	OpenProfile func(name string) (string, error)
	// Executable is the agentport binary that ssh runs as SSH_ASKPASS.
	Executable func() (string, error)
	// IdleTimeout replaces DefaultIdleTimeout.
	IdleTimeout time.Duration
}

// Server is a running connect screen.
type Server struct {
	State    State
	hooks    Hooks
	prefix   string
	server   *http.Server
	listener net.Listener
	tests    chan struct{}

	mu          sync.Mutex
	suggestions map[string]connect.Suggestion
	jobs        map[string]*job
	order       []string
	lastSeen    time.Time

	done      chan struct{}
	closeOnce sync.Once
}

// Start listens on a free loopback port, writes the state file and serves.
func Start(hooks Hooks) (*Server, error) {
	if hooks.Discover == nil || hooks.Test == nil || hooks.Setup == nil || hooks.Profiles == nil || hooks.OpenProfile == nil {
		return nil, errors.New("connect screen hooks are required")
	}
	if hooks.IdleTimeout <= 0 {
		hooks.IdleTimeout = DefaultIdleTimeout
	}
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return nil, err
	}
	controlToken, err := randomToken(32)
	if err != nil {
		listener.Close()
		return nil, err
	}
	viewToken, err := randomToken(24)
	if err != nil {
		listener.Close()
		return nil, err
	}
	s := &Server{
		State: State{
			Address: listener.Addr().String(), ControlToken: controlToken, ViewToken: viewToken,
			PID: os.Getpid(), StartedAt: time.Now().UTC(),
		},
		hooks:       hooks,
		prefix:      "/connect/" + viewToken,
		listener:    listener,
		tests:       make(chan struct{}, maxParallelTests),
		suggestions: map[string]connect.Suggestion{},
		jobs:        map[string]*job{},
		lastSeen:    time.Now(),
		done:        make(chan struct{}),
	}
	s.server = &http.Server{
		Handler:           noStore(s.routes()),
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       5 * time.Second,
		WriteTimeout:      30 * time.Second,
	}
	if err := saveState(s.State); err != nil {
		listener.Close()
		return nil, err
	}
	go func() { _ = s.server.Serve(listener) }()
	go s.watchIdle()
	return s, nil
}

// Done is closed when the server starts to close.
func (s *Server) Done() <-chan struct{} { return s.done }

// Close stops the server and removes its state file.
func (s *Server) Close() error {
	var err error
	s.closeOnce.Do(func() {
		close(s.done)
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		err = s.server.Shutdown(ctx)
		if errors.Is(err, context.DeadlineExceeded) {
			err = s.server.Close()
		}
		removeState(s.State)
	})
	return err
}

// watchIdle closes the server when no panel has asked anything for the idle
// timeout and no setup runs. The page asks for its status every 30 seconds.
func (s *Server) watchIdle() {
	interval := s.hooks.IdleTimeout / 4
	if interval > time.Minute {
		interval = time.Minute
	}
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-s.done:
			return
		case <-ticker.C:
			if s.idle() {
				_ = s.Close()
				return
			}
		}
	}
}

func (s *Server) idle() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, job := range s.jobs {
		if job.active() {
			return false
		}
	}
	return time.Since(s.lastSeen) > s.hooks.IdleTimeout
}

func (s *Server) routes() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("/v1/healthz", s.requireControl(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	mux.HandleFunc("/v1/control/stop", s.requireControl(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		writeJSON(w, map[string]bool{"stopping": true})
		go func() { _ = s.Close() }()
	}))
	mux.HandleFunc(askpassPath, s.askpass)
	mux.HandleFunc(s.prefix, s.view)
	mux.HandleFunc(s.prefix+"/", s.view)
	return mux
}

// view serves the page, its assets and its API, all behind the view token.
func (s *Server) view(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	s.lastSeen = time.Now()
	s.mu.Unlock()
	path := r.URL.Path
	if path == s.prefix || path == s.prefix+"/" {
		if r.Method != http.MethodGet {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		companion.ServePanelPage(w, r, s.prefix)
		return
	}
	if companion.ServePanelAsset(w, r, s.prefix) {
		return
	}
	api, found := strings.CutPrefix(path, s.prefix+"/api/")
	if !found {
		http.NotFound(w, r)
		return
	}
	if !companion.PanelRequestAllowed(r) {
		http.Error(w, "forbidden", http.StatusForbidden)
		return
	}
	switch {
	case api == "status" && r.Method == http.MethodGet:
		writeJSON(w, map[string]string{"mode": "standalone", "version": s.hooks.Version})
	case api == "connect/suggestions" && r.Method == http.MethodGet:
		s.listSuggestions(w, r)
	case api == "connect/test" && r.Method == http.MethodPost:
		s.test(w, r)
	case api == "connect/setup" && r.Method == http.MethodPost:
		s.startSetup(w, r)
	case strings.HasPrefix(api, "connect/jobs/"):
		s.jobAPI(w, r, strings.TrimPrefix(api, "connect/jobs/"))
	case api == "connect/profiles" && r.Method == http.MethodGet:
		s.listProfiles(w)
	case api == "connect/profiles/open" && r.Method == http.MethodPost:
		s.openProfile(w, r)
	default:
		writeError(w, http.StatusNotFound, "not_found", "not found")
	}
}

// suggestionView is a suggestion as the page shows it.
type suggestionView struct {
	connect.Suggestion
	// Profile is the saved profile that already uses this destination.
	Profile string `json:"profile,omitempty"`
	// SuggestedProfile is the profile name Set up proposes.
	SuggestedProfile string `json:"suggested_profile,omitempty"`
}

func (s *Server) listSuggestions(w http.ResponseWriter, r *http.Request) {
	history := r.URL.Query().Get("history") == "1"
	// Discovery stays well under the write timeout: an alias that ssh -G cannot
	// resolve in time falls back to its file's directives.
	ctx, cancel := context.WithTimeout(r.Context(), discoverTimeout)
	defer cancel()
	result := s.hooks.Discover(ctx, connect.Options{History: history})
	byDestination := map[string]string{}
	if profiles, err := s.hooks.Profiles(); err == nil {
		for _, profile := range profiles {
			byDestination[profile.Destination] = profile.Name
		}
	}
	views := make([]suggestionView, 0, len(result.Suggestions))
	remembered := make(map[string]connect.Suggestion, len(result.Suggestions))
	for _, suggestion := range result.Suggestions {
		remembered[suggestion.ID] = suggestion
		view := suggestionView{Suggestion: suggestion, Profile: byDestination[suggestion.Destination]}
		if view.Profile == "" && suggestion.SetupDestination != "" {
			view.Profile = byDestination[suggestion.SetupDestination]
		}
		if suggestion.SetupDestination != "" {
			view.SuggestedProfile = setup.DefaultProfileName(suggestion.Name)
			if !connect.ValidProfileName(view.SuggestedProfile) || strings.Contains(suggestion.Name, "@") || strings.Contains(suggestion.Name, " ") {
				view.SuggestedProfile = setup.DefaultProfileName(suggestion.SetupDestination)
			}
		}
		views = append(views, view)
	}
	s.mu.Lock()
	// A refresh replaces the list the test and setup requests refer to; a
	// result without the history must not forget the history's hosts.
	for id, suggestion := range remembered {
		s.suggestions[id] = suggestion
	}
	s.mu.Unlock()
	writeJSON(w, map[string]any{"suggestions": views, "history_searched": result.HistorySearched})
}

// targetRequest names what to test or set up: a suggestion of the last list,
// or a destination the person typed.
type targetRequest struct {
	ID          string `json:"id"`
	Destination string `json:"destination"`
	Profile     string `json:"profile"`
}

func decode(w http.ResponseWriter, r *http.Request, value any) bool {
	decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, 8*1024))
	if err := decoder.Decode(value); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_json", "invalid request")
		return false
	}
	return true
}

// resolveTarget returns the suggestion a request names, or one made from the
// typed destination.
func (s *Server) resolveTarget(request targetRequest) (connect.Suggestion, error) {
	if request.ID != "" {
		s.mu.Lock()
		suggestion, ok := s.suggestions[request.ID]
		s.mu.Unlock()
		if !ok {
			return connect.Suggestion{}, errors.New("this suggestion is no longer listed; refresh the list")
		}
		return suggestion, nil
	}
	destination, err := connect.ParseTyped(request.Destination)
	if err != nil {
		return connect.Suggestion{}, err
	}
	return connect.Suggestion{Name: destination, Destination: destination, SetupDestination: destination}, nil
}

func (s *Server) test(w http.ResponseWriter, r *http.Request) {
	var request targetRequest
	if !decode(w, r, &request) {
		return
	}
	target, err := s.resolveTarget(request)
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid_target", err.Error())
		return
	}
	select {
	case s.tests <- struct{}{}:
	default:
		writeError(w, http.StatusTooManyRequests, "busy", "too many tests at once; wait for one to finish")
		return
	}
	defer func() { <-s.tests }()
	writeJSON(w, s.hooks.Test(r.Context(), target.Destination, target.ConfigFile))
}

func (s *Server) startSetup(w http.ResponseWriter, r *http.Request) {
	var request targetRequest
	if !decode(w, r, &request) {
		return
	}
	target, err := s.resolveTarget(request)
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid_target", err.Error())
		return
	}
	if target.SetupDestination == "" || !connect.ValidDestination(target.SetupDestination) {
		writeError(w, http.StatusBadRequest, "setup_blocked", "this host needs its jump host; add it to ~/.ssh/config to set it up")
		return
	}
	profile := strings.TrimSpace(request.Profile)
	if profile == "" {
		profile = setup.DefaultProfileName(target.SetupDestination)
	}
	if !connect.ValidProfileName(profile) {
		writeError(w, http.StatusBadRequest, "invalid_profile", "a profile name uses only letters, numbers, - and _ (at most 64)")
		return
	}
	id, err := randomToken(12)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal", "could not start the setup")
		return
	}
	askToken, err := randomToken(32)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal", "could not start the setup")
		return
	}
	s.mu.Lock()
	for _, existing := range s.jobs {
		if existing.active() {
			s.mu.Unlock()
			writeError(w, http.StatusConflict, "busy", "another setup is running; wait for it to finish")
			return
		}
	}
	current := newJob(id, target.SetupDestination, profile, askToken)
	s.jobs[id] = current
	s.order = append(s.order, id)
	// Only the last few jobs are kept.
	for len(s.order) > 8 {
		delete(s.jobs, s.order[0])
		s.order = s.order[1:]
	}
	s.mu.Unlock()

	environment := s.askpassEnvironment(askToken)
	go func() {
		err := s.hooks.Setup(SetupJob{
			Destination: target.SetupDestination, Profile: profile, IdentityFile: target.SetupIdentity,
			Out: current, AskpassEnv: environment,
		})
		url := ""
		if err == nil {
			url, err = s.hooks.OpenProfile(profile)
		}
		current.finish(url, err)
	}()
	writeJSON(w, current.view(r.Context(), 0, -1, 0))
}

// askpassEnvironment makes ssh run `agentport` as its SSH_ASKPASS, which posts
// the prompt to this server with the job's token and prints the answer.
func (s *Server) askpassEnvironment(token string) []string {
	if s.hooks.Executable == nil {
		return nil
	}
	executable, err := s.hooks.Executable()
	if err != nil || executable == "" {
		return nil
	}
	environment := []string{
		"SSH_ASKPASS=" + executable,
		"SSH_ASKPASS_REQUIRE=force",
		AskpassURLEnv + "=http://" + s.State.Address + askpassPath,
		AskpassTokenEnv + "=" + token,
	}
	// ssh before 8.4 uses SSH_ASKPASS only when DISPLAY is set.
	if os.Getenv("DISPLAY") == "" {
		environment = append(environment, "DISPLAY=agentport:0")
	}
	return environment
}

func (s *Server) jobAPI(w http.ResponseWriter, r *http.Request, rest string) {
	id, action, _ := strings.Cut(rest, "/")
	s.mu.Lock()
	current := s.jobs[id]
	s.mu.Unlock()
	if current == nil {
		writeError(w, http.StatusNotFound, "not_found", "no such setup")
		return
	}
	switch {
	case action == "" && r.Method == http.MethodGet:
		after, _ := strconv.Atoi(r.URL.Query().Get("after"))
		version, err := strconv.Atoi(r.URL.Query().Get("version"))
		if err != nil {
			version = -1
		}
		writeJSON(w, current.view(r.Context(), after, version, jobPollWait))
	case action == "answer" && r.Method == http.MethodPost:
		var body struct {
			Answer string `json:"answer"`
			Cancel bool   `json:"cancel"`
		}
		if !decode(w, r, &body) {
			return
		}
		if len(body.Answer) > 1024 || strings.ContainsAny(body.Answer, "\r\n") {
			writeError(w, http.StatusBadRequest, "invalid_answer", "invalid answer")
			return
		}
		if !current.reply(answer{text: []byte(body.Answer), cancel: body.Cancel}) {
			writeError(w, http.StatusConflict, "no_prompt", "nothing is waiting for an answer")
			return
		}
		writeJSON(w, map[string]bool{"ok": true})
	default:
		writeError(w, http.StatusNotFound, "not_found", "not found")
	}
}

func (s *Server) listProfiles(w http.ResponseWriter) {
	profiles, err := s.hooks.Profiles()
	if err != nil {
		writeError(w, http.StatusInternalServerError, "profiles", "the saved servers could not be read")
		return
	}
	if profiles == nil {
		profiles = []companion.ProfileEntry{}
	}
	writeJSON(w, map[string]any{"profiles": profiles})
}

func (s *Server) openProfile(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Profile string `json:"profile"`
	}
	if !decode(w, r, &body) {
		return
	}
	if !connect.ValidProfileName(body.Profile) {
		writeError(w, http.StatusBadRequest, "invalid_profile", "invalid profile")
		return
	}
	url, err := s.hooks.OpenProfile(body.Profile)
	if err != nil {
		writeError(w, http.StatusBadGateway, "start_failed", cleanText(err.Error(), 300))
		return
	}
	writeJSON(w, map[string]string{"url": url})
}

// The askpass channel: ssh runs `agentport` with these variables, and it asks
// this server the question.
const (
	askpassPath = "/v1/askpass"
	// AskpassURLEnv and AskpassTokenEnv tell `agentport` it runs as ssh's askpass.
	AskpassURLEnv   = "AGENTPORT_ASKPASS_URL"
	AskpassTokenEnv = "AGENTPORT_ASKPASS_TOKEN"
)

// askpass serves the question of a setup's ssh: it shows the prompt in the
// panel, waits for the answer and returns it. The answer is never logged or
// kept: it lives in memory only until it is written here.
func (s *Server) askpass(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	parts := strings.Fields(r.Header.Get("Authorization"))
	if len(parts) != 2 || !strings.EqualFold(parts[0], "Bearer") {
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}
	var current *job
	s.mu.Lock()
	for _, candidate := range s.jobs {
		if subtle.ConstantTimeCompare([]byte(parts[1]), []byte(candidate.askToken)) == 1 {
			current = candidate
		}
	}
	s.mu.Unlock()
	if current == nil {
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}
	var body struct {
		Prompt string `json:"prompt"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096)).Decode(&body); err != nil {
		http.Error(w, "invalid request", http.StatusBadRequest)
		return
	}
	// The answer may take minutes: the write deadline follows the prompt's.
	_ = http.NewResponseController(w).SetWriteDeadline(time.Now().Add(promptTimeout + 10*time.Second))
	text, ok := current.ask(r.Context(), body.Prompt)
	if !ok {
		http.Error(w, "no answer", http.StatusGone)
		return
	}
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	_, _ = w.Write(text)
	for index := range text {
		text[index] = 0
	}
}

func (s *Server) requireControl(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		parts := strings.Fields(r.Header.Get("Authorization"))
		if len(parts) != 2 || !strings.EqualFold(parts[0], "Bearer") || subtle.ConstantTimeCompare([]byte(parts[1]), []byte(s.State.ControlToken)) != 1 {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		next(w, r)
	}
}

// RunAskpass is `agentport` run by ssh as SSH_ASKPASS: it asks the connect
// screen the prompt and prints the answer for ssh. It talks only to a loopback
// address and returns false when there is no answer.
func RunAskpass(prompt string, stdout io.Writer, getenv func(string) string) bool {
	address, token := getenv(AskpassURLEnv), getenv(AskpassTokenEnv)
	parsed, err := url.Parse(address)
	if err != nil || parsed.Scheme != "http" || !loopback(parsed.Host) || parsed.Path != askpassPath || token == "" {
		return false
	}
	payload, err := json.Marshal(map[string]string{"prompt": prompt})
	if err != nil {
		return false
	}
	request, err := http.NewRequest(http.MethodPost, address, strings.NewReader(string(payload)))
	if err != nil {
		return false
	}
	request.Header.Set("Authorization", "Bearer "+token)
	request.Header.Set("Content-Type", "application/json")
	response, err := (&http.Client{Timeout: promptTimeout + 30*time.Second}).Do(request)
	if err != nil {
		return false
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return false
	}
	answer, err := io.ReadAll(io.LimitReader(response.Body, 2048))
	if err != nil {
		return false
	}
	_, err = stdout.Write(append(answer, '\n'))
	for index := range answer {
		answer[index] = 0
	}
	return err == nil
}

func randomToken(size int) (string, error) {
	value := make([]byte, size)
	if _, err := rand.Read(value); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(value), nil
}

func writeJSON(w http.ResponseWriter, value any) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(value)
}

// writeError answers with the JSON error shape the panel reads.
func writeError(w http.ResponseWriter, status int, code, message string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]string{"code": code, "message": message})
}

func noStore(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		next.ServeHTTP(w, r)
	})
}
