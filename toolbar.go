package main

import (
	"context"
	"fmt"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"

	"adbq/internal/adb"
	"adbq/internal/menubar"
	"adbq/internal/updater"

	"github.com/wailsapp/wails/v2/pkg/runtime"
)

const recentAppLimit = 10

const (
	defaultToolbarProxyPort = 8080
	defaultToolbarTCPPort   = 5555
	defaultToolbarRecordSec = 180
)

// Frida history is persisted on disk. Only Android package identifiers may
// become arguments to the existing package lifecycle shell commands.
var toolbarPackage = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9_]*(\.[A-Za-z][A-Za-z0-9_]*)*$`)

type toolbarTarget struct {
	device  adb.Device
	history adb.FridaHistoryEntry
	scope   string
}

type toolbarPreview struct {
	title    string
	summary  string
	commands []string
}

type toolbarOutcome struct {
	detail   string
	commands []string
	openPath string
}

type toolbarAVD struct {
	Name    string
	Running bool
	Serial  string
}

type toolbarAction struct {
	title         string
	icon          string
	scope         string
	hostOnly      bool
	autoNotify    bool
	visible       func(adb.FridaHistoryEntry) bool
	preview       func(context.Context, toolbarTarget) (toolbarPreview, error)
	confirm       bool
	confirmTitle  string
	confirmBody   string
	confirmAction string
	destructive   bool
	timeout       time.Duration
	run           func(context.Context, toolbarTarget) (toolbarOutcome, error)
}

type toolbarResult struct {
	title    string
	icon     string
	target   toolbarTarget
	detail   string
	commands []string
	openPath string
}

type quickToolbar struct {
	ctx               context.Context
	devices           func() []adb.Device
	refreshDevices    func()
	copyText          func(string)
	revealPath        func(string)
	history           func() []adb.FridaHistoryEntry
	fridaSessions     func() []adb.FridaSessionInfo
	stopSession       func(string)
	fridaMenu         func(adb.Device, bool, []adb.FridaSessionInfo) []menubar.Item
	profiles          func() []adb.Profile
	boundProfile      func(adb.Device) string
	profileApply      func(adb.Profile) toolbarAction
	profileClear      func(adb.Device) toolbarAction
	profileCapture    func(adb.Device) toolbarAction
	autoPromptProfile func() bool
	windowHidden      func() bool
	onProfilePrompted func(deviceKey string)
	actions           []toolbarAction
	deviceActions     func(adb.Device) []toolbarAction
	deviceTools       func(adb.Device, bool) []menubar.Item
	listAVDs          func() []toolbarAVD
	avdActions        func(toolbarAVD) []toolbarAction
	confirm           func(menubar.Dialog) (bool, error)
	showResult        func(toolbarResult)
	showWindow        func()
	openScreen        func(string)
	openLogcat        func(serial, pkg string)
	updateInfo        func() *updater.Release
	openUpdates       func()
	quit              func()

	mu           sync.Mutex
	selected     string
	seenDevice   bool
	busy         map[[2]string]bool
	last         *toolbarResult
	avds         []toolbarAVD
	avdsLoaded   bool
	prevOnline   map[string]bool
	promptedKeys map[string]bool
}

func (a *App) mountToolbar(ctx context.Context, quit func()) func() {
	ctx, cancel := context.WithCancel(ctx)
	t := &quickToolbar{
		ctx:     ctx,
		devices: a.devices.Devices,
		refreshDevices: func() {
			if a.devices != nil {
				go a.devices.refresh(ctx)
			}
		},
		copyText: func(text string) {
			if text != "" {
				_ = runtime.ClipboardSetText(ctx, text)
			}
		},
		revealPath: func(path string) {
			if path != "" {
				_ = a.RevealPath(path)
			}
		},
		history:       a.toolbarFridaApps,
		fridaSessions: a.ListFridaSessions,
		stopSession:   a.StopFridaSession,
		profiles: func() []adb.Profile {
			if a.profiles == nil {
				return nil
			}
			return a.profiles.ListProfiles()
		},
		boundProfile: func(d adb.Device) string {
			if a.profiles == nil || d.ID == "" {
				return ""
			}
			rec, ok := a.profiles.GetDevice(adb.DeviceKey(&d))
			if !ok {
				return ""
			}
			return rec.BoundProfileID
		},
		actions:       a.toolbarActions(),
		deviceActions: a.toolbarDeviceActions,
		listAVDs: func() []toolbarAVD {
			if a.emu != nil {
				if list, err := a.emu.ListAVDs(ctx); err == nil {
					out := make([]toolbarAVD, 0, len(list))
					for _, avd := range list {
						out = append(out, toolbarAVD{
							Name:    avd.Name,
							Running: avd.State == adb.AVDRunning || avd.State == adb.AVDBooting || avd.State == adb.AVDOffline,
							Serial:  avd.Serial,
						})
					}
					return out
				}
			}
			if a.sdk == nil {
				return nil
			}
			names, err := adb.ListAVDNames(a.sdk.Info().AVDHome)
			if err != nil {
				return nil
			}
			out := make([]toolbarAVD, 0, len(names))
			for _, n := range names {
				out = append(out, toolbarAVD{
					Name:    n,
					Running: a.emu != nil && a.emu.IsManaged(n),
				})
			}
			return out
		},
		confirm: func(dialog menubar.Dialog) (bool, error) {
			return menubar.ShowDialog(ctx, dialog)
		},
		showWindow: func() {
			a.setWindowHidden(false)
			if runtime.WindowIsMinimised(ctx) {
				runtime.WindowUnminimise(ctx)
			}
			runtime.Show(ctx)
			runtime.WindowShow(ctx)
		},
		autoPromptProfile: func() bool {
			return a.GetAppPreferences().AutoPromptProfile
		},
		windowHidden: func() bool {
			return a.windowHidden.Load()
		},
		onProfilePrompted: func(deviceKey string) {
			runtime.EventsEmit(ctx, "profiles:prompted", deviceKey)
		},
		updateInfo:   a.availableUpdate,
		quit:         quit,
		busy:         make(map[[2]string]bool),
		prevOnline:   make(map[string]bool),
		promptedKeys: make(map[string]bool),
	}
	t.openUpdates = func() {
		t.showWindow()
		runtime.EventsEmit(ctx, "ui:open-updates", nil)
	}
	t.openScreen = func(screen string) {
		t.showWindow()
		runtime.EventsEmit(ctx, "ui:navigate", map[string]string{"screen": screen})
	}
	t.openLogcat = func(serial, pkg string) {
		t.showWindow()
		runtime.EventsEmit(ctx, "ui:navigate", map[string]string{
			"screen": "logcat",
			"serial": serial,
			"pkg":    pkg,
		})
	}
	t.showResult = func(result toolbarResult) {
		showToolbarResult(ctx, result, t.revealPath)
	}
	t.profileApply = a.toolbarApplyProfileAction
	t.profileClear = a.toolbarClearProfileAction
	t.profileCapture = a.toolbarCaptureProfileAction
	t.fridaMenu = func(selected adb.Device, disabled bool, sessions []adb.FridaSessionInfo) []menubar.Item {
		return a.toolbarFridaMenu(t, selected, disabled, sessions)
	}
	t.deviceTools = func(selected adb.Device, disabled bool) []menubar.Item {
		return a.toolbarDeviceTools(t, selected, disabled)
	}
	t.avdActions = func(avd toolbarAVD) []toolbarAction {
		return a.toolbarAVDActions(t, avd)
	}
	if a.devices != nil {
		// Seed online devices already present at launch (visible window handles
		// those); future connects while the window is hidden trigger the native
		// profile confirmation popup.
		t.handleDevicesChanged(a.devices.Devices(), true)
		a.devices.SetOnChange(func(list []adb.Device, enriched bool) {
			if enriched && a.profiles != nil {
				for _, d := range list {
					if d.Online {
						_ = a.RegisterDevice(d)
					}
				}
			}
			t.handleDevicesChanged(list, enriched)
		})
	}
	go t.refreshAVDs()

	unmount := menubar.Mount(t.menu)
	return func() {
		if a.devices != nil {
			a.devices.SetOnChange(nil)
		}
		cancel()
		unmount()
	}
}

func (a *App) emitProfilesChanged() {
	if a.ctx != nil {
		runtime.EventsEmit(a.ctx, "profiles:changed", nil)
	}
}

func showToolbarResult(ctx context.Context, result toolbarResult, reveal func(string)) {
	var parts []string
	if pkg := result.target.history.Package; pkg != "" {
		parts = append(parts, pkg)
	}
	if result.target.device.ID != "" {
		parts = append(parts, "Device: "+toolbarDeviceName(result.target.device))
	}
	message := strings.Join(parts, "\n")
	if result.detail != "" {
		if message != "" {
			message += "\n\n"
		}
		message += result.detail
	}
	commands := strings.Join(result.commands, "\n")
	dialog := menubar.Dialog{Title: result.title, Dismiss: "Close"}
	if commands != "" {
		if message != "" {
			message += "\n\n"
		}
		message += "Commands\n" + commands
	}
	switch {
	case result.openPath != "" && reveal != nil:
		dialog.Action = "Reveal in Finder"
	case commands != "":
		dialog.Action = "Copy commands"
	}
	dialog.Message = message
	accepted, err := menubar.ShowDialog(ctx, dialog)
	if err != nil || !accepted {
		return
	}
	if result.openPath != "" && reveal != nil {
		reveal(result.openPath)
		return
	}
	if commands != "" {
		_ = runtime.ClipboardSetText(ctx, commands)
	}
}

func (a *App) toolbarDeviceActions(selected adb.Device) []toolbarAction {
	serial := selected.ID
	var out []toolbarAction
	if serial != "" && a.ScrcpyActive(serial) {
		out = append(out, toolbarAction{
			title: "Stop scrcpy", icon: "stop", scope: "scrcpy",
			run: func(_ context.Context, target toolbarTarget) (toolbarOutcome, error) {
				return toolbarOutcome{}, a.StopScrcpy(target.device.ID)
			},
		})
	} else {
		out = append(out, toolbarAction{
			title: "Start scrcpy", icon: "display", scope: "scrcpy",
			run: func(ctx context.Context, target toolbarTarget) (toolbarOutcome, error) {
				err := a.startScrcpy(ctx, target.device.ID)
				var cmds []string
				if command := a.ScrcpyCommand(target.device.ID); command != "" {
					cmds = []string{command}
				}
				return toolbarOutcome{commands: cmds}, err
			},
		})
	}
	out = append(out, toolbarAction{
		title: "Take screenshot", icon: "camera", scope: "screenshot", autoNotify: true,
		preview: func(ctx context.Context, target toolbarTarget) (toolbarPreview, error) {
			dc := a.client.DeviceCommandsFor(ctx, target.device.ID, defaultToolbarTCPPort, defaultToolbarRecordSec, "")
			return toolbarPreview{commands: dc.Screenshot}, nil
		},
		run: func(ctx context.Context, target toolbarTarget) (toolbarOutcome, error) {
			dc := a.client.DeviceCommandsFor(ctx, target.device.ID, defaultToolbarTCPPort, defaultToolbarRecordSec, "")
			path, err := a.client.Screenshot(ctx, target.device.ID, a.GetAppPreferences().ScreenshotDir)
			if err != nil {
				return toolbarOutcome{commands: dc.Screenshot}, err
			}
			return toolbarOutcome{detail: "Saved to " + path, commands: dc.Screenshot, openPath: path}, nil
		},
	})
	if serial != "" && a.RecordingActive(serial) {
		out = append(out, toolbarAction{
			title: "Stop screen record", icon: "stop.circle", scope: "record", autoNotify: true, timeout: 60 * time.Second,
			run: func(ctx context.Context, target toolbarTarget) (toolbarOutcome, error) {
				dc := a.client.DeviceCommandsFor(ctx, target.device.ID, defaultToolbarTCPPort, defaultToolbarRecordSec, "")
				path, err := a.StopScreenRecord(target.device.ID)
				if err != nil {
					return toolbarOutcome{commands: dc.ScreenRecord}, err
				}
				return toolbarOutcome{detail: "Saved to " + path, commands: dc.ScreenRecord, openPath: path}, nil
			},
		})
	} else {
		out = append(out, toolbarAction{
			title: "Start screen record", icon: "record.circle", scope: "record",
			run: func(ctx context.Context, target toolbarTarget) (toolbarOutcome, error) {
				dc := a.client.DeviceCommandsFor(ctx, target.device.ID, defaultToolbarTCPPort, defaultToolbarRecordSec, "")
				if _, err := a.StartScreenRecord(target.device.ID, defaultToolbarRecordSec); err != nil {
					return toolbarOutcome{commands: dc.ScreenRecord}, err
				}
				return toolbarOutcome{
					detail:   fmt.Sprintf("Recording started (max %ds). Stop from the menu bar to pull MP4.", defaultToolbarRecordSec),
					commands: dc.ScreenRecord,
				}, nil
			},
		})
	}
	return out
}

func (a *App) toolbarApplyProfileAction(p adb.Profile) toolbarAction {
	return toolbarAction{
		title:         "Apply profile: " + p.Name,
		icon:          "bolt.circle",
		scope:         "profile",
		autoNotify:    true,
		confirm:       true,
		confirmTitle:  fmt.Sprintf("Apply profile %q?", p.Name),
		confirmAction: "Apply profile",
		timeout:       2 * time.Minute,
		preview: func(_ context.Context, target toolbarTarget) (toolbarPreview, error) {
			steps, err := a.PreviewProfile(target.device.ID, p.ID)
			if err != nil {
				return toolbarPreview{}, err
			}
			var lines []string
			var cmds []string
			for _, step := range steps {
				line := "• " + step.Title
				if step.WillSkip {
					line += " (skipped: " + step.SkipReason + ")"
				} else if step.Detail != "" {
					line += " — " + step.Detail
				}
				lines = append(lines, line)
				if !step.WillSkip {
					cmds = append(cmds, step.Commands...)
				}
			}
			summary := "This profile has no enabled steps; applying will bind it to this device."
			if len(lines) > 0 {
				summary = strings.Join(lines, "\n")
			}
			return toolbarPreview{summary: summary, commands: cmds}, nil
		},
		run: func(_ context.Context, target toolbarTarget) (toolbarOutcome, error) {
			report, err := a.ApplyProfile(target.device.ID, p.ID)
			if err != nil {
				return toolbarOutcome{}, err
			}
			a.emitProfilesChanged()
			lines := []string{summarizeReport(report)}
			var failed []string
			for _, step := range report.Steps {
				line := fmt.Sprintf("• %s: %s", step.Name, step.Status)
				if step.Message != "" {
					line += " — " + step.Message
				}
				lines = append(lines, line)
				if step.Status == "err" {
					failed = append(failed, step.Name+": "+step.Message)
				}
			}
			if report.NeedsReboot {
				lines = append(lines, "", "One or more steps require a device reboot to take effect.")
			}
			detail := strings.Join(lines, "\n")
			if len(failed) > 0 {
				return toolbarOutcome{detail: detail}, fmt.Errorf("%s", strings.Join(failed, "; "))
			}
			return toolbarOutcome{detail: detail}, nil
		},
	}
}

func (a *App) toolbarClearProfileAction(_ adb.Device) toolbarAction {
	return toolbarAction{
		title: "Clear bound profile",
		icon:  "xmark.circle",
		scope: "profile",
		run: func(_ context.Context, target toolbarTarget) (toolbarOutcome, error) {
			if a.profiles == nil {
				return toolbarOutcome{}, fmt.Errorf("profile store unavailable")
			}
			if err := a.profiles.BindProfile(adb.DeviceKey(&target.device), ""); err != nil {
				return toolbarOutcome{}, err
			}
			a.emitProfilesChanged()
			return toolbarOutcome{detail: "No profile is bound to this device."}, nil
		},
	}
}

func (a *App) toolbarCaptureProfileAction(_ adb.Device) toolbarAction {
	return toolbarAction{
		title:      "Capture profile from device",
		icon:       "square.and.arrow.down",
		scope:      "profile",
		autoNotify: true,
		timeout:    45 * time.Second,
		run: func(_ context.Context, target toolbarTarget) (toolbarOutcome, error) {
			base := target.device.Label
			if base == "" {
				base = target.device.Model
			}
			if base == "" {
				base = target.device.ID
			}
			name := fmt.Sprintf("%s (%s)", base, time.Now().Format("2006-01-02 15:04"))
			saved, err := a.CaptureProfileFromDevice(target.device.ID, name)
			if err != nil {
				return toolbarOutcome{}, err
			}
			if a.profiles != nil {
				_ = a.profiles.BindProfile(adb.DeviceKey(&target.device), saved.ID)
			}
			a.emitProfilesChanged()
			return toolbarOutcome{detail: "Saved and bound profile: " + saved.Name}, nil
		},
	}
}

func (a *App) toolbarDeviceTools(t *quickToolbar, selected adb.Device, disabled bool) []menubar.Item {
	makeItem := func(action toolbarAction, extraDisabled bool) menubar.Item {
		target := toolbarTarget{device: selected, scope: action.scope}
		label := action.title
		if action.confirm {
			label += "…"
		}
		return menubar.Item{
			Title:    label,
			Icon:     action.icon,
			Disabled: disabled || extraDisabled || t.isBusy(target),
			Run:      func() { t.run(action, target) },
		}
	}

	networkMenu := []menubar.Item{
		makeItem(toolbarAction{
			title: fmt.Sprintf("Auto-configure HTTP proxy (%d)", defaultToolbarProxyPort),
			icon:  "network", scope: "network",
			run: func(_ context.Context, target toolbarTarget) (toolbarOutcome, error) {
				sugg, err := a.SuggestProxyHost(target.device.ID, defaultToolbarProxyPort)
				if err != nil {
					return toolbarOutcome{}, err
				}
				if sugg == nil || sugg.Host == "" {
					return toolbarOutcome{}, fmt.Errorf("could not auto-resolve a proxy host for %s", target.device.ID)
				}
				var cmds []string
				if sugg.NeedsReverse {
					spec := fmt.Sprintf("tcp:%d", sugg.Port)
					cmds = append(cmds, adb.ForwardCommandsFor(target.device.ID, "reverse", spec, spec).Add...)
					if _, err := a.AddReverse(target.device.ID, spec, spec); err != nil {
						return toolbarOutcome{commands: cmds}, err
					}
				}
				hostPort := fmt.Sprintf("%s:%d", sugg.Host, sugg.Port)
				cmds = append(cmds, adb.ProxyCommand(target.device.ID, hostPort))
				if _, err := a.SetProxy(target.device.ID, hostPort); err != nil {
					return toolbarOutcome{commands: cmds}, err
				}
				detail := "Proxy set to " + hostPort
				if sugg.Reason != "" {
					detail += " (" + sugg.Reason + ")"
				}
				return toolbarOutcome{detail: detail, commands: cmds}, nil
			},
		}, false),
		makeItem(toolbarAction{
			title: "Clear HTTP proxy", icon: "xmark.circle", scope: "network",
			preview: func(_ context.Context, target toolbarTarget) (toolbarPreview, error) {
				return toolbarPreview{commands: []string{adb.ProxyCommand(target.device.ID, "")}}, nil
			},
			run: func(_ context.Context, target toolbarTarget) (toolbarOutcome, error) {
				cmds := []string{adb.ProxyCommand(target.device.ID, "")}
				_, err := a.SetProxy(target.device.ID, "")
				return toolbarOutcome{detail: "Global HTTP proxy cleared.", commands: cmds}, err
			},
		}, false),
		{Separator: true},
		makeItem(toolbarAction{
			title: "Apply saved /etc/hosts", icon: "doc.text", scope: "hosts",
			confirm: true, confirmTitle: "Apply saved /etc/hosts?", confirmAction: "Apply hosts",
			timeout: 45 * time.Second,
			preview: func(ctx context.Context, target toolbarTarget) (toolbarPreview, error) {
				content, err := adb.LoadHostsConfig(target.device.ID)
				if err != nil {
					return toolbarPreview{}, err
				}
				if strings.TrimSpace(content) == "" {
					return toolbarPreview{}, fmt.Errorf("no saved hosts config for %s", target.device.ID)
				}
				plan := a.client.PlanHostsApply(ctx, target.device.ID, content)
				summary := fmt.Sprintf("Applies saved /etc/hosts override (%d bytes) to %s.", len(content), plan.Path)
				return toolbarPreview{summary: summary, commands: plan.Commands}, nil
			},
			run: func(_ context.Context, target toolbarTarget) (toolbarOutcome, error) {
				res, err := a.ApplyHostsConfig(target.device.ID)
				if err != nil {
					return toolbarOutcome{}, err
				}
				detail := "Applied via " + res.Strategy
				if res.NeedsReboot {
					detail += " (reboot required)"
				}
				return toolbarOutcome{detail: detail}, nil
			},
		}, false),
		makeItem(toolbarAction{
			title: "Flush DNS cache", icon: "arrow.triangle.2.circlepath", scope: "network",
			run: func(ctx context.Context, target toolbarTarget) (toolbarOutcome, error) {
				cmds := a.client.NetCommandsFor(ctx, target.device.ID, "").FlushDNS
				_, err := a.FlushDeviceDNS(target.device.ID)
				return toolbarOutcome{detail: "Device DNS cache flushed.", commands: cmds}, err
			},
		}, false),
	}

	forwardsMenu := []menubar.Item{
		makeItem(toolbarAction{
			title: "Forward Frida (27042 → 27042)", icon: "arrow.right.arrow.left", scope: "forwards",
			run: func(_ context.Context, target toolbarTarget) (toolbarOutcome, error) {
				cmds := adb.ForwardCommandsFor(target.device.ID, "forward", "tcp:27042", "tcp:27042").Add
				_, err := a.AddForward(target.device.ID, "tcp:27042", "tcp:27042")
				return toolbarOutcome{detail: "Forwarded host tcp:27042 → device tcp:27042.", commands: cmds}, err
			},
		}, false),
		makeItem(toolbarAction{
			title: "Reverse mitmproxy (8080 → 8080)", icon: "arrow.left.arrow.right", scope: "forwards",
			run: func(_ context.Context, target toolbarTarget) (toolbarOutcome, error) {
				cmds := adb.ForwardCommandsFor(target.device.ID, "reverse", "tcp:8080", "tcp:8080").Add
				_, err := a.AddReverse(target.device.ID, "tcp:8080", "tcp:8080")
				return toolbarOutcome{detail: "Reversed device tcp:8080 → host tcp:8080.", commands: cmds}, err
			},
		}, false),
		makeItem(toolbarAction{
			title: "Reverse Metro (8081 → 8081)", icon: "arrow.left.arrow.right", scope: "forwards",
			run: func(_ context.Context, target toolbarTarget) (toolbarOutcome, error) {
				cmds := adb.ForwardCommandsFor(target.device.ID, "reverse", "tcp:8081", "tcp:8081").Add
				_, err := a.AddReverse(target.device.ID, "tcp:8081", "tcp:8081")
				return toolbarOutcome{detail: "Reversed device tcp:8081 → host tcp:8081.", commands: cmds}, err
			},
		}, false),
		{Separator: true},
		makeItem(toolbarAction{
			title: "Remove all forwards", icon: "trash", scope: "forwards",
			confirm: true, confirmTitle: "Remove all forwards?", confirmAction: "Remove all", destructive: true,
			confirmBody: "Removes every adb forward rule on this device.",
			preview: func(_ context.Context, target toolbarTarget) (toolbarPreview, error) {
				return toolbarPreview{commands: []string{adb.ForwardRemoveAllCommand(target.device.ID, "forward")}}, nil
			},
			run: func(ctx context.Context, target toolbarTarget) (toolbarOutcome, error) {
				defer a.touch(target.device.ID, adb.DomForwards)
				_, err := a.client.RemoveAllForwards(ctx, target.device.ID)
				return toolbarOutcome{detail: "All forwards removed."}, err
			},
		}, false),
		makeItem(toolbarAction{
			title: "Remove all reverses", icon: "trash", scope: "forwards",
			confirm: true, confirmTitle: "Remove all reverses?", confirmAction: "Remove all", destructive: true,
			confirmBody: "Removes every adb reverse rule on this device.",
			preview: func(_ context.Context, target toolbarTarget) (toolbarPreview, error) {
				return toolbarPreview{commands: []string{adb.ForwardRemoveAllCommand(target.device.ID, "reverse")}}, nil
			},
			run: func(ctx context.Context, target toolbarTarget) (toolbarOutcome, error) {
				defer a.touch(target.device.ID, adb.DomForwards)
				_, err := a.client.RemoveAllReverses(ctx, target.device.ID)
				return toolbarOutcome{detail: "All reverses removed."}, err
			},
		}, false),
	}

	isNetworkDevice := strings.Contains(selected.ID, ":")
	connectivityMenu := []menubar.Item{
		makeItem(toolbarAction{
			title: fmt.Sprintf("Enable ADB over TCP (%d)", defaultToolbarTCPPort), icon: "wifi", scope: "connectivity",
			run: func(ctx context.Context, target toolbarTarget) (toolbarOutcome, error) {
				dc := a.client.DeviceCommandsFor(ctx, target.device.ID, defaultToolbarTCPPort, defaultToolbarRecordSec, "")
				out, err := a.TcpipMode(target.device.ID, defaultToolbarTCPPort)
				return toolbarOutcome{detail: strings.TrimSpace(out), commands: dc.Tcpip}, err
			},
		}, false),
		makeItem(toolbarAction{
			title: "Restart adbd", icon: "arrow.clockwise.circle", scope: "connectivity",
			confirm: true, confirmTitle: "Restart adbd?", confirmAction: "Restart adbd",
			confirmBody: "Restarts the device's adbd daemon and briefly drops active ADB connections.",
			preview: func(ctx context.Context, target toolbarTarget) (toolbarPreview, error) {
				dc := a.client.DeviceCommandsFor(ctx, target.device.ID, defaultToolbarTCPPort, defaultToolbarRecordSec, "")
				return toolbarPreview{commands: dc.RestartAdbd}, nil
			},
			run: func(_ context.Context, target toolbarTarget) (toolbarOutcome, error) {
				_, err := a.RestartAdbd(target.device.ID)
				return toolbarOutcome{detail: "adbd restarted."}, err
			},
		}, false),
		makeItem(toolbarAction{
			title: "Disconnect Wi-Fi device", icon: "wifi.slash", scope: "connectivity",
			run: func(_ context.Context, target toolbarTarget) (toolbarOutcome, error) {
				cmds := adb.ConnectCommandsFor(target.device.ID).Disconnect
				out, err := a.DisconnectDevice(target.device.ID)
				if err == nil && a.devices != nil {
					go a.devices.refresh(t.ctx)
				}
				return toolbarOutcome{detail: strings.TrimSpace(out), commands: cmds}, err
			},
		}, !isNetworkDevice),
	}

	powerMenu := []menubar.Item{
		makeItem(toolbarAction{
			title: "Reboot", icon: "arrow.counterclockwise", scope: "power",
			confirm: true, confirmTitle: "Reboot device?", confirmAction: "Reboot",
			confirmBody: "Reboots the selected device normally.",
			preview: func(ctx context.Context, target toolbarTarget) (toolbarPreview, error) {
				dc := a.client.DeviceCommandsFor(ctx, target.device.ID, defaultToolbarTCPPort, defaultToolbarRecordSec, "")
				return toolbarPreview{commands: dc.Reboot}, nil
			},
			run: func(_ context.Context, target toolbarTarget) (toolbarOutcome, error) {
				_, err := a.Reboot(target.device.ID, "")
				return toolbarOutcome{detail: "Reboot command sent."}, err
			},
		}, false),
		makeItem(toolbarAction{
			title: "Reboot to Recovery", icon: "wrench.and.screwdriver", scope: "power",
			confirm: true, confirmTitle: "Reboot to Recovery?", confirmAction: "Reboot to Recovery",
			confirmBody: "Reboots the selected device into recovery mode.",
			preview: func(ctx context.Context, target toolbarTarget) (toolbarPreview, error) {
				dc := a.client.DeviceCommandsFor(ctx, target.device.ID, defaultToolbarTCPPort, defaultToolbarRecordSec, "")
				return toolbarPreview{commands: dc.RebootRecovery}, nil
			},
			run: func(_ context.Context, target toolbarTarget) (toolbarOutcome, error) {
				_, err := a.Reboot(target.device.ID, "recovery")
				return toolbarOutcome{detail: "Reboot to recovery sent."}, err
			},
		}, false),
		makeItem(toolbarAction{
			title: "Reboot to Bootloader", icon: "cpu", scope: "power",
			confirm: true, confirmTitle: "Reboot to Bootloader?", confirmAction: "Reboot to Bootloader",
			confirmBody: "Reboots the selected device into bootloader/fastboot mode.",
			preview: func(ctx context.Context, target toolbarTarget) (toolbarPreview, error) {
				dc := a.client.DeviceCommandsFor(ctx, target.device.ID, defaultToolbarTCPPort, defaultToolbarRecordSec, "")
				return toolbarPreview{commands: dc.RebootBootloader}, nil
			},
			run: func(_ context.Context, target toolbarTarget) (toolbarOutcome, error) {
				_, err := a.Reboot(target.device.ID, "bootloader")
				return toolbarOutcome{detail: "Reboot to bootloader sent."}, err
			},
		}, false),
		{Separator: true},
		makeItem(toolbarAction{
			title: "Power off", icon: "power", scope: "power",
			confirm: true, confirmTitle: "Power off device?", confirmAction: "Power off", destructive: true,
			confirmBody: "Shuts down the device. You will need to press the physical power button to turn it back on.",
			preview: func(ctx context.Context, target toolbarTarget) (toolbarPreview, error) {
				dc := a.client.DeviceCommandsFor(ctx, target.device.ID, defaultToolbarTCPPort, defaultToolbarRecordSec, "")
				return toolbarPreview{commands: dc.PowerOff}, nil
			},
			run: func(_ context.Context, target toolbarTarget) (toolbarOutcome, error) {
				_, err := a.PowerOffDevice(target.device.ID)
				return toolbarOutcome{detail: "Power off sent."}, err
			},
		}, false),
	}

	return []menubar.Item{
		{Title: "Network & Proxy", Icon: "network", Disabled: disabled, Children: networkMenu},
		{Title: "Forwards & Reverses", Icon: "arrow.left.arrow.right", Disabled: disabled, Children: forwardsMenu},
		{Title: "Connectivity & ADB", Icon: "antenna.radiowaves.left.and.right", Disabled: disabled, Children: connectivityMenu},
		{Title: "Power", Icon: "power", Disabled: disabled, Children: powerMenu},
	}
}

// toolbarFridaMenu builds the top-level Frida submenu (active sessions,
// frida-server start/stop, Frida port forward, and jump to the Frida tab).
func (a *App) toolbarFridaMenu(t *quickToolbar, selected adb.Device, disabled bool, activeSessions []adb.FridaSessionInfo) []menubar.Item {
	makeItem := func(action toolbarAction) menubar.Item {
		target := toolbarTarget{device: selected, scope: action.scope}
		label := action.title
		if action.confirm {
			label += "…"
		}
		return menubar.Item{
			Title:    label,
			Icon:     action.icon,
			Disabled: disabled || t.isBusy(target),
			Run:      func() { t.run(action, target) },
		}
	}

	var items []menubar.Item
	if len(activeSessions) > 0 && t.stopSession != nil {
		items = append(items, menubar.Item{Title: "Active Sessions", Disabled: true})
		for _, s := range activeSessions {
			sess := s
			label := fmt.Sprintf("Stop %s", sess.Package)
			if sess.Mode != "" {
				label += fmt.Sprintf(" (%s)", sess.Mode)
			}
			items = append(items, menubar.Item{
				Title: label,
				Icon:  "stop.fill",
				Run:   func() { t.stopSession(sess.ID) },
			})
		}
		if len(activeSessions) > 1 {
			ids := make([]string, 0, len(activeSessions))
			for _, s := range activeSessions {
				ids = append(ids, s.ID)
			}
			items = append(items, menubar.Item{
				Title: fmt.Sprintf("Stop all sessions (%d)", len(ids)),
				Icon:  "stop.circle",
				Run: func() {
					for _, id := range ids {
						t.stopSession(id)
					}
				},
			})
		}
		items = append(items, menubar.Item{Separator: true})
	}

	items = append(items,
		makeItem(toolbarAction{
			title: "Start frida-server", icon: "bolt.fill", scope: "frida", timeout: 45 * time.Second,
			run: func(ctx context.Context, target toolbarTarget) (toolbarOutcome, error) {
				servers, err := a.client.ListFridaServers(ctx, target.device.ID)
				if err != nil {
					return toolbarOutcome{}, err
				}
				for _, s := range servers {
					if s.Active {
						cmds := a.client.FridaCommandsFor(ctx, target.device.ID, s.Path, s.Port).Start
						return toolbarOutcome{
							detail:   fmt.Sprintf("Already running: %s (pid %d, port %d)", s.Name, s.PID, s.Port),
							commands: cmds,
						}, nil
					}
				}
				if len(servers) == 0 {
					return toolbarOutcome{}, fmt.Errorf("no frida-server binary installed on %s — install one in adbq's Frida tab or apply a profile", target.device.ID)
				}
				srv := a.pickFridaServer(target.device.ID, servers)
				if srv == nil {
					return toolbarOutcome{}, fmt.Errorf("no installed frida-server on %s matches the device architecture", target.device.ID)
				}
				cmds := a.client.FridaCommandsFor(ctx, target.device.ID, srv.Path, defaultFridaPort).Start
				if _, err := a.StartFrida(target.device.ID, srv.Path, defaultFridaIface, defaultFridaPort); err != nil {
					return toolbarOutcome{commands: cmds}, err
				}
				return toolbarOutcome{
					detail:   fmt.Sprintf("Started %s on %s:%d", srv.Name, defaultFridaIface, defaultFridaPort),
					commands: cmds,
				}, nil
			},
		}),
		makeItem(toolbarAction{
			title: "Stop frida-server", icon: "bolt.slash", scope: "frida",
			confirm: true, confirmTitle: "Stop frida-server?", confirmAction: "Stop frida-server", destructive: true,
			confirmBody: "Stops all running frida-server processes on this device.",
			preview: func(ctx context.Context, target toolbarTarget) (toolbarPreview, error) {
				return toolbarPreview{commands: a.client.FridaCommandsFor(ctx, target.device.ID, "", 0).Stop}, nil
			},
			run: func(_ context.Context, target toolbarTarget) (toolbarOutcome, error) {
				_, err := a.StopFrida(target.device.ID)
				return toolbarOutcome{detail: "frida-server stopped."}, err
			},
		}),
		makeItem(toolbarAction{
			title: "Forward Frida (27042 → 27042)", icon: "arrow.right.arrow.left", scope: "forwards",
			run: func(_ context.Context, target toolbarTarget) (toolbarOutcome, error) {
				cmds := adb.ForwardCommandsFor(target.device.ID, "forward", "tcp:27042", "tcp:27042").Add
				_, err := a.AddForward(target.device.ID, "tcp:27042", "tcp:27042")
				return toolbarOutcome{detail: "Forwarded host tcp:27042 → device tcp:27042.", commands: cmds}, err
			},
		}),
	)

	if t.openScreen != nil {
		items = append(items,
			menubar.Item{Separator: true},
			menubar.Item{
				Title: "Open Frida in adbq",
				Icon:  "macwindow",
				Run:   func() { t.openScreen("frida") },
			},
		)
	}
	return items
}

// toolbarFridaApps merges recently instrumented apps (newest first) with any
// apps that have saved Frida script bindings so every configured Frida target
// is one click away in the menu bar. Pure in-memory read.
func (a *App) toolbarFridaApps() []adb.FridaHistoryEntry {
	if a.frida == nil {
		return nil
	}
	scriptNamesByID := map[string]string{}
	for _, sc := range a.frida.ListScripts() {
		scriptNamesByID[sc.ID] = sc.Name
	}
	resolveNames := func(ids []string) []string {
		out := make([]string, 0, len(ids))
		for _, id := range ids {
			if name := scriptNamesByID[id]; name != "" {
				out = append(out, name)
			}
		}
		return out
	}

	history := a.frida.ListHistory()
	seen := make(map[string]bool, len(history))
	out := make([]adb.FridaHistoryEntry, 0, len(history))
	for _, h := range history {
		if h.Package == "" || seen[h.Package] {
			continue
		}
		seen[h.Package] = true
		if len(h.ScriptNames) == 0 && len(h.ScriptIDs) > 0 {
			h.ScriptNames = resolveNames(h.ScriptIDs)
		}
		if len(h.ScriptIDs) == 0 {
			if b := a.frida.GetAppScripts(h.Package); len(b.ScriptIDs) > 0 {
				h.ScriptIDs = b.ScriptIDs
				h.ScriptNames = resolveNames(b.ScriptIDs)
			}
		}
		out = append(out, h)
	}

	bindings := a.frida.ListAppScripts()
	sort.Slice(bindings, func(i, j int) bool { return bindings[i].Package < bindings[j].Package })
	for _, b := range bindings {
		if b.Package == "" || seen[b.Package] || len(b.ScriptIDs) == 0 {
			continue
		}
		seen[b.Package] = true
		mode := b.Mode
		if mode == "" {
			mode = "spawn"
		}
		out = append(out, adb.FridaHistoryEntry{
			Package:     b.Package,
			Mode:        mode,
			RuntimeVer:  b.VenvVer,
			ScriptIDs:   append([]string(nil), b.ScriptIDs...),
			ScriptNames: resolveNames(b.ScriptIDs),
		})
	}
	return out
}

func (a *App) toolbarAVDActions(t *quickToolbar, avd toolbarAVD) []toolbarAction {
	name := avd.Name
	scope := "avd:" + name
	startAction := func(title, icon string, opts adb.EmulatorOpts) toolbarAction {
		return toolbarAction{
			title: title, icon: icon, scope: scope, hostOnly: true, timeout: 60 * time.Second,
			run: func(_ context.Context, _ toolbarTarget) (toolbarOutcome, error) {
				cmd := a.EmulatorLaunchCommand(name, opts)
				var cmds []string
				if cmd != "" {
					cmds = []string{cmd}
				}
				serial, err := a.StartAVD(name, opts)
				if err != nil {
					return toolbarOutcome{commands: cmds}, err
				}
				go t.refreshAVDs()
				return toolbarOutcome{
					detail:   fmt.Sprintf("Started %s (%s). Boot progress is in adbq's task tray.", name, serial),
					commands: cmds,
				}, nil
			},
		}
	}
	actions := []toolbarAction{
		startAction("Start emulator", "play", adb.EmulatorOpts{}),
		startAction("Start (cold boot)", "arrow.clockwise", adb.EmulatorOpts{ColdBoot: true}),
		startAction("Start (writable system)", "lock.open", adb.EmulatorOpts{WritableSystem: true}),
	}
	if avd.Running {
		actions = append(actions, toolbarAction{
			title: "Stop emulator", icon: "stop", scope: scope, hostOnly: true,
			confirm: true, confirmTitle: fmt.Sprintf("Stop emulator %q?", name), confirmAction: "Stop emulator", destructive: true,
			confirmBody: "Sends a graceful shutdown to this running AVD.",
			preview: func(_ context.Context, _ toolbarTarget) (toolbarPreview, error) {
				if avd.Serial != "" {
					return toolbarPreview{commands: []string{adb.DeviceCommandText(avd.Serial, "emu", "kill")}}, nil
				}
				return toolbarPreview{}, nil
			},
			run: func(_ context.Context, _ toolbarTarget) (toolbarOutcome, error) {
				if err := a.StopAVD(name); err != nil {
					return toolbarOutcome{}, err
				}
				go t.refreshAVDs()
				return toolbarOutcome{detail: fmt.Sprintf("Stopped %s.", name)}, nil
			},
		})
	}
	return actions
}

func (a *App) toolbarActions() []toolbarAction {
	return []toolbarAction{
		a.toolbarFridaAction("Start with Frida", "bolt", "spawn", nil),
		a.toolbarFridaAction("Attach with Frida", "link", "attach", nil),
		{
			title: "Launch", icon: "play",
			preview: appCmdPreview(func(c adb.AppCommands) []string { return c.Launch }),
			run:     a.toolbarADBAction(a.client.LaunchApp, adb.DomApps),
		},
		{
			title: "Restart", icon: "arrow.clockwise",
			preview: appCmdPreview(func(c adb.AppCommands) []string { return append(c.ForceStop, c.Launch...) }),
			run:     a.toolbarADBAction(a.client.RestartApp, adb.DomApps),
		},
		{
			title: "Force stop", icon: "stop.circle",
			preview: appCmdPreview(func(c adb.AppCommands) []string { return c.ForceStop }),
			run:     a.toolbarADBAction(a.client.ForceStopApp, adb.DomApps),
		},
		{
			title: "Clear data", icon: "trash", confirm: true,
			confirmAction: "Clear data", destructive: true,
			confirmBody: "This permanently deletes the app’s settings, cache, and local data.",
			preview:     appCmdPreview(func(c adb.AppCommands) []string { return c.Clear }),
			run:         a.toolbarADBAction(a.client.ClearApp, adb.DomApps, adb.DomStorage),
		},
	}
}

func appCmdPreview(pick func(adb.AppCommands) []string) func(context.Context, toolbarTarget) (toolbarPreview, error) {
	return func(_ context.Context, target toolbarTarget) (toolbarPreview, error) {
		serial, pkg := target.device.ID, target.history.Package
		return toolbarPreview{
			title:    fmt.Sprintf("Clear data for %s?", pkg),
			commands: pick(adb.AppCommandsFor(serial, pkg, pkg, adb.PlainRenderer(serial))),
		}, nil
	}
}

func (a *App) toolbarFridaAction(title, icon, mode string, visible func(adb.FridaHistoryEntry) bool) toolbarAction {
	return toolbarAction{
		title: title, icon: icon, visible: visible, timeout: 90 * time.Second,
		run: func(ctx context.Context, target toolbarTarget) (toolbarOutcome, error) {
			target.history.Mode = mode
			session, err := a.repeatFridaSession(ctx, target.device.ID, target.history)
			if err != nil {
				return toolbarOutcome{}, err
			}
			info := session.Info()
			runtime.EventsEmit(a.ctx, "frida:session-started", info)
			err = session.WaitReady(ctx)
			if err != nil {
				session.Stop()
			}
			return toolbarOutcome{commands: info.Commands.Runner}, err
		},
	}
}

func (a *App) toolbarADBAction(
	run func(context.Context, string, string) (string, error), domains ...adb.Domain,
) func(context.Context, toolbarTarget) (toolbarOutcome, error) {
	return func(ctx context.Context, target toolbarTarget) (toolbarOutcome, error) {
		defer a.touch(target.device.ID, domains...)
		_, err := run(ctx, target.device.ID, target.history.Package)
		return toolbarOutcome{}, err
	}
}

func toolbarDeviceName(device adb.Device) string {
	name := device.Label
	if name == "" {
		name = device.Model
	}
	if name == "" || name == device.ID {
		return device.ID
	}
	return name + " (" + device.ID + ")"
}

func onlineToolbarDevice(devices []adb.Device, serial string) adb.Device {
	for _, device := range devices {
		if device.ID == serial && device.Online {
			return device
		}
	}
	return adb.Device{}
}

func (t *quickToolbar) refreshAVDs() {
	if t.listAVDs == nil {
		return
	}
	list := t.listAVDs()
	t.mu.Lock()
	t.avds = append([]toolbarAVD(nil), list...)
	t.avdsLoaded = true
	t.mu.Unlock()
}

func (t *quickToolbar) isBusy(target toolbarTarget) bool {
	return t.busy[target.key()]
}

func toolbarAppLabel(entry adb.FridaHistoryEntry) string {
	if len(entry.ScriptNames) == 1 {
		return entry.Package + " · " + entry.ScriptNames[0]
	}
	if len(entry.ScriptNames) > 1 {
		return fmt.Sprintf("%s · %s +%d", entry.Package, entry.ScriptNames[0], len(entry.ScriptNames)-1)
	}
	return entry.Package
}

func findToolbarAction(actions []toolbarAction, title string) (toolbarAction, bool) {
	for _, a := range actions {
		if a.title == title {
			return a, true
		}
	}
	return toolbarAction{}, false
}

func (t *quickToolbar) menu() []menubar.Item {
	devices := t.devices()
	var history []adb.FridaHistoryEntry
	if t.history != nil {
		history = t.history()
	}
	var profiles []adb.Profile
	if t.profiles != nil {
		profiles = t.profiles()
	}
	var allSessions []adb.FridaSessionInfo
	if t.fridaSessions != nil {
		allSessions = t.fridaSessions()
	}

	t.mu.Lock()
	defer t.mu.Unlock()
	var online []adb.Device
	for _, device := range devices {
		if device.Online {
			online = append(online, device)
		}
	}
	if !t.seenDevice && len(online) > 0 {
		t.seenDevice = true
		if len(online) == 1 {
			t.selected = online[0].ID
		}
	}
	selected := onlineToolbarDevice(online, t.selected)

	// Index running Frida sessions on the selected device so app rows can show
	// live checkmarks and one-click Stop actions.
	var activeSessions []adb.FridaSessionInfo
	runningByPkg := map[string]adb.FridaSessionInfo{}
	if selected.ID != "" {
		for _, s := range allSessions {
			if s.Serial == selected.ID && s.Status == "running" {
				activeSessions = append(activeSessions, s)
				runningByPkg[s.Package] = s
			}
		}
		sort.Slice(activeSessions, func(i, j int) bool { return activeSessions[i].Package < activeSessions[j].Package })
	}

	choices := make([]menubar.Item, 0, len(online)+4)
	for _, device := range online {
		dev := device
		choices = append(choices, menubar.Item{
			Title: toolbarDeviceName(dev), Checked: dev.ID == t.selected,
			Run: func() { t.selectDevice(dev.ID) },
		})
	}
	if t.copyText != nil && selected.ID != "" {
		if len(choices) > 0 {
			choices = append(choices, menubar.Item{Separator: true})
		}
		serial := selected.ID
		choices = append(choices, menubar.Item{
			Title: "Copy serial (" + serial + ")", Icon: "doc.on.doc",
			Run: func() { t.copyText(serial) },
		})
		if ip := strings.TrimSpace(selected.IP); ip != "" {
			choices = append(choices, menubar.Item{
				Title: "Copy IP (" + ip + ")", Icon: "network",
				Run: func() { t.copyText(ip) },
			})
		}
	}
	if t.refreshDevices != nil {
		if len(choices) > 0 {
			choices = append(choices, menubar.Item{Separator: true})
		}
		choices = append(choices, menubar.Item{
			Title: "Refresh devices", Icon: "arrow.clockwise",
			Run: t.refreshDevices,
		})
	}

	deviceTitle := "Choose a device"
	switch {
	case selected.ID != "":
		deviceTitle = toolbarDeviceName(selected)
	case t.selected != "":
		deviceTitle = t.selected + " (disconnected)"
	case len(online) == 0:
		deviceTitle = "No online devices"
	}

	// Open adbq sits at the very top (standard macOS menu bar convention),
	// followed immediately by the active Device context.
	rows := []menubar.Item{
		{Title: "Open adbq", Icon: "macwindow", Run: t.showWindow},
		{Separator: true},
		{Title: "Device: " + deviceTitle, Icon: "iphone", Disabled: len(choices) == 0, Children: choices},
	}

	// Unified Frida & Apps section: clicking an app row directly runs Start
	// with Frida (handled by status_darwin.m's submenu-parent click monitor),
	// while hovering opens the app's submenu (Start/Attach with Frida, Stop
	// session, Open Logcat, Launch, Restart, Force stop, Clear data…).
	rows = append(rows,
		menubar.Item{Separator: true},
		menubar.Item{Title: "Apps · Click: Start with Frida", Disabled: true},
	)
	visibleApps := history[:min(len(history), recentAppLimit)]
	if len(visibleApps) == 0 {
		rows = append(rows, menubar.Item{Title: "No Frida apps yet", Disabled: true})
		if t.openScreen != nil {
			rows = append(rows, menubar.Item{
				Title: "Open Apps in adbq",
				Icon:  "app.badge.plus",
				Run:   func() { t.openScreen("apps") },
			})
		}
	}

	fridaAction, hasFrida := findToolbarAction(t.actions, "Start with Frida")
	if !hasFrida && len(t.actions) > 0 {
		fridaAction, hasFrida = t.actions[0], true
	}

	for _, entry := range visibleApps {
		ent := entry
		target := toolbarTarget{device: selected, history: ent}
		pending := t.busy[target.key()]
		validPkg := toolbarPackage.MatchString(ent.Package)
		disabled := selected.ID == "" || pending || !validPkg
		runningSess, isRunning := runningByPkg[ent.Package]

		title := toolbarAppLabel(ent)
		icon := "bolt"
		if isRunning {
			icon = "bolt.circle.fill"
		}
		if pending {
			title += " (starting…)"
			icon = "hourglass"
		}
		var primaryRun func()
		if hasFrida {
			act := fridaAction
			if isRunning {
				act.title = "Restart with Frida"
			}
			primaryRun = func() { t.run(act, target) }
		}

		children := make([]menubar.Item, 0, len(t.actions)+4)
		if pending {
			children = append(children, menubar.Item{Title: "Action in progress…", Disabled: true})
		}
		for i, action := range t.actions {
			act := action
			if act.visible != nil && !act.visible(ent) {
				continue
			}
			// Visual grouping: Frida actions | Logcat & Lifecycle | Destructive.
			if act.title == "Launch" && len(children) > 0 {
				if isRunning && t.stopSession != nil {
					sessID := runningSess.ID
					children = append(children, menubar.Item{
						Title: "Stop Frida session",
						Icon:  "stop.fill",
						Run:   func() { t.stopSession(sessID) },
					})
				}
				children = append(children, menubar.Item{Separator: true})
				if t.openLogcat != nil {
					devID, pkg := selected.ID, ent.Package
					children = append(children, menubar.Item{
						Title:    "Open Logcat",
						Icon:     "text.alignleft",
						Disabled: devID == "" || !validPkg,
						Run:      func() { t.openLogcat(devID, pkg) },
					})
				}
			} else if act.confirm && i > 0 && len(children) > 0 {
				children = append(children, menubar.Item{Separator: true})
			}
			label := act.title
			itemIcon := act.icon
			if act.title == "Start with Frida" && isRunning {
				label = "Restart with Frida"
				itemIcon = "bolt.circle.fill"
				act.title = "Restart with Frida"
			}
			if act.confirm {
				label += "…"
			}
			children = append(children, menubar.Item{
				Title:    label,
				Icon:     itemIcon,
				Disabled: disabled,
				Run:      func() { t.run(act, target) },
			})
		}
		rows = append(rows, menubar.Item{
			Title:    title,
			Icon:     icon,
			Disabled: disabled,
			Run:      primaryRun,
			Children: children,
		})
	}
	if t.fridaMenu != nil {
		if fm := t.fridaMenu(selected, selected.ID == "", activeSessions); len(fm) > 0 {
			fridaTitle := "Frida"
			if len(activeSessions) > 0 {
				fridaTitle = fmt.Sprintf("Frida (%d active)", len(activeSessions))
			}
			rows = append(rows, menubar.Item{
				Title:    fridaTitle,
				Icon:     "bolt.circle",
				Children: fm,
			})
		}
	}

	// Quick device actions (scrcpy, Logcat, screenshot, screen record).
	var quickRows []menubar.Item
	if t.deviceActions != nil {
		for idx, action := range t.deviceActions(selected) {
			act := action
			target := toolbarTarget{device: selected, scope: act.scope}
			quickRows = append(quickRows, menubar.Item{
				Title: act.title, Icon: act.icon, Disabled: selected.ID == "" || t.busy[target.key()],
				Run: func() { t.run(act, target) },
			})
			// Place Open Logcat right after scrcpy for one-click access.
			if idx == 0 && t.openLogcat != nil {
				devID := selected.ID
				quickRows = append(quickRows, menubar.Item{
					Title:    "Open Logcat",
					Icon:     "text.alignleft",
					Disabled: devID == "",
					Run:      func() { t.openLogcat(devID, "") },
				})
			}
		}
	} else if t.openLogcat != nil {
		devID := selected.ID
		quickRows = append(quickRows, menubar.Item{
			Title:    "Open Logcat",
			Icon:     "text.alignleft",
			Disabled: devID == "",
			Run:      func() { t.openLogcat(devID, "") },
		})
	}
	if len(quickRows) > 0 {
		rows = append(rows, menubar.Item{Separator: true})
		rows = append(rows, quickRows...)
	}

	// Lower tools section: Device Tools, Emulators, and Profile (rarely changed
	// manually; bound profiles auto-prompt on device connect).
	var toolRows []menubar.Item
	if t.deviceTools != nil {
		if tools := t.deviceTools(selected, selected.ID == ""); len(tools) > 0 {
			toolRows = append(toolRows, menubar.Item{
				Title: "Device Tools", Icon: "wrench.and.screwdriver", Disabled: selected.ID == "", Children: tools,
			})
		}
	}
	if t.listAVDs != nil && t.avdActions != nil {
		toolRows = append(toolRows, t.emulatorsMenuItem())
	}
	if t.profiles != nil {
		toolRows = append(toolRows, t.profileMenuItem(selected, profiles))
	}
	if len(toolRows) > 0 {
		rows = append(rows, menubar.Item{Separator: true})
		rows = append(rows, toolRows...)
	}

	if t.last != nil {
		result := *t.last
		rows = append(rows, menubar.Item{Separator: true}, menubar.Item{
			Title: result.title + "…", Icon: result.icon,
			Run: func() { t.showResult(result) },
		})
	}
	if t.updateInfo != nil {
		if rel := t.updateInfo(); rel != nil {
			rows = append(rows, menubar.Item{Separator: true}, menubar.Item{
				Title: fmt.Sprintf("Update available (%s)…", rel.Tag),
				Icon:  "arrow.down.circle",
				Run:   t.openUpdates,
			})
		}
	}
	return append(rows,
		menubar.Item{Separator: true},
		menubar.Item{Title: "Quit adbq", Icon: "power", Run: t.quit},
	)
}

// handleDevicesChanged tracks device connect/disconnect transitions and, when a
// device with a bound profile comes online while the main window is hidden in
// the menu bar, prompts with a native floating confirmation dialog to apply it.
func (t *quickToolbar) handleDevicesChanged(list []adb.Device, enriched bool) {
	type pendingPrompt struct {
		device  adb.Device
		profile adb.Profile
		key     string
	}
	var prompts []pendingPrompt

	var allProfiles []adb.Profile
	if t.profiles != nil {
		allProfiles = t.profiles()
	}

	t.mu.Lock()
	if t.prevOnline == nil {
		t.prevOnline = make(map[string]bool)
	}
	if t.promptedKeys == nil {
		t.promptedKeys = make(map[string]bool)
	}
	present := make(map[string]bool, len(list))
	for _, d := range list {
		key := adb.DeviceKey(&d)
		present[key] = true
		if !d.Online {
			delete(t.prevOnline, key)
			delete(t.promptedKeys, key)
			continue
		}
		if !enriched {
			continue
		}
		wasOnline := t.prevOnline[key]
		t.prevOnline[key] = true
		if wasOnline || t.promptedKeys[key] {
			continue
		}
		if t.autoPromptProfile == nil || !t.autoPromptProfile() {
			continue
		}
		if t.windowHidden == nil || !t.windowHidden() {
			continue
		}
		if t.boundProfile == nil || t.profileApply == nil {
			continue
		}
		pid := t.boundProfile(d)
		if pid == "" {
			continue
		}
		for _, p := range allProfiles {
			if p.ID == pid {
				t.promptedKeys[key] = true
				prompts = append(prompts, pendingPrompt{device: d, profile: p, key: key})
				break
			}
		}
	}
	for key := range t.prevOnline {
		if !present[key] {
			delete(t.prevOnline, key)
			delete(t.promptedKeys, key)
		}
	}
	t.mu.Unlock()

	for _, pr := range prompts {
		item := pr
		if t.onProfilePrompted != nil {
			t.onProfilePrompted(item.key)
		}
		go t.run(t.profileApply(item.profile), toolbarTarget{device: item.device, scope: "profile"})
	}
}

func (t *quickToolbar) profileMenuItem(selected adb.Device, profiles []adb.Profile) menubar.Item {
	boundID := ""
	if selected.ID != "" && t.boundProfile != nil {
		boundID = t.boundProfile(selected)
	}
	boundName := ""
	for _, p := range profiles {
		if p.ID == boundID {
			boundName = p.Name
			break
		}
	}
	profileTitle := "None"
	switch {
	case boundName != "":
		profileTitle = boundName
	case len(profiles) == 0:
		profileTitle = "No profiles yet"
	}

	profileTarget := toolbarTarget{device: selected, scope: "profile"}
	profileBusy := t.busy[profileTarget.key()]
	children := make([]menubar.Item, 0, len(profiles)+4)
	if profileBusy {
		children = append(children, menubar.Item{Title: "Profile action in progress…", Disabled: true})
	}
	if len(profiles) == 0 {
		children = append(children, menubar.Item{Title: "No saved profiles", Disabled: true})
	}
	for _, p := range profiles {
		prof := p
		var run func()
		if t.profileApply != nil {
			act := t.profileApply(prof)
			run = func() { t.run(act, profileTarget) }
		}
		children = append(children, menubar.Item{
			Title:    prof.Name + "…",
			Checked:  prof.ID == boundID && boundID != "",
			Disabled: selected.ID == "" || profileBusy || run == nil,
			Run:      run,
		})
	}
	if t.profileClear != nil || t.profileCapture != nil {
		children = append(children, menubar.Item{Separator: true})
	}
	if t.profileClear != nil {
		act := t.profileClear(selected)
		children = append(children, menubar.Item{
			Title:    act.title,
			Icon:     act.icon,
			Disabled: selected.ID == "" || boundID == "" || profileBusy,
			Run:      func() { t.run(act, profileTarget) },
		})
	}
	if t.profileCapture != nil {
		act := t.profileCapture(selected)
		children = append(children, menubar.Item{
			Title:    act.title,
			Icon:     act.icon,
			Disabled: selected.ID == "" || profileBusy,
			Run:      func() { t.run(act, profileTarget) },
		})
	}
	return menubar.Item{
		Title:    "Profile: " + profileTitle,
		Icon:     "slider.horizontal.3",
		Disabled: selected.ID == "",
		Children: children,
	}
}

func (t *quickToolbar) emulatorsMenuItem() menubar.Item {
	children := make([]menubar.Item, 0, len(t.avds)+2)
	if len(t.avds) == 0 {
		label := "No AVDs found"
		if !t.avdsLoaded {
			label = "Loading AVDs…"
		}
		children = append(children, menubar.Item{Title: label, Disabled: true})
	}
	for _, avd := range t.avds {
		item := avd
		target := toolbarTarget{scope: "avd:" + item.Name}
		pending := t.busy[target.key()]
		acts := t.avdActions(item)
		sub := make([]menubar.Item, 0, len(acts)+1)
		if pending {
			sub = append(sub, menubar.Item{Title: "Action in progress…", Disabled: true})
		}
		for _, action := range acts {
			act := action
			label := act.title
			if act.confirm {
				label += "…"
			}
			sub = append(sub, menubar.Item{
				Title:    label,
				Icon:     act.icon,
				Disabled: pending,
				Run:      func() { t.run(act, target) },
			})
		}
		title := item.Name
		if item.Running {
			title += " (running)"
		}
		children = append(children, menubar.Item{
			Title:    title,
			Icon:     "iphone.gen3",
			Checked:  item.Running,
			Children: sub,
		})
	}
	children = append(children,
		menubar.Item{Separator: true},
		menubar.Item{
			Title: "Refresh AVDs", Icon: "arrow.clockwise",
			Run: func() { go t.refreshAVDs() },
		},
	)
	return menubar.Item{
		Title:    "Emulators",
		Icon:     "apps.iphone",
		Children: children,
	}
}

func (t *quickToolbar) selectDevice(serial string) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if onlineToolbarDevice(t.devices(), serial).ID != "" {
		t.selected = serial
		t.seenDevice = true
	}
}

func (target toolbarTarget) key() [2]string {
	scope := target.history.Package
	if scope == "" {
		scope = target.scope
	}
	return [2]string{target.device.ID, scope}
}

func (t *quickToolbar) checkTarget(target toolbarTarget) error {
	current := onlineToolbarDevice(t.devices(), target.device.ID)
	if current.ID == "" || (target.device.Transport != "" && current.Transport != target.device.Transport) {
		return fmt.Errorf("device %s disconnected or changed connection. Reopen the menu and try again", target.device.ID)
	}
	return t.ctx.Err()
}

func (t *quickToolbar) run(action toolbarAction, target toolbarTarget) {
	if target.scope == "" {
		target.scope = action.scope
	}
	pkg := target.history.Package
	if (!action.hostOnly && target.device.ID == "") || (pkg != "" && !toolbarPackage.MatchString(pkg)) || t.ctx.Err() != nil {
		return
	}
	key := target.key()
	result := toolbarResult{title: action.title + " in progress", icon: "hourglass", target: target}
	t.mu.Lock()
	if t.busy[key] {
		t.mu.Unlock()
		return
	}
	t.busy[key], t.last = true, &result
	t.mu.Unlock()

	detail := result
	notify := false
	defer func() {
		t.mu.Lock()
		delete(t.busy, key)
		if t.last == &result {
			t.last = &detail
		}
		t.mu.Unlock()
		if notify && t.showResult != nil {
			go t.showResult(detail)
		}
	}()

	var err error
	if !action.hostOnly {
		err = t.checkTarget(target)
	}
	var prev toolbarPreview
	if err == nil && action.preview != nil {
		pctx, pcancel := context.WithTimeout(t.ctx, 15*time.Second)
		prev, err = action.preview(pctx, target)
		pcancel()
		if len(prev.commands) > 0 {
			detail.commands = prev.commands
		}
	}
	if err == nil && action.confirm {
		dialog := buildConfirmDialog(action, target, prev)
		var ok bool
		if t.confirm == nil {
			err = fmt.Errorf("confirmation dialog unavailable")
		} else {
			ok, err = t.confirm(dialog)
		}
		if err == nil && !ok {
			detail.title, detail.icon = action.title+" canceled", "xmark.circle"
			return
		}
		if err == nil && !action.hostOnly {
			err = t.checkTarget(target)
		}
	}
	if err == nil {
		timeout := action.timeout
		if timeout == 0 {
			timeout = 20 * time.Second
		}
		ctx, cancel := context.WithTimeout(t.ctx, timeout)
		defer cancel()
		out, runErr := action.run(ctx, target)
		if out.detail != "" {
			detail.detail = out.detail
		}
		if len(out.commands) > 0 {
			detail.commands = out.commands
		}
		if out.openPath != "" {
			detail.openPath = out.openPath
		}
		err = runErr
	}
	if err != nil {
		detail.title, detail.icon = action.title+" failed", "exclamationmark.triangle"
		if detail.detail == "" {
			detail.detail = err.Error()
		} else if !strings.Contains(detail.detail, err.Error()) {
			detail.detail = detail.detail + "\n\nError: " + err.Error()
		}
		notify = true
		return
	}
	detail.title, detail.icon = action.title+" completed", "checkmark.circle"
	if action.autoNotify {
		notify = true
	}
}

func buildConfirmDialog(action toolbarAction, target toolbarTarget, prev toolbarPreview) menubar.Dialog {
	title := action.confirmTitle
	if title == "" {
		title = prev.title
	}
	if title == "" {
		title = action.title + "?"
	}
	actionLabel := action.confirmAction
	if actionLabel == "" {
		actionLabel = action.title
	}
	var sections []string
	if target.device.ID != "" {
		sections = append(sections, "Device: "+toolbarDeviceName(target.device))
	}
	if prev.summary != "" {
		sections = append(sections, prev.summary)
	} else if action.confirmBody != "" {
		sections = append(sections, action.confirmBody)
	}
	message := strings.Join(sections, "\n\n")
	if len(prev.commands) > 0 {
		if message != "" {
			message += "\n\n"
		}
		message += "Commands\n" + strings.Join(prev.commands, "\n")
	}
	return menubar.Dialog{
		Title:       title,
		Message:     message,
		Dismiss:     "Cancel",
		Action:      actionLabel,
		Destructive: action.destructive,
	}
}
