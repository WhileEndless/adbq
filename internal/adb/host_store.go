package adb

import (
	"encoding/json"
	"os"
	"path/filepath"
	"sync"
)

// HostSettings are the user's host-machine overrides and preferences persisted
// to ~/.adbq/host.json. Every field is optional so deleting host.json or
// upgrading from an older version cleanly falls back to defaults.
type HostSettings struct {
	// SDKRoot overrides Android SDK discovery (ANDROID_HOME et al).
	SDKRoot string `json:"sdkRoot,omitempty"`
	// ADBPath overrides the adb binary Client.Binary() would resolve.
	ADBPath string `json:"adbPath,omitempty"`
	// AVDHome overrides where .avd directories are looked for (ANDROID_AVD_HOME).
	AVDHome string `json:"avdHome,omitempty"`
	// JadxPath points at a jadx installation the user manages themselves —
	// their own build, a distro package, or one they updated by hand. It wins
	// over the copy adbq downloads.
	JadxPath string `json:"jadxPath,omitempty"`
	// JavaPath names the Java runtime to launch host-side Java tools with, for
	// the case where none of the usual locations has one.
	JavaPath string `json:"javaPath,omitempty"`
	// ScreenshotDir overrides where TakeScreenshot writes PNG files.
	ScreenshotDir string `json:"screenshotDir,omitempty"`

	// Software update preferences (pointer booleans distinguish unset from false).
	CheckUpdates       *bool  `json:"checkUpdates,omitempty"`
	IncludePrereleases *bool  `json:"includePrereleases,omitempty"`
	SkippedVersion     string `json:"skippedVersion,omitempty"`

	// Appearance & workflow preferences.
	ThemeMode               string `json:"themeMode,omitempty"` // system | light | dark
	AccentColor             string `json:"accentColor,omitempty"`
	UITextSize              string `json:"uiTextSize,omitempty"` // compact | default | comfortable
	MonoFontSize            int    `json:"monoFontSize,omitempty"`
	SidebarCompact          *bool  `json:"sidebarCompact,omitempty"`
	SidebarShowCounts       *bool  `json:"sidebarShowCounts,omitempty"`
	AutoPromptProfile       *bool  `json:"autoPromptProfile,omitempty"`
	LogcatDefaultShowSystem *bool  `json:"logcatDefaultShowSystem,omitempty"`
	LogcatDefaultCollapse   *bool  `json:"logcatDefaultCollapse,omitempty"`
	LogcatMaxLines          int    `json:"logcatMaxLines,omitempty"`
}

// AppPreferences is the resolved, non-pointer preference view exchanged with
// the frontend so the UI never has to duplicate default logic.
type AppPreferences struct {
	CheckUpdates            bool   `json:"checkUpdates"`
	IncludePrereleases      bool   `json:"includePrereleases"`
	SkippedVersion          string `json:"skippedVersion"`
	ThemeMode               string `json:"themeMode"`
	AccentColor             string `json:"accentColor"`
	UITextSize              string `json:"uiTextSize"`
	MonoFontSize            int    `json:"monoFontSize"`
	SidebarCompact          bool   `json:"sidebarCompact"`
	SidebarShowCounts       bool   `json:"sidebarShowCounts"`
	AutoPromptProfile       bool   `json:"autoPromptProfile"`
	LogcatDefaultShowSystem bool   `json:"logcatDefaultShowSystem"`
	LogcatDefaultCollapse   bool   `json:"logcatDefaultCollapse"`
	LogcatMaxLines          int    `json:"logcatMaxLines"`
	ScreenshotDir           string `json:"screenshotDir"`
}

// DefaultAppPreferences returns canonical defaults. defaultPrereleases controls
// whether beta releases are checked by default (true when running a beta build).
func DefaultAppPreferences(defaultPrereleases bool) AppPreferences {
	return AppPreferences{
		CheckUpdates:            true,
		IncludePrereleases:      defaultPrereleases,
		ThemeMode:               "system",
		AccentColor:             "#a07cf7",
		UITextSize:              "default",
		MonoFontSize:            12,
		SidebarCompact:          false,
		SidebarShowCounts:       true,
		AutoPromptProfile:       true,
		LogcatDefaultShowSystem: false,
		LogcatDefaultCollapse:   true,
		LogcatMaxLines:          5000,
	}
}

func boolOr(p *bool, fallback bool) bool {
	if p == nil {
		return fallback
	}
	return *p
}

func prefBoolPtr(v bool) *bool { return &v }

func isHexColor(s string) bool {
	if len(s) != 4 && len(s) != 7 {
		return false
	}
	if s[0] != '#' {
		return false
	}
	for i := 1; i < len(s); i++ {
		c := s[i]
		if !((c >= '0' && c <= '9') || (c >= 'a' && c <= 'f') || (c >= 'A' && c <= 'F')) {
			return false
		}
	}
	return true
}

// NormalizeAppPreferences clamps out-of-range fields to valid values.
func NormalizeAppPreferences(p AppPreferences, defaultPrereleases bool) AppPreferences {
	def := DefaultAppPreferences(defaultPrereleases)
	switch p.ThemeMode {
	case "light", "dark", "system":
	default:
		p.ThemeMode = def.ThemeMode
	}
	if !isHexColor(p.AccentColor) {
		p.AccentColor = def.AccentColor
	}
	switch p.UITextSize {
	case "compact", "default", "comfortable":
	default:
		p.UITextSize = def.UITextSize
	}
	if p.MonoFontSize == 0 {
		p.MonoFontSize = def.MonoFontSize
	} else if p.MonoFontSize < 10 {
		p.MonoFontSize = 10
	} else if p.MonoFontSize > 16 {
		p.MonoFontSize = 16
	}
	switch p.LogcatMaxLines {
	case 2000, 5000, 10000, 20000:
	default:
		p.LogcatMaxLines = def.LogcatMaxLines
	}
	return p
}

// Preferences resolves HostSettings into concrete AppPreferences with defaults.
func (s *HostStore) Preferences(defaultPrereleases bool) AppPreferences {
	hs := s.Get()
	def := DefaultAppPreferences(defaultPrereleases)
	p := AppPreferences{
		CheckUpdates:            boolOr(hs.CheckUpdates, def.CheckUpdates),
		IncludePrereleases:      boolOr(hs.IncludePrereleases, def.IncludePrereleases),
		SkippedVersion:          hs.SkippedVersion,
		ThemeMode:               hs.ThemeMode,
		AccentColor:             hs.AccentColor,
		UITextSize:              hs.UITextSize,
		MonoFontSize:            hs.MonoFontSize,
		SidebarCompact:          boolOr(hs.SidebarCompact, def.SidebarCompact),
		SidebarShowCounts:       boolOr(hs.SidebarShowCounts, def.SidebarShowCounts),
		AutoPromptProfile:       boolOr(hs.AutoPromptProfile, def.AutoPromptProfile),
		LogcatDefaultShowSystem: boolOr(hs.LogcatDefaultShowSystem, def.LogcatDefaultShowSystem),
		LogcatDefaultCollapse:   boolOr(hs.LogcatDefaultCollapse, def.LogcatDefaultCollapse),
		LogcatMaxLines:          hs.LogcatMaxLines,
		ScreenshotDir:           hs.ScreenshotDir,
	}
	return NormalizeAppPreferences(p, defaultPrereleases)
}

// SavePreferences writes AppPreferences back into HostSettings while preserving
// host tool path overrides (SDKRoot, ADBPath, AVDHome, JadxPath, JavaPath).
func (s *HostStore) SavePreferences(p AppPreferences, defaultPrereleases bool) (AppPreferences, error) {
	p = NormalizeAppPreferences(p, defaultPrereleases)
	s.mu.Lock()
	hs := s.settings
	hs.CheckUpdates = prefBoolPtr(p.CheckUpdates)
	hs.IncludePrereleases = prefBoolPtr(p.IncludePrereleases)
	hs.SkippedVersion = p.SkippedVersion
	hs.ThemeMode = p.ThemeMode
	hs.AccentColor = p.AccentColor
	hs.UITextSize = p.UITextSize
	hs.MonoFontSize = p.MonoFontSize
	hs.SidebarCompact = prefBoolPtr(p.SidebarCompact)
	hs.SidebarShowCounts = prefBoolPtr(p.SidebarShowCounts)
	hs.AutoPromptProfile = prefBoolPtr(p.AutoPromptProfile)
	hs.LogcatDefaultShowSystem = prefBoolPtr(p.LogcatDefaultShowSystem)
	hs.LogcatDefaultCollapse = prefBoolPtr(p.LogcatDefaultCollapse)
	hs.LogcatMaxLines = p.LogcatMaxLines
	hs.ScreenshotDir = p.ScreenshotDir
	s.settings = hs
	path := s.path
	snapshot := s.settings
	s.mu.Unlock()
	if path == "" {
		return p, nil
	}
	return p, atomicWriteJSON(path, snapshot)
}

// HostStore persists HostSettings to ~/.adbq/host.json.
//
// Like ProfileStore, it never returns nil and degrades to an in-memory store
// when the config directory can't be resolved — a missing home directory should
// cost the user their preferences, not the whole app.
type HostStore struct {
	mu       sync.RWMutex
	path     string // "" → in-memory only
	settings HostSettings
}

func NewHostStore() *HostStore {
	dir, err := configDir()
	if err != nil {
		return &HostStore{}
	}
	return NewHostStoreAt(filepath.Join(dir, "host.json"))
}

// NewHostStoreAt opens a HostStore backed by an explicit file path.
func NewHostStoreAt(path string) *HostStore {
	s := &HostStore{path: path}
	if path != "" {
		s.load()
	}
	return s
}

func (s *HostStore) load() {
	b, err := os.ReadFile(s.path)
	if err != nil {
		return // absent or unreadable → defaults
	}
	var hs HostSettings
	if err := json.Unmarshal(b, &hs); err != nil {
		return // corrupt file → defaults, and the next Set() rewrites it
	}
	s.settings = hs
}

// Get returns a copy of the current settings.
func (s *HostStore) Get() HostSettings {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.settings
}

// Set replaces the settings and persists them.
func (s *HostStore) Set(hs HostSettings) error {
	s.mu.Lock()
	s.settings = hs
	path := s.path
	snapshot := s.settings
	s.mu.Unlock()
	if path == "" {
		return nil
	}
	return atomicWriteJSON(path, snapshot)
}
