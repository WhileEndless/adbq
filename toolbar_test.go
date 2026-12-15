package main

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"adbq/internal/adb"
	"adbq/internal/menubar"
)

func findMenuItem(items []menubar.Item, prefix string) (menubar.Item, bool) {
	for _, it := range items {
		if strings.HasPrefix(it.Title, prefix) {
			return it, true
		}
	}
	return menubar.Item{}, false
}

func TestToolbarRecentAppsAndDeviceSelection(t *testing.T) {
	history := make([]adb.FridaHistoryEntry, 12)
	for i := range history {
		history[i] = adb.FridaHistoryEntry{Package: fmt.Sprintf("dev.app%d", i), Mode: "spawn"}
	}
	history[0].Mode = "attach"
	history[0].ScriptNames = []string{"ssl-unpin"}
	first := adb.Device{ID: "serial-a", Model: "Phone", IP: "192.0.2.10", Online: true}
	second := adb.Device{ID: "serial-b", Model: "Tablet", Online: true}
	devices := []adb.Device{first, second}
	var copied []string
	var opened bool
	toolbar := quickToolbar{
		ctx:        context.Background(),
		devices:    func() []adb.Device { return devices },
		copyText:   func(s string) { copied = append(copied, s) },
		history:    func() []adb.FridaHistoryEntry { return history },
		actions:    (&App{client: adb.NewClient()}).toolbarActions(),
		showWindow: func() { opened = true },
	}
	rows := toolbar.menu()
	if rows[0].Title != "Open adbq" {
		t.Fatalf("first menu item = %q, want Open adbq at the top", rows[0].Title)
	}
	rows[0].Run()
	if !opened {
		t.Fatal("Open adbq did not invoke showWindow")
	}

	devItem, ok := findMenuItem(rows, "Device:")
	if !ok || devItem.Title != "Device: Choose a device" {
		t.Fatalf("unexpected device row: %+v", devItem)
	}
	firstApp, ok := findMenuItem(rows, "dev.app0")
	if !ok || !firstApp.Disabled || len(firstApp.Children) == 0 {
		t.Fatalf("multi-device menu should disable unified app row until selected: %+v", firstApp)
	}
	if firstApp.Title != "dev.app0 · ssl-unpin" {
		t.Fatalf("first app title = %q, want script hint", firstApp.Title)
	}

	// Verify recentAppLimit cap in the unified app list.
	appCount := 0
	for _, r := range rows {
		if strings.HasPrefix(r.Title, "dev.app") {
			appCount++
		}
	}
	if appCount != recentAppLimit {
		t.Fatalf("unified app row count = %d, want %d", appCount, recentAppLimit)
	}

	devItem.Children[0].Run()
	rows = toolbar.menu()
	devItem, _ = findMenuItem(rows, "Device:")
	if devItem.Title != "Device: Phone (serial-a)" || !devItem.Children[0].Checked {
		t.Fatal("menu did not select the device")
	}
	firstApp, _ = findMenuItem(rows, "dev.app0")
	if firstApp.Disabled || firstApp.Run == nil || len(firstApp.Children) == 0 {
		t.Fatal("unified app row must be both directly clickable and carry its submenu once device is selected")
	}

	copySerial, ok := findMenuItem(devItem.Children, "Copy serial")
	if !ok {
		t.Fatal("expected Copy serial item when a device is selected")
	}
	copySerial.Run()
	copyIP, ok := findMenuItem(devItem.Children, "Copy IP")
	if !ok {
		t.Fatal("expected Copy IP item when device has an IP")
	}
	copyIP.Run()
	if len(copied) != 2 || copied[0] != "serial-a" || copied[1] != "192.0.2.10" {
		t.Fatalf("copied = %v, want [serial-a 192.0.2.10]", copied)
	}

	for _, pkg := range []string{"dev.app0", "dev.app1"} {
		appRow, ok := findMenuItem(rows, pkg)
		if !ok {
			t.Fatalf("missing unified row for %s", pkg)
		}
		sub := appRow.Children
		if sub[0].Title != "Start with Frida" {
			t.Fatalf("%s first submenu action = %q, want Start with Frida", pkg, sub[0].Title)
		}
		if sub[1].Title != "Attach with Frida" {
			t.Fatalf("%s second submenu action = %q, want Attach with Frida (always available)", pkg, sub[1].Title)
		}
		if _, ok := findMenuItem(sub, "Launch"); !ok {
			t.Fatalf("%s missing Launch action", pkg)
		}
		if _, ok := findMenuItem(sub, "Force stop"); !ok {
			t.Fatalf("%s missing Force stop action", pkg)
		}
		if _, ok := findMenuItem(sub, "Clear data"); !ok {
			t.Fatalf("%s missing Clear data action", pkg)
		}
	}

	devices = []adb.Device{second}
	rows = toolbar.menu()
	devItem, _ = findMenuItem(rows, "Device:")
	firstApp, _ = findMenuItem(rows, "dev.app0")
	if devItem.Title != "Device: serial-a (disconnected)" || !firstApp.Disabled {
		t.Fatal("disconnect silently changed the action target")
	}
}

func TestToolbarUnifiedAppClickSubmenuLogcatAndActiveSessions(t *testing.T) {
	device := adb.Device{ID: "device-01", Model: "Test Phone", Online: true}
	var ran []string
	var stoppedSessions []string
	var navigated string
	var logcatCalls [][2]string

	actions := []toolbarAction{
		{
			title: "Start with Frida", icon: "bolt",
			run: func(_ context.Context, target toolbarTarget) (toolbarOutcome, error) {
				ran = append(ran, "frida:"+target.history.Package)
				return toolbarOutcome{}, nil
			},
		},
		{
			title: "Attach with Frida", icon: "link",
			run: func(_ context.Context, target toolbarTarget) (toolbarOutcome, error) {
				ran = append(ran, "attach:"+target.history.Package)
				return toolbarOutcome{}, nil
			},
		},
		{
			title: "Launch", icon: "play",
			run: func(_ context.Context, target toolbarTarget) (toolbarOutcome, error) {
				ran = append(ran, "launch:"+target.history.Package)
				return toolbarOutcome{}, nil
			},
		},
		{
			title: "Clear data", icon: "trash", confirm: true,
			run: func(_ context.Context, target toolbarTarget) (toolbarOutcome, error) {
				ran = append(ran, "clear:"+target.history.Package)
				return toolbarOutcome{}, nil
			},
		},
	}

	app := &App{client: adb.NewClient()}
	toolbar := &quickToolbar{
		ctx:     context.Background(),
		devices: func() []adb.Device { return []adb.Device{device} },
		history: func() []adb.FridaHistoryEntry {
			return []adb.FridaHistoryEntry{
				{Package: "com.example.target", Mode: "spawn", ScriptNames: []string{"unpin", "trace"}},
			}
		},
		fridaSessions: func() []adb.FridaSessionInfo {
			return []adb.FridaSessionInfo{
				{ID: "f-7", Serial: "device-01", Package: "com.example.target", Mode: "spawn", Status: "running"},
				{ID: "f-8", Serial: "other-dev", Package: "com.example.other", Mode: "spawn", Status: "running"},
			}
		},
		stopSession: func(id string) { stoppedSessions = append(stoppedSessions, id) },
		openScreen:  func(s string) { navigated = s },
		openLogcat:  func(serial, pkg string) { logcatCalls = append(logcatCalls, [2]string{serial, pkg}) },
		confirm:     func(menubar.Dialog) (bool, error) { return true, nil },
		actions:     actions,
		busy:        make(map[[2]string]bool),
	}
	toolbar.fridaMenu = func(selected adb.Device, disabled bool, sessions []adb.FridaSessionInfo) []menubar.Item {
		return app.toolbarFridaMenu(toolbar, selected, disabled, sessions)
	}

	rows := toolbar.menu()
	appRow, ok := findMenuItem(rows, "com.example.target")
	if !ok || appRow.Title != "com.example.target · unpin +1" || appRow.Icon != "bolt.circle.fill" || appRow.Checked || appRow.Disabled {
		t.Fatalf("unexpected active Frida app row (must show active icon, not checked/disabled): %+v", appRow)
	}
	if appRow.Run == nil || len(appRow.Children) == 0 {
		t.Fatal("app row must support both direct click and submenu children")
	}
	if appRow.Children[0].Title != "Restart with Frida" || appRow.Children[0].Disabled {
		t.Fatalf("active app first submenu item = %+v, want enabled Restart with Frida", appRow.Children[0])
	}

	// Direct click on the app row runs Start with Frida.
	appRow.Run()

	// Hovering into its submenu lets the user run Start with Frida, Clear data, Open Logcat, or Stop session.
	clearSub, ok := findMenuItem(appRow.Children, "Clear data")
	if !ok {
		t.Fatal("expected Clear data inside app submenu")
	}
	clearSub.Run()

	logcatSub, ok := findMenuItem(appRow.Children, "Open Logcat")
	if !ok {
		t.Fatal("expected Open Logcat inside app submenu")
	}
	logcatSub.Run()

	// Top-level quick Open Logcat for the whole device.
	logcatTop, ok := findMenuItem(rows, "Open Logcat")
	if !ok || logcatTop.Disabled {
		t.Fatalf("expected enabled top-level Open Logcat item: %+v", logcatTop)
	}
	logcatTop.Run()

	if len(ran) != 2 || ran[0] != "frida:com.example.target" || ran[1] != "clear:com.example.target" {
		t.Fatalf("ran = %v, want [frida:com.example.target clear:com.example.target]", ran)
	}
	if len(logcatCalls) != 2 || logcatCalls[0] != [2]string{"device-01", "com.example.target"} || logcatCalls[1] != [2]string{"device-01", ""} {
		t.Fatalf("logcatCalls = %v", logcatCalls)
	}

	stopInApp, ok := findMenuItem(appRow.Children, "Stop Frida session")
	if !ok {
		t.Fatal("expected Stop Frida session in app submenu for running package")
	}
	stopInApp.Run()

	fridaItem, ok := findMenuItem(rows, "Frida (1 active)")
	if !ok {
		t.Fatal("expected Frida (1 active) submenu")
	}
	stopInFrida, ok := findMenuItem(fridaItem.Children, "Stop com.example.target")
	if !ok {
		t.Fatal("expected active session stop entry in Frida submenu")
	}
	stopInFrida.Run()
	if len(stoppedSessions) != 2 || stoppedSessions[0] != "f-7" || stoppedSessions[1] != "f-7" {
		t.Fatalf("stoppedSessions = %v, want [f-7 f-7]", stoppedSessions)
	}

	openFrida, ok := findMenuItem(fridaItem.Children, "Open Frida in adbq")
	if !ok {
		t.Fatal("expected Open Frida in adbq item")
	}
	openFrida.Run()
	if navigated != "frida" {
		t.Fatalf("navigated = %q, want frida", navigated)
	}
}

func TestToolbarAutoPromptsBoundProfileWhenWindowHidden(t *testing.T) {
	dev := adb.Device{ID: "usb-01", HardwareSerial: "HW-99", Model: "Test Phone", Online: true}
	prof := adb.Profile{ID: "p-1", Name: "Burp Proxy"}
	hidden := false
	autoPrompt := true
	prompted := make(chan string, 4)
	applied := make(chan string, 4)

	toolbar := &quickToolbar{
		ctx:               context.Background(),
		devices:           func() []adb.Device { return []adb.Device{dev} },
		profiles:          func() []adb.Profile { return []adb.Profile{prof} },
		boundProfile:      func(adb.Device) string { return prof.ID },
		autoPromptProfile: func() bool { return autoPrompt },
		windowHidden:      func() bool { return hidden },
		onProfilePrompted: func(k string) { prompted <- k },
		profileApply: func(p adb.Profile) toolbarAction {
			return toolbarAction{
				title: "Apply profile: " + p.Name, scope: "profile", confirm: true,
				run: func(_ context.Context, _ toolbarTarget) (toolbarOutcome, error) {
					applied <- p.ID
					return toolbarOutcome{}, nil
				},
			}
		},
		confirm: func(menubar.Dialog) (bool, error) { return true, nil },
		busy:    make(map[[2]string]bool),
	}

	// Visible window: must NOT pop up a duplicate native dialog.
	toolbar.handleDevicesChanged([]adb.Device{dev}, true)
	select {
	case got := <-applied:
		t.Fatalf("should not native-prompt while window is visible, got %q", got)
	case <-time.After(60 * time.Millisecond):
	}

	// Hide window, unplug, and plug back in → native popup fires once.
	hidden = true
	toolbar.handleDevicesChanged(nil, true)
	toolbar.handleDevicesChanged([]adb.Device{dev}, false) // bare push waits for enrichment
	select {
	case got := <-applied:
		t.Fatalf("bare non-enriched event should not prompt yet, got %q", got)
	case <-time.After(60 * time.Millisecond):
	}

	toolbar.handleDevicesChanged([]adb.Device{dev}, true)
	select {
	case key := <-prompted:
		if key != "HW-99" {
			t.Fatalf("prompted key = %q, want HW-99", key)
		}
	case <-time.After(time.Second):
		t.Fatal("expected native profile prompt notification when device connected in background")
	}
	select {
	case id := <-applied:
		if id != "p-1" {
			t.Fatalf("applied profile = %q, want p-1", id)
		}
	case <-time.After(time.Second):
		t.Fatal("expected profile apply action to run after confirmation")
	}
}

func TestToolbarAutomaticallySelectsOnlyDevice(t *testing.T) {
	devices := []adb.Device{{ID: "offline", Online: false}}
	toolbar := quickToolbar{
		ctx: context.Background(), devices: func() []adb.Device { return devices },
		history: func() []adb.FridaHistoryEntry { return nil },
	}
	rows := toolbar.menu()
	devItem, _ := findMenuItem(rows, "Device:")
	emptyApps, ok := findMenuItem(rows, "No Frida apps yet")
	if devItem.Title != "Device: No online devices" || !ok || !emptyApps.Disabled {
		t.Fatalf("expected empty device and history states, got dev=%+v empty=%+v", devItem, emptyApps)
	}
	devices = append(devices, adb.Device{ID: "online", Online: true})
	devItem, _ = findMenuItem(toolbar.menu(), "Device:")
	if got := devItem.Title; got != "Device: online" {
		t.Fatalf("device title = %q, want online device", got)
	}
}

func TestToolbarScrcpyTargetsSelectedDeviceWithoutAppHistory(t *testing.T) {
	devices := []adb.Device{{ID: "test-device", Online: true}}
	var active bool
	var ranOn string
	toolbar := quickToolbar{
		ctx: context.Background(), devices: func() []adb.Device { return devices },
		history: func() []adb.FridaHistoryEntry { return nil },
		busy:    make(map[[2]string]bool),
		deviceActions: func(_ adb.Device) []toolbarAction {
			title := "Start scrcpy"
			if active {
				title = "Stop scrcpy"
			}
			return []toolbarAction{{title: title, scope: "scrcpy", run: func(_ context.Context, target toolbarTarget) (toolbarOutcome, error) {
				ranOn = target.device.ID
				active = !active
				return toolbarOutcome{}, nil
			}}}
		},
	}
	start, ok := findMenuItem(toolbar.menu(), "Start scrcpy")
	if !ok || start.Disabled {
		t.Fatal("expected scrcpy to be available with no app history")
	}
	start.Run()
	if ranOn != "test-device" || toolbar.last.title != "Start scrcpy completed" {
		t.Fatalf("start ran on %q with result %v", ranOn, toolbar.last)
	}
	stop, ok := findMenuItem(toolbar.menu(), "Stop scrcpy")
	if !ok || stop.Disabled {
		t.Fatal("expected an action to stop the active mirror")
	}
	devices = nil
	stopAfter, _ := findMenuItem(toolbar.menu(), "Stop scrcpy")
	if !stopAfter.Disabled {
		t.Fatal("scrcpy must be disabled without an online target")
	}
	stop.Run()
	if !active || toolbar.last.title != "Stop scrcpy failed" {
		t.Fatal("a stale action ran after the device disconnected")
	}
}

func TestToolbarClearDataConfirmsTheCapturedTarget(t *testing.T) {
	for _, scenario := range []string{"cancel", "disconnect", "replace transport", "accept"} {
		t.Run(scenario, func(t *testing.T) {
			device := adb.Device{ID: "test-device", Online: true, Transport: "transport_id:1"}
			target := toolbarTarget{device: device, history: adb.FridaHistoryEntry{Package: "dev.test.app"}}
			calls := 0
			toolbar := quickToolbar{
				ctx: context.Background(), devices: func() []adb.Device { return []adb.Device{device} },
				busy: make(map[[2]string]bool),
				confirm: func(dialog menubar.Dialog) (bool, error) {
					if !dialog.Destructive || dialog.Action != "Clear data" {
						t.Fatalf("expected destructive Clear data dialog, got %+v", dialog)
					}
					if !strings.Contains(dialog.Message, "\n\nCommands\nadb -s test-device shell 'pm clear dev.test.app'") {
						t.Fatalf("confirmation dialog missing formatted Commands section: %q", dialog.Message)
					}
					switch scenario {
					case "cancel":
						return false, nil
					case "disconnect":
						device.Online = false
					case "replace transport":
						device.Transport = "transport_id:2"
					}
					return true, nil
				},
			}
			var clear toolbarAction
			for _, a := range (&App{client: adb.NewClient()}).toolbarActions() {
				if a.title == "Clear data" {
					clear = a
					break
				}
			}
			clear.run = func(_ context.Context, got toolbarTarget) (toolbarOutcome, error) {
				if got.key() != target.key() {
					t.Fatalf("clear used wrong target: %v", got.key())
				}
				calls++
				return toolbarOutcome{}, nil
			}
			toolbar.run(clear, target)
			if scenario == "accept" {
				if calls != 1 || toolbar.last.title != "Clear data completed" {
					t.Fatalf("clear calls = %d, result = %v", calls, toolbar.last)
				}
			} else if calls != 0 || toolbar.last.title == "Clear data completed" {
				t.Fatalf("clear ran after %s: %d calls, result = %v", scenario, calls, toolbar.last)
			}
		})
	}
}

func TestToolbarBlocksDuplicateActionsDuringConfirmation(t *testing.T) {
	device := adb.Device{ID: "test-device", Online: true}
	target := toolbarTarget{device: device, history: adb.FridaHistoryEntry{Package: "dev.test.app"}}
	confirming, release, done := make(chan struct{}), make(chan struct{}), make(chan struct{})
	toolbar := quickToolbar{
		ctx: context.Background(), devices: func() []adb.Device { return []adb.Device{device} },
		busy: make(map[[2]string]bool),
		confirm: func(menubar.Dialog) (bool, error) {
			close(confirming)
			<-release
			return false, nil
		},
	}
	go func() {
		defer close(done)
		toolbar.run(toolbarAction{title: "Clear data", confirm: true}, target)
	}()
	<-confirming
	run := func(context.Context, toolbarTarget) (toolbarOutcome, error) {
		t.Error("action ran with a confirmation pending")
		return toolbarOutcome{}, nil
	}
	toolbar.run(toolbarAction{title: "Launch", run: run}, target)
	invalid := target
	invalid.history.Package = "dev.test.app;echo invalid"
	toolbar.run(toolbarAction{title: "Launch", run: run}, invalid)
	close(release)
	<-done
	if !strings.HasSuffix(toolbar.last.title, "canceled") {
		t.Fatalf("confirmation result = %s", toolbar.last.title)
	}
}

func TestToolbarProfileSelectionApplyClearAndCapture(t *testing.T) {
	device := adb.Device{ID: "device-01", Model: "Test Phone", Online: true}
	saved := []adb.Profile{
		{ID: "p-proxy", Name: "Proxy + Frida"},
		{ID: "p-clean", Name: "Clean"},
	}
	bound := "p-proxy"
	var appliedID string
	var confirmedDialog menubar.Dialog
	cleared := false
	captured := false

	toolbar := quickToolbar{
		ctx:      context.Background(),
		devices:  func() []adb.Device { return []adb.Device{device} },
		profiles: func() []adb.Profile { return saved },
		boundProfile: func(d adb.Device) string {
			if d.ID == device.ID {
				return bound
			}
			return ""
		},
		profileApply: func(p adb.Profile) toolbarAction {
			return toolbarAction{
				title: "Apply profile: " + p.Name, scope: "profile",
				confirm: true, confirmTitle: fmt.Sprintf("Apply profile %q?", p.Name), confirmAction: "Apply profile",
				preview: func(_ context.Context, target toolbarTarget) (toolbarPreview, error) {
					return toolbarPreview{
						summary:  "• Set global HTTP proxy — 127.0.0.1:8080",
						commands: []string{adb.ProxyCommand(target.device.ID, "127.0.0.1:8080")},
					}, nil
				},
				run: func(_ context.Context, target toolbarTarget) (toolbarOutcome, error) {
					appliedID = p.ID
					bound = p.ID
					return toolbarOutcome{detail: "1 ok · 0 skipped · 0 failed"}, nil
				},
			}
		},
		profileClear: func(_ adb.Device) toolbarAction {
			return toolbarAction{
				title: "Clear bound profile", scope: "profile",
				run: func(_ context.Context, _ toolbarTarget) (toolbarOutcome, error) {
					bound = ""
					cleared = true
					return toolbarOutcome{detail: "No profile bound."}, nil
				},
			}
		},
		profileCapture: func(_ adb.Device) toolbarAction {
			return toolbarAction{
				title: "Capture profile from device", scope: "profile",
				run: func(_ context.Context, _ toolbarTarget) (toolbarOutcome, error) {
					captured = true
					return toolbarOutcome{detail: "Saved profile"}, nil
				},
			}
		},
		confirm: func(d menubar.Dialog) (bool, error) {
			confirmedDialog = d
			return true, nil
		},
		busy: make(map[[2]string]bool),
	}

	rows := toolbar.menu()
	profItem, ok := findMenuItem(rows, "Profile:")
	if !ok {
		t.Fatal("missing Profile submenu")
	}
	if profItem.Title != "Profile: Proxy + Frida" || profItem.Disabled {
		t.Fatalf("unexpected profile menu header: %+v", profItem)
	}
	if !profItem.Children[0].Checked || profItem.Children[1].Checked {
		t.Fatal("only the bound profile should be checked")
	}

	profItem.Children[1].Run()
	if appliedID != "p-clean" {
		t.Fatalf("appliedID = %q, want p-clean", appliedID)
	}
	if confirmedDialog.Title != `Apply profile "Clean"?` || !strings.Contains(confirmedDialog.Message, "settings put global http_proxy") {
		t.Fatalf("unexpected confirm dialog: %+v", confirmedDialog)
	}
	if toolbar.last == nil || toolbar.last.detail != "1 ok · 0 skipped · 0 failed" {
		t.Fatalf("unexpected last result after apply: %+v", toolbar.last)
	}

	profItem, _ = findMenuItem(toolbar.menu(), "Profile:")
	if profItem.Title != "Profile: Clean" {
		t.Fatalf("profile header after apply = %q, want Profile: Clean", profItem.Title)
	}

	clearItem, ok := findMenuItem(profItem.Children, "Clear bound profile")
	if !ok || clearItem.Disabled {
		t.Fatal("expected enabled Clear bound profile item")
	}
	clearItem.Run()
	if !cleared || bound != "" {
		t.Fatal("clear bound profile did not run")
	}
	profItem, _ = findMenuItem(toolbar.menu(), "Profile:")
	if profItem.Title != "Profile: None" {
		t.Fatalf("profile header after clear = %q, want Profile: None", profItem.Title)
	}
	clearItem, _ = findMenuItem(profItem.Children, "Clear bound profile")
	if !clearItem.Disabled {
		t.Fatal("Clear bound profile must be disabled when nothing is bound")
	}

	captureItem, ok := findMenuItem(profItem.Children, "Capture profile from device")
	if !ok || captureItem.Disabled {
		t.Fatal("expected enabled Capture profile from device item")
	}
	captureItem.Run()
	if !captured {
		t.Fatal("capture profile did not run")
	}
}

func TestToolbarDeviceToolsAndWiFiDisconnectGate(t *testing.T) {
	app := &App{client: adb.NewClient()}
	usb := adb.Device{ID: "usb-device-1", Online: true}
	wifi := adb.Device{ID: "192.0.2.50:5555", Online: true}

	devices := []adb.Device{usb}
	toolbar := &quickToolbar{
		ctx:     context.Background(),
		devices: func() []adb.Device { return devices },
		busy:    make(map[[2]string]bool),
	}
	toolbar.deviceTools = func(selected adb.Device, disabled bool) []menubar.Item {
		return app.toolbarDeviceTools(toolbar, selected, disabled)
	}

	tools, ok := findMenuItem(toolbar.menu(), "Device Tools")
	if !ok || tools.Disabled {
		t.Fatal("expected enabled Device Tools submenu for online USB device")
	}
	for _, sub := range []string{"Network & Proxy", "Forwards & Reverses", "Connectivity & ADB", "Power"} {
		if _, found := findMenuItem(tools.Children, sub); !found {
			t.Fatalf("missing %q submenu in Device Tools", sub)
		}
	}
	conn, _ := findMenuItem(tools.Children, "Connectivity & ADB")
	disc, ok := findMenuItem(conn.Children, "Disconnect Wi-Fi device")
	if !ok || !disc.Disabled {
		t.Fatal("Disconnect Wi-Fi device must be disabled for a USB serial")
	}

	devices = []adb.Device{wifi}
	toolbar.selected = wifi.ID
	tools, _ = findMenuItem(toolbar.menu(), "Device Tools")
	conn, _ = findMenuItem(tools.Children, "Connectivity & ADB")
	disc, _ = findMenuItem(conn.Children, "Disconnect Wi-Fi device")
	if disc.Disabled {
		t.Fatal("Disconnect Wi-Fi device should be enabled for a host:port device")
	}
}

func TestToolbarEmulatorsAvailableWithoutConnectedDevices(t *testing.T) {
	var started string
	var stopped string
	avds := []toolbarAVD{
		{Name: "AVD_API_35", Running: true, Serial: "emulator-5554"},
		{Name: "AVD_API_34", Running: false},
	}

	toolbar := &quickToolbar{
		ctx:      context.Background(),
		devices:  func() []adb.Device { return nil },
		listAVDs: func() []toolbarAVD { return avds },
		avdActions: func(avd toolbarAVD) []toolbarAction {
			acts := []toolbarAction{{
				title: "Start emulator", scope: "avd:" + avd.Name, hostOnly: true,
				run: func(_ context.Context, _ toolbarTarget) (toolbarOutcome, error) {
					started = avd.Name
					return toolbarOutcome{detail: "Started " + avd.Name, commands: []string{"emulator -avd " + avd.Name}}, nil
				},
			}}
			if avd.Running {
				acts = append(acts, toolbarAction{
					title: "Stop emulator", scope: "avd:" + avd.Name, hostOnly: true, confirm: true,
					run: func(_ context.Context, _ toolbarTarget) (toolbarOutcome, error) {
						stopped = avd.Name
						return toolbarOutcome{detail: "Stopped " + avd.Name}, nil
					},
				})
			}
			return acts
		},
		confirm: func(menubar.Dialog) (bool, error) { return true, nil },
		busy:    make(map[[2]string]bool),
	}
	toolbar.refreshAVDs()

	rows := toolbar.menu()
	emu, ok := findMenuItem(rows, "Emulators")
	if !ok || emu.Disabled {
		t.Fatal("Emulators submenu must remain accessible with no connected devices")
	}
	if !emu.Children[0].Checked || !strings.Contains(emu.Children[0].Title, "(running)") {
		t.Fatalf("running AVD should be marked: %+v", emu.Children[0])
	}
	if emu.Children[1].Checked {
		t.Fatal("stopped AVD should not be checked")
	}

	emu.Children[1].Children[0].Run()
	if started != "AVD_API_34" || toolbar.last.title != "Start emulator completed" {
		t.Fatalf("host-only AVD start failed: started=%q last=%+v", started, toolbar.last)
	}

	stopItem, ok := findMenuItem(emu.Children[0].Children, "Stop emulator")
	if !ok {
		t.Fatal("expected Stop emulator action for running AVD")
	}
	stopItem.Run()
	if stopped != "AVD_API_35" || toolbar.last.title != "Stop emulator completed" {
		t.Fatalf("host-only AVD stop failed: stopped=%q last=%+v", stopped, toolbar.last)
	}
}

func TestToolbarAutoNotifiesOnFailureAndOpenPath(t *testing.T) {
	device := adb.Device{ID: "test-device", Online: true}
	results := make(chan toolbarResult, 2)
	toolbar := &quickToolbar{
		ctx:        context.Background(),
		devices:    func() []adb.Device { return []adb.Device{device} },
		showResult: func(r toolbarResult) { results <- r },
		busy:       make(map[[2]string]bool),
	}

	// Failure always notifies so menu bar errors are never silent.
	toolbar.run(toolbarAction{
		title: "Start frida-server", scope: "frida",
		run: func(context.Context, toolbarTarget) (toolbarOutcome, error) {
			return toolbarOutcome{}, errors.New("root required")
		},
	}, toolbarTarget{device: device})

	select {
	case got := <-results:
		if got.title != "Start frida-server failed" || !strings.Contains(got.detail, "root required") {
			t.Fatalf("unexpected failure notification: %+v", got)
		}
	case <-time.After(time.Second):
		t.Fatal("expected automatic notification on action failure")
	}

	// Auto-notifying action preserves openPath for Reveal in Finder.
	toolbar.run(toolbarAction{
		title: "Take screenshot", scope: "screenshot", autoNotify: true,
		run: func(context.Context, toolbarTarget) (toolbarOutcome, error) {
			return toolbarOutcome{detail: "Saved to /tmp/shot.png", openPath: "/tmp/shot.png"}, nil
		},
	}, toolbarTarget{device: device})

	select {
	case got := <-results:
		if got.title != "Take screenshot completed" || got.openPath != "/tmp/shot.png" {
			t.Fatalf("unexpected screenshot notification: %+v", got)
		}
	case <-time.After(time.Second):
		t.Fatal("expected automatic notification for autoNotify action")
	}
}
