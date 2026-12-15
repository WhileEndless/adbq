package main

import (
	"context"
	"fmt"
	"strings"
	"time"

	"adbq/internal/adb"
	"adbq/internal/updater"
	"adbq/internal/version"

	"github.com/wailsapp/wails/v2/pkg/runtime"
)

const (
	updateStateEvent   = "update:state"
	updateLaunchDelay  = 5 * time.Second
	updateCheckEvery   = 24 * time.Hour
	updateCheckTimeout = 15 * time.Second
)

// ─── Preferences & host tool bindings ───────────────────────────────────────

// GetAppPreferences returns the resolved user preferences with defaults applied.
func (a *App) GetAppPreferences() adb.AppPreferences {
	return a.host.Preferences(updater.IsPrerelease(version.Version))
}

// SaveAppPreferences validates and persists user preferences.
func (a *App) SaveAppPreferences(p adb.AppPreferences) (adb.AppPreferences, error) {
	saved, err := a.host.SavePreferences(p, updater.IsPrerelease(version.Version))
	if err != nil {
		return saved, err
	}
	a.syncSkippedVersion(saved.SkippedVersion)
	return saved, nil
}

// ResetAppPreferences restores visual, update, and workflow preferences to
// defaults while preserving host tool paths (SDK, adb, jadx, Java).
func (a *App) ResetAppPreferences() (adb.AppPreferences, error) {
	def := adb.DefaultAppPreferences(updater.IsPrerelease(version.Version))
	return a.SaveAppPreferences(def)
}

// PickScreenshotDir opens a folder picker for default screenshot output.
func (a *App) PickScreenshotDir() (string, error) {
	return runtime.OpenDirectoryDialog(a.ctx, runtime.OpenDialogOptions{
		Title: "Select default screenshot folder",
	})
}

// PickADBPath opens a file picker for a custom adb binary.
func (a *App) PickADBPath() (string, error) {
	return runtime.OpenFileDialog(a.ctx, runtime.OpenDialogOptions{
		Title: "Select adb executable",
	})
}

// SetADBPath overrides the adb binary path (empty restores auto-detection).
func (a *App) SetADBPath(path string) (string, error) {
	defer a.touch("", adb.DomSDK)
	path = strings.TrimSpace(path)
	hs := a.host.Get()
	hs.ADBPath = path
	if err := a.host.Set(hs); err != nil {
		return "", err
	}
	a.client.SetBinary(path)
	return a.client.Binary()
}

// ─── Software updates ───────────────────────────────────────────────────────

func (a *App) initUpdater() {
	a.updMu.Lock()
	defer a.updMu.Unlock()
	if a.updChecker == nil {
		a.updChecker = updater.NewChecker(version.Version)
	}
	a.updState = updater.State{
		Status:         "idle",
		CurrentVersion: version.Version,
		SkippedVersion: a.GetAppPreferences().SkippedVersion,
	}
}

func (a *App) startUpdateLoop(ctx context.Context) {
	a.initUpdater()
	go func() {
		timer := time.NewTimer(updateLaunchDelay)
		defer timer.Stop()
		select {
		case <-ctx.Done():
			return
		case <-timer.C:
		}
		if a.GetAppPreferences().CheckUpdates {
			_, _ = a.CheckForUpdates(false)
		}
		ticker := time.NewTicker(updateCheckEvery)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				if a.GetAppPreferences().CheckUpdates {
					_, _ = a.CheckForUpdates(false)
				}
			}
		}
	}()
}

// GetUpdateState returns the latest known update status without making a
// network request.
func (a *App) GetUpdateState() updater.State {
	a.updMu.Lock()
	defer a.updMu.Unlock()
	if a.updState.Status == "" {
		return updater.State{
			Status:         "idle",
			CurrentVersion: version.Version,
			SkippedVersion: a.GetAppPreferences().SkippedVersion,
		}
	}
	return a.updState
}

// CheckForUpdates queries GitHub Releases for a newer adbq release. When manual
// is false and automatic checks are disabled, no network call is made.
func (a *App) CheckForUpdates(manual bool) (updater.State, error) {
	prefs := a.GetAppPreferences()
	if !manual && !prefs.CheckUpdates {
		return a.GetUpdateState(), nil
	}

	a.updMu.Lock()
	if a.updChecker == nil {
		a.updChecker = updater.NewChecker(version.Version)
	}
	if a.updState.Status == "checking" {
		st := a.updState
		a.updMu.Unlock()
		return st, nil
	}
	checker := a.updChecker
	a.updState.Status = "checking"
	a.updState.CurrentVersion = version.Version
	a.updState.SkippedVersion = prefs.SkippedVersion
	a.updState.Error = ""
	checking := a.updState
	a.updMu.Unlock()
	a.emitUpdateState(checking)

	baseCtx := a.ctx
	if baseCtx == nil {
		baseCtx = context.Background()
	}
	ctx, cancel := context.WithTimeout(baseCtx, updateCheckTimeout)
	defer cancel()

	rel, err := checker.Check(ctx, prefs.IncludePrereleases)
	now := time.Now().UTC().Format(time.RFC3339)

	a.updMu.Lock()
	a.updState.CheckedAt = now
	a.updState.SkippedVersion = a.GetAppPreferences().SkippedVersion
	if err != nil {
		a.updState.Status = "error"
		a.updState.Error = err.Error()
	} else if rel != nil {
		a.updState.Status = "available"
		a.updState.Latest = rel
		a.updState.Error = ""
	} else {
		a.updState.Status = "up-to-date"
		a.updState.Latest = nil
		a.updState.Error = ""
	}
	st := a.updState
	a.updMu.Unlock()

	a.emitUpdateState(st)
	return st, err
}

// SkipUpdateVersion records a tag the user chose to ignore so badges stay quiet
// until a newer version ships. Passing "" clears the skip.
func (a *App) SkipUpdateVersion(tag string) (updater.State, error) {
	prefs := a.GetAppPreferences()
	prefs.SkippedVersion = strings.TrimSpace(tag)
	if _, err := a.SaveAppPreferences(prefs); err != nil {
		return a.GetUpdateState(), err
	}
	return a.GetUpdateState(), nil
}

func (a *App) syncSkippedVersion(tag string) {
	a.updMu.Lock()
	a.updState.SkippedVersion = tag
	st := a.updState
	a.updMu.Unlock()
	if st.Status != "" {
		a.emitUpdateState(st)
	}
}

func (a *App) emitUpdateState(st updater.State) {
	if a.ctx != nil {
		runtime.EventsEmit(a.ctx, updateStateEvent, st)
	}
}

// OpenExternalURL opens a verified GitHub URL belonging to adbq in the system
// browser. Untrusted hosts and non-HTTPS schemes are rejected.
func (a *App) OpenExternalURL(rawURL string) error {
	if !updater.IsTrustedPageURL(rawURL) {
		return fmt.Errorf("refusing to open untrusted URL: %s", rawURL)
	}
	if a.ctx != nil {
		runtime.BrowserOpenURL(a.ctx, rawURL)
	}
	return nil
}

// availableUpdate returns the newest un-skipped release, or nil. Pure in-memory
// read safe for the macOS menu bar snapshot.
func (a *App) availableUpdate() *updater.Release {
	st := a.GetUpdateState()
	if st.Status != "available" || st.Latest == nil {
		return nil
	}
	if st.SkippedVersion != "" && st.SkippedVersion == st.Latest.Tag {
		return nil
	}
	cp := *st.Latest
	return &cp
}
