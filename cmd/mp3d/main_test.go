package main

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

func realTempDir(t *testing.T) string {
	t.Helper()
	d := t.TempDir()
	if resolved, err := filepath.EvalSymlinks(d); err == nil {
		d = resolved
	}
	return d
}

func newTestApp(t *testing.T, baseDir, encPath string) *App {
	t.Helper()
	moduleDir := t.TempDir()
	app := newApp(Config{
		BaseDir:   baseDir,
		ModuleDir: moduleDir,
		EncPath:   encPath,
		LogOut:    io.Discard,
	})
	t.Cleanup(app.Shutdown)
	return app
}

func writeFile(t *testing.T, path string, data []byte) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, data, 0o644); err != nil {
		t.Fatal(err)
	}
}

// writeScript creates an executable fake encoder. The script receives the same
// argv as mp3enc: $1 input, $2 output, $3 bitrate.
func writeScript(t *testing.T, body string) string {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("fake encoder uses /bin/sh")
	}
	p := filepath.Join(t.TempDir(), "fakeenc")
	if err := os.WriteFile(p, []byte("#!/bin/sh\n"+body), 0o755); err != nil {
		t.Fatal(err)
	}
	return p
}

func postEncode(t *testing.T, baseURL, wavPath string, wantStatus int) State {
	t.Helper()
	body, _ := json.Marshal(map[string]string{"path": wavPath})
	resp, err := http.Post(baseURL+"/encode", "application/json", bytes.NewReader(body))
	if err != nil {
		t.Fatalf("POST /encode: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != wantStatus {
		b, _ := io.ReadAll(resp.Body)
		t.Fatalf("POST /encode status = %d, want %d: %s", resp.StatusCode, wantStatus, b)
	}
	var st State
	if wantStatus == http.StatusOK {
		if err := json.NewDecoder(resp.Body).Decode(&st); err != nil {
			t.Fatalf("decode encode response: %v", err)
		}
	}
	return st
}

func getStatus(t *testing.T, baseURL string) State {
	t.Helper()
	resp, err := http.Get(baseURL + "/status")
	if err != nil {
		t.Fatalf("GET /status: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET /status status = %d", resp.StatusCode)
	}
	var st State
	if err := json.NewDecoder(resp.Body).Decode(&st); err != nil {
		t.Fatalf("decode status: %v", err)
	}
	return st
}

func waitTerminal(t *testing.T, baseURL string, timeout time.Duration) State {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for {
		st := getStatus(t, baseURL)
		if st.State == "done" || st.State == "error" {
			return st
		}
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for terminal state; last %+v", st)
		}
		time.Sleep(25 * time.Millisecond)
	}
}

func readStateFile(t *testing.T, app *App) State {
	t.Helper()
	data, err := os.ReadFile(app.statePath)
	if err != nil {
		t.Fatalf("read state.json: %v", err)
	}
	var st State
	if err := json.Unmarshal(data, &st); err != nil {
		t.Fatalf("parse state.json: %v", err)
	}
	return st
}

func TestValidatePath(t *testing.T) {
	base := realTempDir(t)
	app := newTestApp(t, base, "/bin/true")

	songDir := filepath.Join(base, "UserLibrary", "Recordings", "Song Mode")
	if err := os.MkdirAll(songDir, 0o755); err != nil {
		t.Fatal(err)
	}

	song := filepath.Join(songDir, "song.wav")
	writeFile(t, song, []byte("RIFF"))
	upper := filepath.Join(songDir, "LOUD.WAV")
	writeFile(t, upper, []byte("RIFF"))
	notWav := filepath.Join(songDir, "notes.txt")
	writeFile(t, notWav, []byte("hello"))
	dirWav := filepath.Join(songDir, "folder.wav")
	if err := os.Mkdir(dirWav, 0o755); err != nil {
		t.Fatal(err)
	}

	outside := filepath.Join(realTempDir(t), "outside.wav")
	writeFile(t, outside, []byte("RIFF"))

	// A file next to the base directory, reachable only with "..".
	evil := filepath.Join(filepath.Dir(base), "evil.wav")
	writeFile(t, evil, []byte("RIFF"))
	t.Cleanup(func() { os.Remove(evil) })
	dotdot := filepath.Join(base, "UserLibrary", "..", "..", "evil.wav")

	cases := []struct {
		name    string
		path    string
		wantErr bool
		wantIn  string
		wantOut string
	}{
		{"valid wav", song, false, song, filepath.Join(base, "UserLibrary", "mp3", "song.mp3")},
		{"uppercase extension", upper, false, upper, filepath.Join(base, "UserLibrary", "mp3", "LOUD.mp3")},
		{"not wav", notWav, true, "", ""},
		{"directory with wav name", dirWav, true, "", ""},
		{"outside base", outside, true, "", ""},
		{"dotdot escape", dotdot, true, "", ""},
		{"missing file", filepath.Join(songDir, "missing.wav"), true, "", ""},
		{"relative path", "UserLibrary/Recordings/Song Mode/song.wav", true, "", ""},
		{"empty path", "", true, "", ""},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			in, out, err := app.validatePath(tc.path)
			if tc.wantErr {
				if err == nil {
					t.Fatalf("expected error, got in=%q out=%q", in, out)
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if in != tc.wantIn {
				t.Errorf("in = %q, want %q", in, tc.wantIn)
			}
			if out != tc.wantOut {
				t.Errorf("out = %q, want %q", out, tc.wantOut)
			}
		})
	}
}

func TestValidatePathSymlinks(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("symlinks need extra privileges on Windows")
	}
	base := realTempDir(t)
	app := newTestApp(t, base, "/bin/true")

	lib := filepath.Join(base, "UserLibrary")
	realSong := filepath.Join(lib, "real.wav")
	writeFile(t, realSong, []byte("RIFF"))

	outside := filepath.Join(realTempDir(t), "outside.wav")
	writeFile(t, outside, []byte("RIFF"))
	escape := filepath.Join(lib, "escape.wav")
	if err := os.Symlink(outside, escape); err != nil {
		t.Skipf("cannot create symlink: %v", err)
	}
	if _, _, err := app.validatePath(escape); err == nil {
		t.Fatal("expected a symlink escaping the base directory to be rejected")
	}

	inside := filepath.Join(lib, "inside.wav")
	if err := os.Symlink(realSong, inside); err != nil {
		t.Skipf("cannot create symlink: %v", err)
	}
	in, out, err := app.validatePath(inside)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if in != realSong {
		t.Errorf("in = %q, want %q", in, realSong)
	}
	wantRealOut := filepath.Join(base, "UserLibrary", "mp3", "real.mp3")
	if out != wantRealOut {
		t.Errorf("out = %q, want %q", out, wantRealOut)
	}
}

func TestEncodeStateTransitions(t *testing.T) {
	base := realTempDir(t)
	script := writeScript(t, `
echo "PROGRESS 10" >&2
sleep 0.3
echo "PROGRESS 60" >&2
printf 'fake-mp3' > "$2"
sleep 0.05
echo "PROGRESS 100" >&2
exit 0
`)
	app := newTestApp(t, base, script)
	wav := filepath.Join(base, "song.wav")
	writeFile(t, wav, []byte("RIFF"))
	wantOut := filepath.Join(base, "UserLibrary", "mp3", "song.mp3")

	srv := httptest.NewServer(app.handler())
	defer srv.Close()

	st := postEncode(t, srv.URL, wav, http.StatusOK)
	if st.State != "encoding" {
		t.Fatalf("POST state = %q, want encoding", st.State)
	}
	if st.Input != wav || st.Output != wantOut {
		t.Errorf("POST paths = %q -> %q, want %q -> %q", st.Input, st.Output, wav, wantOut)
	}

	// The encoding transition is persisted to state.json.
	onDisk := readStateFile(t, app)
	if onDisk.State != "encoding" && onDisk.State != "done" {
		t.Fatalf("state.json state = %q, want encoding or done", onDisk.State)
	}

	final := waitTerminal(t, srv.URL, 5*time.Second)
	if final.State != "done" {
		t.Fatalf("final state = %+v, want done", final)
	}
	if final.Pct != 100 {
		t.Errorf("pct = %d, want 100", final.Pct)
	}
	if final.Error != "" {
		t.Errorf("error = %q, want empty", final.Error)
	}
	if final.Input != wav || final.Output != wantOut {
		t.Errorf("final paths = %+v", final)
	}
	if data, err := os.ReadFile(wantOut); err != nil || string(data) != "fake-mp3" {
		t.Errorf("output file = %q, err %v", data, err)
	}
	if _, err := os.Stat(filepath.Join(base, "UserLibrary", "mp3")); err != nil {
		t.Errorf("output folder was not created: %v", err)
	}
	if _, err := os.Stat(filepath.Join(base, "song.mp3")); !os.IsNotExist(err) {
		t.Errorf("MP3 should not be written next to the source WAV: %v", err)
	}

	disk := readStateFile(t, app)
	if disk != final {
		t.Errorf("state.json = %+v, /status = %+v", disk, final)
	}
}

func TestEncoderErrorState(t *testing.T) {
	base := realTempDir(t)
	script := writeScript(t, `
echo "mp3enc: unsupported PCM bit depth" >&2
exit 1
`)
	app := newTestApp(t, base, script)
	wav := filepath.Join(base, "bad.wav")
	writeFile(t, wav, []byte("RIFF"))
	wantOut := filepath.Join(base, "UserLibrary", "mp3", "bad.mp3")

	srv := httptest.NewServer(app.handler())
	defer srv.Close()

	postEncode(t, srv.URL, wav, http.StatusOK)
	final := waitTerminal(t, srv.URL, 5*time.Second)
	if final.State != "error" {
		t.Fatalf("state = %q, want error", final.State)
	}
	if !strings.Contains(final.Error, "unsupported PCM bit depth") {
		t.Errorf("error = %q, want it to contain the encoder message", final.Error)
	}
	if _, err := os.Stat(wantOut + ".tmp"); !os.IsNotExist(err) {
		t.Errorf("tmp file was not cleaned up: %v", err)
	}
	if _, err := os.Stat(wantOut); !os.IsNotExist(err) {
		t.Errorf("output file should not exist on error: %v", err)
	}
}

func TestMissingEncoderReportsError(t *testing.T) {
	base := realTempDir(t)
	app := newTestApp(t, base, filepath.Join(t.TempDir(), "no-such-encoder"))
	wav := filepath.Join(base, "x.wav")
	writeFile(t, wav, []byte("RIFF"))

	srv := httptest.NewServer(app.handler())
	defer srv.Close()

	postEncode(t, srv.URL, wav, http.StatusOK)
	final := waitTerminal(t, srv.URL, 5*time.Second)
	if final.State != "error" {
		t.Fatalf("state = %q, want error", final.State)
	}
	if !strings.Contains(final.Error, "cannot start encoder") {
		t.Errorf("error = %q, want it to mention the encoder could not start", final.Error)
	}
}

func TestBusy409AndShutdownCleanup(t *testing.T) {
	base := realTempDir(t)
	script := writeScript(t, `
printf 'partial' > "$2.tmp"
exec sleep 30
`)
	app := newTestApp(t, base, script)
	wav := filepath.Join(base, "song.wav")
	writeFile(t, wav, []byte("RIFF"))
	wantOut := filepath.Join(base, "UserLibrary", "mp3", "song.mp3")

	srv := httptest.NewServer(app.handler())
	defer srv.Close()

	postEncode(t, srv.URL, wav, http.StatusOK)

	deadline := time.Now().Add(3 * time.Second)
	for {
		if _, err := os.Stat(wantOut + ".tmp"); err == nil {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("fake encoder never created its tmp file")
		}
		time.Sleep(10 * time.Millisecond)
	}

	postEncode(t, srv.URL, wav, http.StatusConflict)

	start := time.Now()
	app.Shutdown()
	if elapsed := time.Since(start); elapsed > 3*time.Second {
		t.Fatalf("Shutdown took %v", elapsed)
	}
	if _, err := os.Stat(wantOut + ".tmp"); !os.IsNotExist(err) {
		t.Errorf("tmp file left behind after shutdown: %v", err)
	}
}

func TestHTTPValidation(t *testing.T) {
	base := realTempDir(t)
	app := newTestApp(t, base, "/bin/true")
	srv := httptest.NewServer(app.handler())
	defer srv.Close()

	if st := getStatus(t, srv.URL); st.State != "idle" {
		t.Fatalf("initial state = %q, want idle", st.State)
	}

	resp, err := http.Post(srv.URL+"/encode", "application/json", strings.NewReader("{"))
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusBadRequest {
		t.Errorf("invalid JSON status = %d, want 400", resp.StatusCode)
	}

	postEncode(t, srv.URL, filepath.Join(base, "missing.wav"), http.StatusBadRequest)

	resp, err = http.Get(srv.URL + "/encode")
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusMethodNotAllowed {
		t.Errorf("GET /encode status = %d, want 405", resp.StatusCode)
	}

	resp, err = http.Post(srv.URL+"/status", "application/json", strings.NewReader(""))
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusMethodNotAllowed {
		t.Errorf("POST /status status = %d, want 405", resp.StatusCode)
	}
}

func TestIdleExit(t *testing.T) {
	base := realTempDir(t)
	app := newApp(Config{
		BaseDir:     base,
		ModuleDir:   t.TempDir(),
		EncPath:     "/bin/true",
		LogOut:      io.Discard,
		IdleTimeout: 200 * time.Millisecond,
	})
	t.Cleanup(app.Shutdown)
	srv := httptest.NewServer(app.handler())
	defer srv.Close()

	getStatus(t, srv.URL)
	select {
	case <-app.IdleDone():
		t.Fatal("idle exit fired immediately")
	case <-time.After(60 * time.Millisecond):
	}

	// A request resets the timer.
	getStatus(t, srv.URL)
	select {
	case <-app.IdleDone():
		t.Fatal("idle exit fired before the timeout after activity")
	case <-time.After(80 * time.Millisecond):
	}

	select {
	case <-app.IdleDone():
	case <-time.After(3 * time.Second):
		t.Fatal("idle exit did not fire after the timeout")
	}
}

func TestIdleExitSuppressedWhileJobRuns(t *testing.T) {
	base := realTempDir(t)
	script := writeScript(t, `
printf 'partial' > "$2.tmp"
exec sleep 30
`)
	app := newApp(Config{
		BaseDir:     base,
		ModuleDir:   t.TempDir(),
		EncPath:     script,
		LogOut:      io.Discard,
		IdleTimeout: 120 * time.Millisecond,
	})
	t.Cleanup(app.Shutdown)
	wav := filepath.Join(base, "song.wav")
	writeFile(t, wav, []byte("RIFF"))
	srv := httptest.NewServer(app.handler())
	defer srv.Close()

	postEncode(t, srv.URL, wav, http.StatusOK)
	select {
	case <-app.IdleDone():
		t.Fatal("idle exit fired while a job was running")
	case <-time.After(350 * time.Millisecond):
	}
}
