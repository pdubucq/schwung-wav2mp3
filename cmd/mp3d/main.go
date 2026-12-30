// Command mp3d is the background service for the wav2mp3 Schwung tool.
//
// It listens on 127.0.0.1:18471, validates a requested WAV path, runs mp3enc
// on it and reports job state through /status and a state.json file that the
// tool UI reads.
package main

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"runtime"
	"runtime/debug"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"
)

const (
	defaultBaseDir  = "/data/UserData"
	defaultListen   = "127.0.0.1:18471"
	encodeBitrate   = "192"
	defaultHTTPWait = 15 * time.Second
)

// Config holds the daemon's runtime settings.
type Config struct {
	BaseDir    string
	ModuleDir  string
	EncPath    string
	ListenAddr string
	LogOut     io.Writer
	// IdleTimeout exits the daemon cleanly (status 0) once no request has
	// arrived and no job has run for this long. Zero disables the exit.
	IdleTimeout time.Duration
}

// State is the job status exposed by GET /status and persisted to state.json.
type State struct {
	State  string `json:"state"`
	Input  string `json:"input"`
	Output string `json:"output"`
	Pct    int    `json:"pct"`
	Error  string `json:"error"`
}

// App owns the HTTP handlers, the single job slot and the state file.
type App struct {
	cfg       Config
	logger    *log.Logger
	statePath string

	mu      sync.Mutex
	state   State
	running bool
	idleOut bool

	ctx      context.Context
	cancel   context.CancelFunc
	wg       sync.WaitGroup
	stopping atomic.Bool
	stateMu  sync.Mutex // serialises state.json writers

	idleMu      sync.Mutex
	idleTimer   *time.Timer
	idleExpired chan struct{}
}

func newApp(cfg Config) *App {
	if cfg.BaseDir == "" {
		cfg.BaseDir = defaultBaseDir
	}
	if cfg.ModuleDir == "" {
		cfg.ModuleDir = "."
	}
	if cfg.ListenAddr == "" {
		cfg.ListenAddr = defaultListen
	}
	if cfg.EncPath == "" {
		cfg.EncPath = filepath.Join(cfg.ModuleDir, "mp3enc")
	}
	if cfg.LogOut == nil {
		cfg.LogOut = os.Stderr
	}

	base := cfg.BaseDir
	if resolved, err := filepath.EvalSymlinks(base); err == nil {
		base = resolved
	}
	cfg.BaseDir = filepath.Clean(base)

	ctx, cancel := context.WithCancel(context.Background())
	return &App{
		cfg:       cfg,
		logger:    log.New(cfg.LogOut, "mp3d: ", log.LstdFlags),
		statePath:   filepath.Join(cfg.ModuleDir, "state.json"),
		state:       State{State: "idle"},
		ctx:         ctx,
		cancel:      cancel,
		idleExpired: make(chan struct{}, 1),
	}
}

// IdleDone is closed-signalled when the daemon has been idle for IdleTimeout.
func (a *App) IdleDone() <-chan struct{} {
	return a.idleExpired
}

// touchIdle (re)arms the idle timer; called on any request and after a job.
func (a *App) touchIdle() {
	if a.cfg.IdleTimeout <= 0 || a.stopping.Load() {
		return
	}
	a.idleMu.Lock()
	if a.idleTimer == nil {
		a.idleTimer = time.AfterFunc(a.cfg.IdleTimeout, a.onIdle)
	} else {
		a.idleTimer.Reset(a.cfg.IdleTimeout)
	}
	a.idleMu.Unlock()
}

func (a *App) cancelIdle() {
	a.idleMu.Lock()
	if a.idleTimer != nil {
		a.idleTimer.Stop()
		a.idleTimer = nil
	}
	a.idleMu.Unlock()
}

func (a *App) onIdle() {
	a.mu.Lock()
	if a.running || a.stopping.Load() {
		a.mu.Unlock()
		return
	}
	a.idleOut = true
	a.mu.Unlock()
	select {
	case a.idleExpired <- struct{}{}:
	default:
	}
}

func (a *App) logf(format string, args ...any) {
	a.logger.Printf(format, args...)
}

func (a *App) snapshot() State {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.state
}

func (a *App) setState(st State) {
	a.mu.Lock()
	a.state = st
	a.mu.Unlock()
	a.writeState()
}

// writeState persists a snapshot of the current state atomically.
func (a *App) writeState() {
	a.mu.Lock()
	st := a.state
	a.mu.Unlock()
	a.persistState(st)
}

func (a *App) persistState(st State) {
	data, err := json.Marshal(st)
	if err != nil {
		return
	}
	data = append(data, '\n')

	a.stateMu.Lock()
	defer a.stateMu.Unlock()

	if err := os.MkdirAll(a.cfg.ModuleDir, 0o755); err != nil {
		a.logf("state dir: %v", err)
		return
	}
	tmp := a.statePath + ".tmp"
	if err := os.WriteFile(tmp, data, 0o644); err != nil {
		a.logf("write state: %v", err)
		return
	}
	if err := os.Rename(tmp, a.statePath); err != nil {
		a.logf("rename state: %v", err)
		os.Remove(tmp)
	}
}

// pathWithin reports whether p is strictly inside base.
func pathWithin(base, p string) bool {
	rel, err := filepath.Rel(base, p)
	if err != nil {
		return false
	}
	if rel == "." || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return false
	}
	return !filepath.IsAbs(rel)
}

// outputDir is where every encoded MP3 is collected, regardless of where the
// source WAV lives.
func (a *App) outputDir() string {
	return filepath.Join(a.cfg.BaseDir, "UserLibrary", "mp3")
}

// outputPath maps a resolved WAV path to its MP3 destination in outputDir,
// keeping the WAV's basename.
func (a *App) outputPath(resolvedIn string) string {
	base := filepath.Base(resolvedIn)
	base = strings.TrimSuffix(base, filepath.Ext(base)) + ".mp3"
	return filepath.Join(a.outputDir(), base)
}

// validatePath checks a requested input path and derives the output path.
func (a *App) validatePath(raw string) (inPath, outPath string, err error) {
	if raw == "" {
		return "", "", errors.New("empty path")
	}
	if !filepath.IsAbs(raw) {
		return "", "", errors.New("path must be absolute")
	}

	clean := filepath.Clean(raw)
	resolved, err := filepath.EvalSymlinks(clean)
	if err != nil {
		return "", "", errors.New("file not found")
	}
	if !pathWithin(a.cfg.BaseDir, resolved) {
		return "", "", fmt.Errorf("path must be under %s", a.cfg.BaseDir)
	}

	info, err := os.Stat(resolved)
	if err != nil {
		return "", "", errors.New("file not found")
	}
	if !info.Mode().IsRegular() {
		return "", "", errors.New("not a regular file")
	}

	ext := filepath.Ext(resolved)
	if !strings.EqualFold(ext, ".wav") {
		return "", "", errors.New("not a .wav file")
	}

	return resolved, a.outputPath(resolved), nil
}

// startJob claims the single job slot and launches the encoder. It returns
// false if a job is already running.
func (a *App) startJob(in, out string) bool {
	a.mu.Lock()
	if a.running || a.idleOut {
		a.mu.Unlock()
		return false
	}
	a.running = true
	a.state = State{State: "encoding", Input: in, Output: out, Pct: 0}
	a.mu.Unlock()

	a.cancelIdle()
	a.writeState()
	a.wg.Add(1)
	go a.runJob(in, out)
	return true
}

func (a *App) runJob(in, out string) {
	defer a.wg.Done()

	cmd := exec.CommandContext(a.ctx, a.cfg.EncPath, in, out, encodeBitrate)
	stderr, err := cmd.StderrPipe()
	if err != nil {
		a.finishJob(in, out, fmt.Errorf("cannot start encoder: %v", err))
		return
	}
	if err := cmd.Start(); err != nil {
		if a.stopping.Load() {
			a.cleanupStopped(out)
			return
		}
		a.finishJob(in, out, fmt.Errorf("cannot start encoder: %v", err))
		return
	}

	tickDone := make(chan struct{})
	stopTick := make(chan struct{})
	go func() {
		defer close(tickDone)
		ticker := time.NewTicker(time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-ticker.C:
				a.writeState()
			case <-stopTick:
				return
			case <-a.ctx.Done():
				return
			}
		}
	}()

	var lastErr string
	scanner := bufio.NewScanner(stderr)
	scanner.Buffer(make([]byte, 0, 4096), 1<<20)
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" {
			continue
		}
		if strings.HasPrefix(line, "PROGRESS ") {
			if pct, err := strconv.Atoi(strings.TrimSpace(strings.TrimPrefix(line, "PROGRESS "))); err == nil {
				if pct < 0 {
					pct = 0
				}
				if pct > 100 {
					pct = 100
				}
				a.mu.Lock()
				a.state.Pct = pct
				a.mu.Unlock()
			}
			continue
		}
		lastErr = line
		a.logf("%s", line)
	}

	waitErr := cmd.Wait()
	close(stopTick)
	<-tickDone

	if a.stopping.Load() {
		a.cleanupStopped(out)
		return
	}
	if waitErr != nil {
		msg := lastErr
		if msg == "" {
			msg = describeExit(waitErr)
		}
		a.finishJob(in, out, errors.New(msg))
		return
	}
	a.finishJob(in, out, nil)
}

func describeExit(err error) string {
	var ee *exec.ExitError
	if errors.As(err, &ee) {
		if code := ee.ExitCode(); code >= 0 {
			return fmt.Sprintf("mp3enc exited with status %d", code)
		}
		return "mp3enc was terminated"
	}
	return err.Error()
}

func (a *App) finishJob(in, out string, jobErr error) {
	if jobErr != nil {
		os.Remove(out + ".tmp")
	}
	a.mu.Lock()
	a.running = false
	if jobErr != nil {
		a.state = State{State: "error", Input: in, Output: out, Pct: a.state.Pct, Error: jobErr.Error()}
	} else {
		a.state = State{State: "done", Input: in, Output: out, Pct: 100}
	}
	a.mu.Unlock()
	a.writeState()
	debug.FreeOSMemory()
	a.touchIdle()
}

func (a *App) cleanupStopped(out string) {
	os.Remove(out + ".tmp")
	a.mu.Lock()
	a.running = false
	a.mu.Unlock()
	a.touchIdle()
}

// Shutdown stops the running job (if any) and waits for it to be cleaned up.
func (a *App) Shutdown() {
	a.stopping.Store(true)
	a.cancelIdle()
	a.cancel()
	a.wg.Wait()
}

func (a *App) handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("/status", a.handleStatus)
	mux.HandleFunc("/encode", a.handleEncode)
	return mux
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func (a *App) handleStatus(w http.ResponseWriter, r *http.Request) {
	a.touchIdle()
	if r.Method != http.MethodGet {
		w.Header().Set("Allow", http.MethodGet)
		writeJSON(w, http.StatusMethodNotAllowed, map[string]string{"error": "method not allowed"})
		return
	}
	writeJSON(w, http.StatusOK, a.snapshot())
}

func (a *App) handleEncode(w http.ResponseWriter, r *http.Request) {
	a.touchIdle()
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", http.MethodPost)
		writeJSON(w, http.StatusMethodNotAllowed, map[string]string{"error": "method not allowed"})
		return
	}

	var req struct {
		Path string `json:"path"`
	}
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20))
	if err := dec.Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid JSON body"})
		return
	}

	in, out, err := a.validatePath(req.Path)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}

	if err := os.MkdirAll(filepath.Dir(out), 0o755); err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "cannot create output folder"})
		return
	}

	if !a.startJob(in, out) {
		writeJSON(w, http.StatusConflict, map[string]string{"error": "busy"})
		return
	}
	writeJSON(w, http.StatusOK, a.snapshot())
}

func envOr(key, fallback string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return fallback
}

func main() {
	// The daemon only relays one job to mp3enc; keep its own runtime tiny.
	runtime.GOMAXPROCS(1)
	debug.SetMemoryLimit(16 << 20)

	moduleDir := os.Getenv("SCHWUNG_MODULE_DIR")
	if moduleDir == "" {
		if exe, err := os.Executable(); err == nil {
			moduleDir = filepath.Dir(exe)
		}
	}

	idleSeconds := 20
	if v := os.Getenv("WAV2MP3_IDLE_SECONDS"); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n >= 0 {
			idleSeconds = n
		}
	}

	cfg := Config{
		BaseDir:     envOr("WAV2MP3_BASE_DIR", defaultBaseDir),
		ModuleDir:   moduleDir,
		ListenAddr:  envOr("WAV2MP3_LISTEN", defaultListen),
		IdleTimeout: time.Duration(idleSeconds) * time.Second,
	}
	app := newApp(cfg)
	app.setState(State{State: "idle"})
	app.touchIdle()

	ln, err := net.Listen("tcp", cfg.ListenAddr)
	if err != nil {
		app.logf("listen %s: %v", cfg.ListenAddr, err)
		os.Exit(1)
	}

	srv := &http.Server{
		Handler:           app.handler(),
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       defaultHTTPWait,
		WriteTimeout:      defaultHTTPWait,
		IdleTimeout:       30 * time.Second,
	}

	sigCh := make(chan os.Signal, 1)
	signal.Notify(sigCh, os.Interrupt, syscall.SIGTERM)
	go func() {
		select {
		case <-sigCh:
			app.logf("shutting down")
		case <-app.IdleDone():
			app.logf("idle for %s, exiting", cfg.IdleTimeout)
		}
		app.Shutdown()
		_ = srv.Close()
	}()

	app.logf("listening on %s (module %s)", ln.Addr(), cfg.ModuleDir)
	if err := srv.Serve(ln); err != nil && !errors.Is(err, http.ErrServerClosed) {
		app.logf("serve: %v", err)
		app.Shutdown()
		os.Exit(1)
	}
	app.Shutdown()
}
