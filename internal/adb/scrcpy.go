package adb

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"
)

// ScrcpyManager spawns and tracks per-serial scrcpy processes.
type ScrcpyManager struct {
	mu      sync.Mutex
	procs   map[string]*exec.Cmd // serial → running process
	closed  bool
	binPath string
	major   int // cached scrcpy major version (0 = not yet probed/unknown)
	// onExit is notified when a mirror ends. See OnExit.
	onExit func(serial string)
	// onFocus brings a newly started (or already-running) mirror window to the
	// foreground on platforms where fork+exec'd GUI tools start unfocused.
	onFocus func(pid int, done <-chan struct{})
}

// scrcpyV2OnlyFlags are options the v1.x CLI rejects; they're stripped unless we
// confirm scrcpy is v2+. Add future version-gated flags here.
var scrcpyV2OnlyFlags = map[string]bool{"--video-codec": true}

func NewScrcpyManager() *ScrcpyManager {
	return &ScrcpyManager{procs: map[string]*exec.Cmd{}}
}

// OnExit registers a callback fired when a mirror process ends, for any reason
// — the user closing the window, the device unplugging, a crash. Set once at
// startup.
func (m *ScrcpyManager) OnExit(f func(serial string)) {
	m.mu.Lock()
	m.onExit = f
	m.mu.Unlock()
}

// OnFocus registers an optional platform callback invoked with the scrcpy PID
// when a mirror starts (or when Start is called for an already-active serial).
func (m *ScrcpyManager) OnFocus(f func(pid int, done <-chan struct{})) {
	m.mu.Lock()
	m.onFocus = f
	m.mu.Unlock()
}

func (m *ScrcpyManager) Binary() (string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.binPath != "" {
		if _, err := os.Stat(m.binPath); err == nil {
			return m.binPath, nil
		}
		m.binPath = ""
	}
	candidates := []string{"scrcpy"}
	if runtime.GOOS == "darwin" {
		candidates = append(candidates,
			"/opt/homebrew/bin/scrcpy",
			"/usr/local/bin/scrcpy",
		)
	}
	for _, c := range candidates {
		if p, err := exec.LookPath(c); err == nil {
			m.binPath = p
			return p, nil
		}
		if _, err := os.Stat(c); err == nil {
			m.binPath = c
			return c, nil
		}
	}
	return "", errors.New("scrcpy not found in PATH (install: brew install scrcpy / apt install scrcpy)")
}

// Available reports whether scrcpy is callable on this host.
func (m *ScrcpyManager) Available() bool {
	_, err := m.Binary()
	return err == nil
}

// IsActive reports whether the manager still owns a mirror for this serial.
// The Wait goroutine removes the process as soon as it exits.
func (m *ScrcpyManager) IsActive(serial string) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.procs[serial] != nil
}

// scrcpyEnv returns an environment slice suitable for scrcpy. It copies the
// current process env, prepends Homebrew / local-bin to PATH (so scrcpy can
// find adb when the app is launched from Finder/Dock with a minimal PATH), and
// sets the ADB variable that scrcpy 4+ uses to locate the adb executable.
func scrcpyEnv() []string {
	env := os.Environ()

	// Prepend common tool paths so scrcpy can locate adb.
	extra := "/usr/local/bin:/opt/homebrew/bin"
	newEnv := make([]string, 0, len(env)+2)
	for _, e := range env {
		if v, ok := strings.CutPrefix(e, "PATH="); ok {
			e = "PATH=" + extra + ":" + v
		}
		newEnv = append(newEnv, e)
	}

	// Set the ADB env var that scrcpy 4+ honours directly.
	adbPath := resolveADBForScrcpy()
	if adbPath != "" {
		// Replace existing ADB= if present, else append.
		found := false
		for i, e := range newEnv {
			if strings.HasPrefix(e, "ADB=") {
				newEnv[i] = "ADB=" + adbPath
				found = true
				break
			}
		}
		if !found {
			newEnv = append(newEnv, "ADB="+adbPath)
		}
	}
	return newEnv
}

// resolveADBForScrcpy tries common locations for the adb binary.
func resolveADBForScrcpy() string {
	candidates := []string{
		"adb",
		"/usr/local/bin/adb",
		"/opt/homebrew/bin/adb",
	}
	if h := os.Getenv("HOME"); h != "" {
		candidates = append(candidates, h+"/Library/Android/sdk/platform-tools/adb")
	}
	if ah := os.Getenv("ANDROID_HOME"); ah != "" {
		candidates = append(candidates, ah+"/platform-tools/adb")
	}
	for _, c := range candidates {
		if p, err := exec.LookPath(c); err == nil {
			return p
		}
		if _, err := os.Stat(c); err == nil {
			return c
		}
	}
	return ""
}

// Start launches `scrcpy -s SERIAL [extra args...]` detached from our stdio.
// If a scrcpy is already running for this serial, it is left as-is.
//
// A 400 ms grace window after start is used to detect immediate failures (bad
// flags, device not authorised, codec error, etc.) and surface them as an error
// rather than silently doing nothing.
// ScrcpyDefaultArgs are the flags adbq mirrors with: a capped framerate and
// h264 avoid codec trouble on older devices, and the window title says which
// device is on screen. Exported so the preview and the launch cannot disagree.
func ScrcpyDefaultArgs(serial string) []string {
	return []string{
		"--max-fps", "30",
		"--video-codec", "h264",
		"--window-title", "adbq · " + serial,
	}
}

// Command renders the command Start would run, after dropping the flags this
// scrcpy build does not understand — showing a flag that gets filtered out
// would be showing a command that never ran.
func (m *ScrcpyManager) Command(serial string, extraArgs []string) string {
	bin, err := m.Binary()
	if err != nil {
		return ""
	}
	args := append([]string{"-s", serial}, m.filterUnsupportedArgs(extraArgs)...)
	return HostCommandText(bin, args...)
}

func (m *ScrcpyManager) Start(ctx context.Context, serial string, extraArgs []string) error {
	m.mu.Lock()
	existing := m.procs[serial]
	focus := m.onFocus
	m.mu.Unlock()
	if existing != nil {
		if focus != nil && existing.Process != nil {
			focus(existing.Process.Pid, nil)
		}
		return nil
	}
	bin, err := m.Binary()
	if err != nil {
		return err
	}
	args := append([]string{"-s", serial}, m.filterUnsupportedArgs(extraArgs)...)
	cmd := exec.Command(bin, args...)
	cmd.Stdin = nil
	cmd.Stdout = nil
	// Capture stderr so we can surface early-exit error messages.
	var stderrBuf bytes.Buffer
	cmd.Stderr = &stderrBuf
	cmd.Env = scrcpyEnv()

	m.mu.Lock()
	if m.closed {
		m.mu.Unlock()
		return errors.New("scrcpy manager is shutting down")
	}
	if existing := m.procs[serial]; existing != nil {
		focus := m.onFocus
		m.mu.Unlock()
		if focus != nil && existing.Process != nil {
			focus(existing.Process.Pid, nil)
		}
		return nil
	}
	if err := ctx.Err(); err != nil {
		m.mu.Unlock()
		return err
	}
	if err := cmd.Start(); err != nil {
		m.mu.Unlock()
		return err
	}
	m.procs[serial] = cmd
	focus = m.onFocus
	m.mu.Unlock()

	// done is closed by the Wait goroutine when scrcpy exits.
	done := make(chan struct{})
	if focus != nil && cmd.Process != nil {
		focus(cmd.Process.Pid, done)
	}
	go func() {
		_ = cmd.Wait()
		m.mu.Lock()
		if m.procs[serial] == cmd {
			delete(m.procs, serial)
		}
		onExit := m.onExit
		stillActive := m.procs[serial] != nil
		m.mu.Unlock()
		close(done)
		// The mirror closing is something adbq witnesses directly. Announcing it
		// is what lets the UI drop the two pollers that used to ask "is scrcpy
		// still up?" every couple of seconds — a question only this process
		// could answer, being the one that started it.
		if onExit != nil && !stillActive {
			onExit(serial)
		}
	}()

	// If scrcpy exits within the grace window, treat it as a start failure.
	select {
	case <-done:
		msg := strings.TrimSpace(stderrBuf.String())
		if msg == "" {
			msg = "scrcpy exited immediately — check device authorisation and connection"
		}
		// Keep only the last meaningful line to avoid flooding the toast.
		if lines := strings.Split(msg, "\n"); len(lines) > 1 {
			for i := len(lines) - 1; i >= 0; i-- {
				if t := strings.TrimSpace(lines[i]); t != "" {
					msg = t
					break
				}
			}
		}
		return fmt.Errorf("%s", msg)
	case <-time.After(400 * time.Millisecond):
		return nil
	case <-ctx.Done():
		_ = cmd.Process.Kill()
		return ctx.Err()
	}
}

// filterUnsupportedArgs drops v2-only flags (and their values) when scrcpy is
// not confirmed to be v2+. The defaults these flags request (e.g. h264) are
// already scrcpy's defaults, so v1.x loses nothing but a fatal "unknown option".
func (m *ScrcpyManager) filterUnsupportedArgs(args []string) []string {
	if m.majorVersion() >= 2 {
		return args
	}
	out := make([]string, 0, len(args))
	for i := 0; i < len(args); i++ {
		if scrcpyV2OnlyFlags[args[i]] {
			i++ // also skip the flag's value
			continue
		}
		out = append(out, args[i])
	}
	return out
}

// majorVersion returns scrcpy's major version (2 for "scrcpy 2.4"), or 0 when it
// can't be determined. Cached after the first successful probe.
func (m *ScrcpyManager) majorVersion() int {
	m.mu.Lock()
	cached := m.major
	m.mu.Unlock()
	if cached != 0 {
		return cached
	}
	bin, err := m.Binary()
	if err != nil {
		return 0
	}
	out, _ := exec.Command(bin, "--version").CombinedOutput()
	v := parseScrcpyMajor(string(out))
	if v > 0 {
		m.mu.Lock()
		m.major = v
		m.mu.Unlock()
	}
	return v
}

// parseScrcpyMajor extracts the major version from `scrcpy --version` output
// (first line like "scrcpy 2.4 <https://...>").
func parseScrcpyMajor(out string) int {
	fields := strings.Fields(out)
	for i, f := range fields {
		if strings.EqualFold(f, "scrcpy") && i+1 < len(fields) {
			major, _, _ := strings.Cut(fields[i+1], ".")
			if n, err := strconv.Atoi(major); err == nil {
				return n
			}
		}
	}
	return 0
}

// Stop terminates the tracked scrcpy for the serial.
func (m *ScrcpyManager) Stop(serial string) error {
	m.mu.Lock()
	cmd := m.procs[serial]
	delete(m.procs, serial)
	m.mu.Unlock()
	if cmd == nil || cmd.Process == nil {
		return nil
	}
	return cmd.Process.Kill()
}

// StopAll kills any tracked scrcpy windows (used on app shutdown).
func (m *ScrcpyManager) StopAll() {
	m.mu.Lock()
	m.closed = true
	procs := make([]*exec.Cmd, 0, len(m.procs))
	for _, c := range m.procs {
		procs = append(procs, c)
	}
	m.procs = map[string]*exec.Cmd{}
	m.mu.Unlock()
	for _, c := range procs {
		if c.Process != nil {
			_ = c.Process.Kill()
		}
	}
}
