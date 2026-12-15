package adb

import (
	"path/filepath"
	"testing"
)

func TestHostStorePreferencesRoundTripAndToolPreservation(t *testing.T) {
	dir := t.TempDir()
	store := NewHostStoreAt(filepath.Join(dir, "host.json"))

	// Configure host tool paths first.
	if err := store.Set(HostSettings{
		SDKRoot:  "/opt/android-sdk",
		ADBPath:  "/opt/android-sdk/platform-tools/adb",
		JadxPath: "/opt/jadx/bin/jadx",
		JavaPath: "/opt/jdk/bin/java",
	}); err != nil {
		t.Fatalf("Set initial host settings: %v", err)
	}

	// Default preferences reflect sensible defaults.
	def := store.Preferences(true)
	if !def.CheckUpdates || !def.IncludePrereleases || !def.AutoPromptProfile || !def.SidebarShowCounts {
		t.Fatalf("unexpected defaults: %+v", def)
	}
	if def.ThemeMode != "system" || def.UITextSize != "default" || def.MonoFontSize != 12 || def.LogcatMaxLines != 5000 {
		t.Fatalf("unexpected visual/logcat defaults: %+v", def)
	}

	// Save explicit false booleans and custom values; verify round-trip and tool path preservation.
	want := AppPreferences{
		CheckUpdates:            false,
		IncludePrereleases:      false,
		SkippedVersion:          "v0.9.0",
		ThemeMode:               "dark",
		AccentColor:             "#4cc9e0",
		UITextSize:              "compact",
		MonoFontSize:            14,
		SidebarCompact:          true,
		SidebarShowCounts:       false,
		AutoPromptProfile:       false,
		LogcatDefaultShowSystem: true,
		LogcatDefaultCollapse:   false,
		LogcatMaxLines:          10000,
		ScreenshotDir:           "/tmp/screens",
	}
	saved, err := store.SavePreferences(want, true)
	if err != nil {
		t.Fatalf("SavePreferences: %v", err)
	}
	if saved != want {
		t.Fatalf("saved mismatch:\ngot:  %+v\nwant: %+v", saved, want)
	}

	// Reload from disk with a fresh store instance.
	reloaded := NewHostStoreAt(filepath.Join(dir, "host.json"))
	got := reloaded.Preferences(true)
	if got != want {
		t.Fatalf("reloaded prefs mismatch:\ngot:  %+v\nwant: %+v", got, want)
	}
	hs := reloaded.Get()
	if hs.SDKRoot != "/opt/android-sdk" || hs.ADBPath != "/opt/android-sdk/platform-tools/adb" ||
		hs.JadxPath != "/opt/jadx/bin/jadx" || hs.JavaPath != "/opt/jdk/bin/java" {
		t.Fatalf("SavePreferences clobbered host tool paths: %+v", hs)
	}
}

func TestNormalizeAppPreferencesClampsInvalidValues(t *testing.T) {
	got := NormalizeAppPreferences(AppPreferences{
		ThemeMode:      "neon",
		AccentColor:    "javascript:alert(1)",
		UITextSize:     "huge",
		MonoFontSize:   99,
		LogcatMaxLines: 1234,
	}, false)
	if got.ThemeMode != "system" {
		t.Fatalf("ThemeMode = %q, want system", got.ThemeMode)
	}
	if got.AccentColor != "#a07cf7" {
		t.Fatalf("AccentColor = %q, want default", got.AccentColor)
	}
	if got.UITextSize != "default" {
		t.Fatalf("UITextSize = %q, want default", got.UITextSize)
	}
	if got.MonoFontSize != 16 {
		t.Fatalf("MonoFontSize = %d, want clamped 16", got.MonoFontSize)
	}
	if got.LogcatMaxLines != 5000 {
		t.Fatalf("LogcatMaxLines = %d, want 5000", got.LogcatMaxLines)
	}
}

func TestFirstInetAddrAcrossAndroidFormats(t *testing.T) {
	cases := []struct {
		name string
		out  string
		skip bool
		want string
	}{
		{
			name: "modern iproute2",
			out:  "2: wlan0: <BROADCAST,UP>\n    inet 198.51.100.42/24 brd 198.51.100.255 scope global wlan0\n",
			skip: true,
			want: "198.51.100.42",
		},
		{
			name: "toybox/busybox ifconfig",
			out:  "wlan0     Link encap:Ethernet\n          inet addr:198.51.100.18  Bcast:198.51.100.255  Mask:255.255.255.0\n",
			skip: true,
			want: "198.51.100.18",
		},
		{
			name: "legacy Android toolbox ifconfig",
			out:  "wlan0: ip 192.0.2.77 mask 255.255.255.0 flags [up broadcast running multicast]\n",
			skip: true,
			want: "192.0.2.77",
		},
		{
			name: "skips loopback and 0.0.0.0",
			out:  "    inet 127.0.0.1/8 scope host lo\n    inet 0.0.0.0/0\n    inet 203.0.113.9/24 scope global eth0\n",
			skip: true,
			want: "203.0.113.9",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := firstInetAddr(tc.out, tc.skip); got != tc.want {
				t.Fatalf("firstInetAddr() = %q, want %q", got, tc.want)
			}
		})
	}
}
