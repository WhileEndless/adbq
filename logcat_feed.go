package main

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"adbq/internal/adb"

	"github.com/wailsapp/wails/v2/pkg/runtime"
)

// A chatty device emits well over a hundred log lines per second. Emitting one
// Wails event per line made the UI spend all its time in the JS bridge and in
// React re-renders, so the feed coalesces lines into arrays: at most one event
// per flushEvery, or earlier once maxBatch lines have piled up.
const (
	flushEvery = 100 * time.Millisecond
	maxBatch   = 400
	// feedBuffer absorbs a burst (e.g. the initial `-T` tail dump) while the
	// batcher is between flushes.
	feedBuffer = 8192
)

// procRefreshEvery is how often the pid→owner table is re-read. Processes come
// and go constantly; anything longer and a freshly launched app's lines stay
// unattributed for too long.
const procRefreshEvery = 4 * time.Second

// procNudgeGap throttles the out-of-band refreshes triggered by an unknown pid,
// so a stream full of short-lived pids cannot turn into a shell-call storm.
const procNudgeGap = time.Second

// probeTimeout bounds a single device round-trip made on the feed's behalf.
const probeTimeout = 10 * time.Second

// logcatFeed owns one device's logcat subscription: the underlying adb stream,
// the pid→owner snapshot used to tell app lines from OS ones, and the goroutine
// that batches entries out to the UI as `logcat:<serial>` events.
//
// It replaces the older one-event-per-line plumbing and folds in what used to
// be a separate pid supervisor: the periodic proc-table refresh already knows
// every pid, so a package filter can follow an app restart without a second
// round-trip to the device.
// logcatTailLines is the backfill a fresh feed asks for, so the pane has
// something on it immediately instead of waiting for the device to speak.
const logcatTailLines = 100

type logcatFeed struct {
	app    *App
	serial string
	ev     string
	pkg    string // package filter; "" = whole device

	// sys is the live "show OS-owned lines" switch. Atomic so the UI can flip
	// it without tearing down and restarting the adb process.
	sys atomic.Bool

	// dead is set when the adb process behind the current stream exits on its
	// own (device unplugged, adb server restarted, logd killed). The feed object
	// survives, but it will never emit again — EnsureLogcat uses this to tell a
	// healthy subscription from a hollow one.
	dead atomic.Bool

	// quiet suppresses event delivery while nothing is displaying the log.
	//
	// The feed used to run at full volume for the rest of the session after the
	// user visited the Logcat screen once: the adb stream, a proc-table refresh
	// every few seconds, and ten events a second crossing the webview bridge to
	// a component that had unmounted. The stream stays up — a log people come
	// back to should not have a hole in it — but nothing is delivered until
	// somebody is looking.
	quiet atomic.Bool

	lines  chan adb.LogEntry
	cancel context.CancelFunc
	done   chan struct{}
	nudge  chan struct{}
	clear  chan struct{}

	// dropped counts lines the forwarder had to discard because the UI fell
	// behind. Reported to the user on the next flush instead of leaving an
	// unexplained hole in the log.
	dropped atomic.Int64

	// emit is the sink for a finished batch. A field rather than a direct
	// runtime.EventsEmit call so the batching and filtering logic can be tested
	// without a live Wails context.
	emit func(event string, data any)

	mu            sync.Mutex
	stream        *adb.LogcatStream
	procs         map[int]adb.ProcOwner
	nudged        map[int]bool // pids we already asked the device about
	lastPID       int          // pid the package filter is currently pinned to
	hostFilterPID int          // non-zero when --pid is unsupported and filtering happens host-side
	usePidFlag    bool         // true when device logcat supports --pid (API 24+)
	useTailFlag   bool         // true when device logcat supports -T (API 23+)
	// lastPoll is stamped on every refresh ATTEMPT, not only on success: a
	// device whose `ps` keeps failing must not be re-probed in a tight loop.
	lastPoll time.Time
}

// startLogcatFeed spawns the adb stream plus the batching and proc-refresh
// goroutines. tailLines is passed through to `logcat -T` when supported.
func (a *App) startLogcatFeed(serial, pkg string, showSystem bool, tailLines int) (*logcatFeed, error) {
	ctx, cancel := context.WithCancel(a.ctx)
	usePidFlag, useTailFlag := true, true
	if caps := a.client.Capabilities(ctx, serial); caps != nil && caps.SDK > 0 {
		usePidFlag = caps.SDK >= 24
		useTailFlag = caps.SDK >= 23
	}
	f := &logcatFeed{
		app:         a,
		serial:      serial,
		ev:          "logcat:" + serial,
		pkg:         pkg,
		usePidFlag:  usePidFlag,
		useTailFlag: useTailFlag,
		lines:       make(chan adb.LogEntry, feedBuffer),
		cancel:      cancel,
		done:        make(chan struct{}),
		nudge:       make(chan struct{}, 1),
		clear:       make(chan struct{}, 1),
		nudged:      map[int]bool{},
		emit:        func(event string, data any) { runtime.EventsEmit(a.ctx, event, data) },
	}
	f.sys.Store(showSystem)

	// Snapshot processes *before* the stream starts so the initial `-T` tail is
	// classified correctly instead of streaming past unattributed.
	f.refreshProcs(ctx)

	go f.batch(ctx)
	go f.pollProcs(ctx)

	if pkg != "" {
		pid := f.pidForPackage(ctx, pkg)
		if pid == 0 {
			// The app is not running. Starting adb without --pid would quietly
			// stream the WHOLE device while the UI claims to be filtered, so
			// instead we start nothing and let pollProcs attach the moment the
			// package appears.
			f.emit(f.ev, []adb.LogEntry{{
				Level: "I", Tag: "adbq",
				Msg: fmt.Sprintf("%s is not running — waiting for it to start", pkg),
			}})
			return f, nil
		}
		if err := f.attach(ctx, pid, tailLines); err != nil {
			cancel()
			return nil, err
		}
		return f, nil
	}

	if err := f.attach(ctx, 0, tailLines); err != nil {
		cancel()
		return nil, err
	}
	return f, nil
}

// commandFlags reports the actual pid and tail arguments the running stream uses.
func (f *logcatFeed) commandFlags() (pid int, tail int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.usePidFlag {
		pid = f.lastPID
	}
	if f.useTailFlag {
		tail = logcatTailLines
	}
	return pid, tail
}

// attach starts an adb stream (optionally pid-filtered) and installs it as the
// feed's current one, retiring whatever it replaces. It is the single place a
// stream is swapped, so the "did someone stop us mid-start" check lives here.
func (f *logcatFeed) attach(ctx context.Context, pid, tailLines int) error {
	f.mu.Lock()
	usePidFlag := f.usePidFlag
	useTailFlag := f.useTailFlag
	f.mu.Unlock()

	s, err := f.app.client.StartLogcatWithFlags(ctx, f.serial, pid, feedBuffer, tailLines, usePidFlag, useTailFlag)
	if err != nil {
		return err
	}
	// StartLogcat talks to the device, so the feed may have been stopped while
	// we were away. Installing the stream then would leak the adb process and
	// resurrect a feed the UI has already discarded.
	if ctx.Err() != nil {
		s.Stop()
		return ctx.Err()
	}
	f.mu.Lock()
	old := f.stream
	f.stream, f.lastPID = s, pid
	if pid > 0 && !usePidFlag {
		f.hostFilterPID = pid
	} else {
		f.hostFilterPID = 0
	}
	f.mu.Unlock()
	if old != nil {
		old.Stop()
	}
	go f.forward(ctx, s)
	return nil
}

// SetShowSystem flips the OS-line filter on a running feed. Lines already
// dropped are not recovered — only what arrives from here on is affected.
func (f *logcatFeed) SetShowSystem(v bool) { f.sys.Store(v) }

// SetQuiet stops or resumes delivery to the UI. The device stream keeps running
// either way; only the events stop.
func (f *logcatFeed) SetQuiet(v bool) { f.quiet.Store(v) }

// send delivers a batch unless the feed is quiet.
func (f *logcatFeed) send(entries []adb.LogEntry) {
	if f.quiet.Load() || len(entries) == 0 {
		return
	}
	f.emit(f.ev, entries)
}

func (f *logcatFeed) Stop() {
	f.cancel()
	f.mu.Lock()
	s := f.stream
	f.stream = nil
	f.mu.Unlock()
	if s != nil {
		s.Stop()
	}
	<-f.done
}

// forward copies one adb stream's entries into the feed's shared channel, so a
// stream swap (app restarted under a package filter) is invisible to the
// batcher. Entries are dropped rather than blocking the reader when the buffer
// is full: falling behind must not stall the adb pipe and back up logd.
func (f *logcatFeed) forward(ctx context.Context, s *adb.LogcatStream) {
	for e := range s.Lines() {
		select {
		case f.lines <- e:
		default:
			f.dropped.Add(1)
		}
	}
	// The stream ended. If it is no longer the feed's current one, this was a
	// deliberate swap (the filtered app restarted under a new pid) and there is
	// nothing to do.
	f.mu.Lock()
	current := f.stream == s
	pid := f.lastPID
	f.mu.Unlock()
	if !current || ctx.Err() != nil {
		return
	}
	go f.recover(ctx, s.ExitReason(), pid)
}

// reconnectDelays is the backoff schedule for reviving a dropped stream. It
// starts fast because the common case — a USB link renegotiating, or the adb
// server dropping a transport while it is busy serving other commands — clears
// within a second, and ends slow enough that a genuinely absent device is not
// hammered.
var reconnectDelays = []time.Duration{
	400 * time.Millisecond,
	1 * time.Second,
	2 * time.Second,
	4 * time.Second,
}

// recover puts the feed back on the air after its adb process exited on its own.
//
// Without this the pane simply stopped: the feed was marked dead and only a
// remount or a filter change would rebuild it, so a user watching a log would
// see it freeze — with, at best, a cryptic "read: unexpected EOF" as the last
// line — and have no way to tell a quiet app from a broken stream. Streaming
// logs from a phone over USB drops routinely; treating every drop as fatal made
// the feature unreliable in exactly the situation it exists for.
//
// A permanent failure (a flag this logcat rejects, a missing buffer) is NOT
// retried — that would spin forever on something a retry cannot fix — and is
// reported to the user instead.
func (f *logcatFeed) recover(ctx context.Context, reason string, pid int) {
	// Pre-API-24 logcat rejects --pid and pre-API-23 rejects -T. Degrade flags
	// once and fall back to host-side PID filtering instead of letting the pane
	// die on older Android ROMs or older adb binaries.
	if adb.IsRejectedFlagError(reason) {
		f.mu.Lock()
		canDegrade := (pid > 0 && f.usePidFlag) || f.useTailFlag
		if pid > 0 && f.usePidFlag {
			f.usePidFlag = false
		}
		if f.useTailFlag {
			f.useTailFlag = false
		}
		f.mu.Unlock()
		if canDegrade {
			if err := f.attach(ctx, pid, 0); err == nil {
				f.emit(f.ev+":pid", pid)
				return
			}
		}
	}
	if !adb.IsTransientStreamEnd(reason) {
		f.fail(reason)
		return
	}
	for _, delay := range reconnectDelays {
		select {
		case <-ctx.Done():
			return
		case <-time.After(delay):
		}
		// A package-filtered feed must re-resolve the pid: if the drop happened
		// because the app died, the old pid is gone and reattaching to it would
		// produce a stream that never emits. pollProcs picks it up from here.
		next := pid
		if f.pkg != "" {
			next = f.pidForPackage(ctx, f.pkg)
			if next == 0 {
				continue
			}
		}
		// `-T 1` rather than the usual backfill: the ring already holds
		// everything from before the drop, and re-dumping the tail would
		// duplicate it on screen.
		if err := f.attach(ctx, next, 1); err != nil {
			continue
		}
		f.emit(f.ev, []adb.LogEntry{{
			Level: "I", Tag: "adbq",
			Msg: "log stream reconnected",
		}})
		return
	}
	f.fail(reason)
}

// fail marks the feed unrecoverable and says why, in terms that name the next
// step rather than quoting adb at the user.
func (f *logcatFeed) fail(reason string) {
	f.dead.Store(true)
	msg := "log stream stopped and could not be reconnected"
	if reason != "" {
		msg += " (" + reason + ")"
	}
	msg += " — reopen this screen to try again"
	f.emit(f.ev, []adb.LogEntry{{Level: "E", Tag: "adbq", Msg: msg}})
}

// Alive reports whether the feed can still deliver lines.
func (f *logcatFeed) Alive() bool { return !f.dead.Load() }

// batch coalesces entries into arrays and emits one event per flush.
func (f *logcatFeed) batch(ctx context.Context) {
	defer close(f.done)
	t := time.NewTicker(flushEvery)
	defer t.Stop()
	buf := make([]adb.LogEntry, 0, maxBatch)
	flush := func() {
		if len(buf) == 0 {
			return
		}
		f.send(buf)
		buf = make([]adb.LogEntry, 0, maxBatch)
	}
	for {
		select {
		case <-ctx.Done():
			// Deliberately no final flush: a cancelled feed is one the UI has
			// already replaced, and emitting its leftovers would drop lines from
			// the previous filter into the freshly cleared new view.
			return
		case <-f.clear:
			// Everything in flight predates the user's Clear.
			buf = buf[:0]
			for {
				select {
				case <-f.lines:
					continue
				default:
				}
				break
			}
		case <-t.C:
			flush()
			if n := f.dropped.Swap(0); n > 0 {
				// Say so rather than leaving an unexplained gap in the log.
				f.send([]adb.LogEntry{{
					Level: "W", Tag: "adbq",
					Msg: fmt.Sprintf("dropped %d line(s): the UI could not keep up with the device", n),
				}})
			}
		case e := <-f.lines:
			if !f.classify(&e) {
				continue
			}
			buf = append(buf, e)
			if len(buf) >= maxBatch {
				flush()
			}
		}
	}
}

// Clear discards everything buffered between the device and the UI, so a user
// who hits Clear does not watch pre-Clear lines reappear a moment later.
func (f *logcatFeed) Clear() {
	select {
	case f.clear <- struct{}{}:
	default: // a clear is already queued; one is enough
	}
}

// classify annotates an entry with its owning process and reports whether the
// UI should see it at all.
func (f *logcatFeed) classify(e *adb.LogEntry) bool {
	f.mu.Lock()
	own, known := f.procs[e.PID]
	hostPID := f.hostFilterPID
	if known {
		e.Proc = own.Name
		e.App = own.IsApp()
	} else if !f.nudged[e.PID] {
		// First time we see this pid. Ask for one refresh and remember that we
		// did: most unresolvable pids belong to processes that already exited,
		// and re-asking for each of their lines would turn a chatty device into
		// a stream of `ps` invocations.
		f.nudged[e.PID] = true
		f.requestRefresh()
	}
	f.mu.Unlock()

	// On pre-API-24 devices where logcat lacks --pid, filter host-side against
	// the resolved PID and package process name (including :service sub-procs).
	if hostPID > 0 {
		if e.PID == hostPID {
			return true
		}
		if known && f.pkg != "" && (own.Name == f.pkg || strings.HasPrefix(own.Name, f.pkg+":")) {
			return true
		}
		return false
	}

	// A package filter is enforced by adb itself via --pid, so every line here
	// already belongs to the chosen app. Applying the OS filter on top of it
	// would blank the pane for any platform-signed app (shared system uid),
	// which is precisely the kind of app people filter for.
	if f.pkg != "" || f.sys.Load() {
		return true
	}
	// An unattributed line is usually a process that started since the last
	// snapshot — very often the app the user just launched. Show it: hiding
	// what we cannot attribute would swallow exactly the startup logs people
	// come here to read.
	if !known {
		return true
	}
	return own.IsApp()
}

func (f *logcatFeed) requestRefresh() {
	select {
	case f.nudge <- struct{}{}:
	default: // a refresh is already queued
	}
}

// pollProcs keeps the pid→owner table fresh and, when a package filter is
// active, re-points the adb stream at the app's new pid after a restart.
func (f *logcatFeed) pollProcs(ctx context.Context) {
	t := time.NewTicker(procRefreshEvery)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		case <-f.nudge:
			// Rate-limit out-of-band refreshes; the ticker covers the rest.
			f.mu.Lock()
			tooSoon := time.Since(f.lastPoll) < procNudgeGap
			f.mu.Unlock()
			if tooSoon {
				continue
			}
		}
		// A feed whose adb stream died will never speak again; keep shelling
		// into the device every few seconds and an unplugged phone would be
		// polled for the rest of the session.
		if f.dead.Load() {
			return
		}
		// Avoid spawning `ps` every few seconds while the Logcat screen is not
		// visible and no package filter is waiting to attach.
		if f.quiet.Load() && f.pkg == "" {
			continue
		}
		f.refreshProcs(ctx)
		if f.pkg != "" {
			f.followPackage(ctx)
		}
	}
}

func (f *logcatFeed) refreshProcs(ctx context.Context) {
	tbl, err := f.app.client.ProcTable(f.probeCtx(ctx), f.serial)
	// Stamp the attempt before deciding whether it was useful. Stamping only
	// successes would leave lastPoll at its zero value on a device whose `ps`
	// always fails, defeating the nudge throttle and spinning up adb processes
	// as fast as the log arrives.
	f.mu.Lock()
	f.lastPoll = time.Now()
	if err == nil && len(tbl) > 0 {
		f.procs = tbl
		// Pids can be asked about again now that the picture changed.
		f.nudged = map[int]bool{}
	}
	f.mu.Unlock()
}

// probeCtx bounds a device round-trip. adb inherits the app context, which
// never expires, so a wedged device would otherwise hang a refresh forever —
// and with it every StartLogcat queued behind lcMu.
func (f *logcatFeed) probeCtx(ctx context.Context) context.Context {
	c, cancel := context.WithTimeout(ctx, probeTimeout)
	// The caller returns long before the deadline in the normal case; the
	// cancel is only here so the timer is released.
	go func() {
		<-c.Done()
		cancel()
	}()
	return c
}

// pidForPackage resolves a package to its main pid from the current snapshot,
// falling back to the device's own lookup when the table has not caught up.
func (f *logcatFeed) pidForPackage(ctx context.Context, pkg string) int {
	f.mu.Lock()
	for pid, own := range f.procs {
		if own.Name == pkg {
			f.mu.Unlock()
			return pid
		}
	}
	f.mu.Unlock()
	pid, err := f.app.client.PidOf(f.probeCtx(ctx), f.serial, pkg)
	if err != nil {
		return 0
	}
	return pid
}

// followPackage points the adb stream at the filtered app's pid whenever it
// changes, so the UI keeps streaming across an app restart — and starts
// streaming at all for an app that was not running when the feed was created.
func (f *logcatFeed) followPackage(ctx context.Context) {
	pid := f.pidForPackage(ctx, f.pkg)
	f.mu.Lock()
	unchanged := pid == 0 || pid == f.lastPID
	f.mu.Unlock()
	if unchanged {
		return
	}
	// `-T 1` rather than no tail at all: an untailed logcat dumps the pid's
	// whole ring buffer, and after pid reuse that means a recycled process's
	// history spliced into the middle of the stream.
	if err := f.attach(ctx, pid, 1); err != nil {
		return
	}
	f.emit(f.ev+":pid", pid)
}
