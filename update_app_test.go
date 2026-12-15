package main

import (
	"path/filepath"
	"testing"

	"adbq/internal/adb"
	"adbq/internal/updater"
)

func newTestAppForUpdates(t *testing.T) *App {
	t.Helper()
	dir := t.TempDir()
	return &App{
		client: adb.NewClient(),
		host:   adb.NewHostStoreAt(filepath.Join(dir, "host.json")),
	}
}

func TestCheckForUpdatesRespectsDisableSetting(t *testing.T) {
	a := newTestAppForUpdates(t)
	prefs := a.GetAppPreferences()
	prefs.CheckUpdates = false
	if _, err := a.SaveAppPreferences(prefs); err != nil {
		t.Fatalf("SaveAppPreferences: %v", err)
	}

	// Automatic check must do nothing and return idle without touching the network.
	st, err := a.CheckForUpdates(false)
	if err != nil {
		t.Fatalf("CheckForUpdates(false) returned unexpected error: %v", err)
	}
	if st.Status != "idle" {
		t.Fatalf("CheckForUpdates(false) status = %q, want idle", st.Status)
	}
}

func TestSkipUpdateVersionAndAvailableUpdate(t *testing.T) {
	a := newTestAppForUpdates(t)
	a.updMu.Lock()
	a.updState = updater.State{
		Status:         "available",
		CurrentVersion: "v0.4.1-beta",
		Latest: &updater.Release{
			Tag:     "v0.5.0",
			PageURL: "https://github.com/WhileEndless/adbq/releases/tag/v0.5.0",
		},
	}
	a.updMu.Unlock()

	if rel := a.availableUpdate(); rel == nil || rel.Tag != "v0.5.0" {
		t.Fatalf("expected availableUpdate v0.5.0, got %+v", rel)
	}

	st, err := a.SkipUpdateVersion("v0.5.0")
	if err != nil {
		t.Fatalf("SkipUpdateVersion: %v", err)
	}
	if st.SkippedVersion != "v0.5.0" {
		t.Fatalf("SkippedVersion = %q, want v0.5.0", st.SkippedVersion)
	}
	if rel := a.availableUpdate(); rel != nil {
		t.Fatalf("skipped release should not appear in availableUpdate, got %+v", rel)
	}

	if _, err := a.SkipUpdateVersion(""); err != nil {
		t.Fatalf("unskip: %v", err)
	}
	if rel := a.availableUpdate(); rel == nil || rel.Tag != "v0.5.0" {
		t.Fatalf("unskipped release should reappear, got %+v", rel)
	}
}

func TestResetAppPreferencesPreservesToolPaths(t *testing.T) {
	a := newTestAppForUpdates(t)
	if err := a.host.Set(adb.HostSettings{
		SDKRoot: "/opt/android-sdk",
		ADBPath: "/opt/android-sdk/platform-tools/adb",
	}); err != nil {
		t.Fatalf("seed host settings: %v", err)
	}
	prefs := a.GetAppPreferences()
	prefs.ThemeMode = "dark"
	prefs.CheckUpdates = false
	if _, err := a.SaveAppPreferences(prefs); err != nil {
		t.Fatalf("SaveAppPreferences: %v", err)
	}

	reset, err := a.ResetAppPreferences()
	if err != nil {
		t.Fatalf("ResetAppPreferences: %v", err)
	}
	if reset.ThemeMode != "system" || !reset.CheckUpdates {
		t.Fatalf("preferences did not reset: %+v", reset)
	}
	hs := a.host.Get()
	if hs.SDKRoot != "/opt/android-sdk" || hs.ADBPath != "/opt/android-sdk/platform-tools/adb" {
		t.Fatalf("ResetAppPreferences wiped tool paths: %+v", hs)
	}
}

func TestOpenExternalURLRejectsUntrustedHosts(t *testing.T) {
	a := newTestAppForUpdates(t)
	if err := a.OpenExternalURL("https://example.com/evil"); err == nil {
		t.Fatal("expected error for untrusted host")
	}
	if err := a.OpenExternalURL("http://github.com/WhileEndless/adbq"); err == nil {
		t.Fatal("expected error for non-HTTPS URL")
	}
	if err := a.OpenExternalURL("https://github.com/WhileEndless/adbq/releases"); err != nil {
		t.Fatalf("trusted URL rejected: %v", err)
	}
}
