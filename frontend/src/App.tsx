import React, {useCallback, useEffect, useMemo, useRef, useState} from 'react';
import {adb, updater} from '../wailsjs/go/models';
import * as API from '../wailsjs/go/main/App';
import {Icon} from './icons';
import {Badge, CommandPreview, ConfirmHost, commandToast, IconBtn, Modal, PromptHost, ToastHost, showToast, promptDialog, useTheme, ThemeMode} from './ui';
import {EventsOn} from '../wailsjs/runtime/runtime';
import {StoreProvider} from './store';
import {logcatStore} from './logcatStore';
import {TasksTray} from './tasks';
import {Screen} from './types';
import markUrl from './assets/brand-mark.png';
import {SettingsModal, UpdateModal, isUpdateActionable} from './components/SettingsModal';
import {OverviewScreen} from './screens/Overview';
import {LogcatScreen} from './screens/Logcat';
import {ShellScreen} from './screens/Shell';
import {AppsScreen} from './screens/Apps';
import {FilesScreen} from './screens/Files';
import {ForwardsScreen} from './screens/Forwards';
import {FridaScreen} from './screens/Frida';
import {NetworkScreen} from './screens/Network';
import {CaptureScreen} from './screens/Capture';
import {IptablesScreen} from './screens/Iptables';
import {ProcessesScreen} from './screens/Processes';
import {EmulatorsScreen} from './screens/Emulators';
import {ProfileSelector, ProfileEditor, ApplyConfirm, PastDevices, deviceKey} from './screens/Profiles';
import {deviceKey as cacheKey, getCached, prefetchData, useDeviceData} from './cache';
import {useScrcpyActive, useScrcpyAvailable} from './lib/scrcpy';

// prefetchDeviceData warms the shared cache when a device appears online, so
// opening a screen is instant even the first time. Keys/shapes MUST match what
// each screen reads via useDeviceData.
//
// Kept deliberately small. Warming everything meant a burst of roughly thirty
// `adb shell` processes the moment a device was plugged in, all at once — and
// adb serialises badly under that load: forty concurrent shells against a
// physical device took over three minutes to drain, against ~55ms each when issued
// one at a time. A plug-in storm is not free just because it is short; it is
// the worst possible moment to saturate the transport, because that is when the
// user is waiting for the first screen to paint.
//
// So only the two cheap reads are warmed. GetNetworkInfo (five to seven round
// trips) and the iptables probe are left to their screens, which now cache the
// results for minutes anyway.
function prefetchDeviceData(d: adb.Device) {
  const id = d.id;
  prefetchData(cacheKey('forwards', id), async () => {
    const [f, r] = await Promise.all([API.ListForwards(id), API.ListReverses(id)]);
    return {fwd: f || [], rev: r || []};
  });
  prefetchData(cacheKey('storage', id, 'stats'), () => API.GetStats(id));
}

// The installed package list changes only when adbq installs or uninstalls
// something — and it invalidates the cache when it does (see app_invalidate.go),
// so this is a backstop for changes made outside adbq rather than the mechanism
// that keeps the list correct. `pm list packages` is slow enough that a short
// TTL here was costing a device call per screen change for nothing.
export const APPS_STALE_MS = 10 * 60_000;

const DEFAULT_PREFS = new adb.AppPreferences({
  checkUpdates: true,
  includePrereleases: true,
  skippedVersion: '',
  themeMode: 'system',
  accentColor: '#a07cf7',
  uiTextSize: 'default',
  monoFontSize: 12,
  sidebarCompact: false,
  sidebarShowCounts: true,
  autoPromptProfile: true,
  logcatDefaultShowSystem: false,
  logcatDefaultCollapse: true,
  logcatMaxLines: 5000,
  screenshotDir: '',
});

const IDLE_UPDATE_STATE = new updater.State({
  status: 'idle',
  currentVersion: '',
  skippedVersion: '',
});

const UI_SIZE_ORDER = ['compact', 'default', 'comfortable'] as const;

function applyTypographyPrefs(uiTextSize: string, monoFontSize: number) {
  const root = document.documentElement;
  root.setAttribute('data-ui-size', uiTextSize || 'default');
  root.style.setProperty('--mono-font-size', `${monoFontSize || 12}px`);
}

// ErrorBoundary keeps a render crash from blanking the whole window (a black
// screen with no recourse). It shows the error and a Reload affordance instead.
// The JS stack is minified in a release build and names nothing useful, so we
// keep React's component stack too — that one survives minification and points
// straight at the component that threw.
class ErrorBoundary extends React.Component<{children: React.ReactNode}, {error: Error | null; where: string}> {
  constructor(props: {children: React.ReactNode}) { super(props); this.state = {error: null, where: ''}; }
  static getDerivedStateFromError(error: Error) { return {error}; }
  componentDidCatch(error: Error, info: React.ErrorInfo) {
    console.error('UI crash:', error, info);
    this.setState({where: info.componentStack || ''});
  }
  render() {
    if (this.state.error) {
      const err = this.state.error;
      const report = [
        String(err?.message || err),
        '',
        String(err?.stack || ''),
        '',
        'Component stack:' + (this.state.where || ' (unavailable)'),
      ].join('\n');
      // The first "at X" line of the component stack is the failing component.
      const culprit = (this.state.where.match(/\s*at\s+(\w+)/) || [])[1];
      return (
        <div style={{padding: 40, maxWidth: 640, color: 'var(--text)'}}>
          <h2 style={{marginTop: 0}}>Something went wrong{culprit ? ` in ${culprit}` : ''}</h2>
          <pre style={{whiteSpace: 'pre-wrap', wordBreak: 'break-word', color: 'var(--err)', fontSize: 12, background: 'var(--bg-inset)', padding: 12, borderRadius: 6, maxHeight: 260, overflow: 'auto'}}>
            {report}
          </pre>
          <div style={{display: 'flex', gap: 8, marginTop: 14}}>
            <button className='btn primary' onClick={() => window.location.reload()}>Reload</button>
            <button className='btn' onClick={() => navigator.clipboard?.writeText(report)}>Copy report</button>
            <button className='btn' onClick={() => this.setState({error: null, where: ''})}>Dismiss</button>
          </div>
        </div>
      );
    }
    return this.props.children;
  }
}

export default function App() {
  return (
    <StoreProvider>
      <ErrorBoundary>
        <AppInner/>
      </ErrorBoundary>
    </StoreProvider>
  );
}

// Screens that describe this computer rather than an attached device. They stay
// reachable with nothing plugged in — otherwise the one screen that can start an
// emulator would be hidden behind having a device already.
const HOST_SCREENS: Screen[] = ['emulators'];

function AppInner() {
  const {mode: themeMode, setMode: setTheme, theme, accent, setAccent} = useTheme();
  const [prefs, setPrefs] = useState<adb.AppPreferences>(() => new adb.AppPreferences({
    ...DEFAULT_PREFS,
    themeMode,
    accentColor: accent,
    uiTextSize: localStorage.getItem('adbq.uiSize') || 'default',
    monoFontSize: parseInt(localStorage.getItem('adbq.monoSize') || '12', 10) || 12,
  }));
  const [updateState, setUpdateState] = useState<updater.State>(IDLE_UPDATE_STATE);
  const [devices, setDevices] = useState<adb.Device[]>([]);
  const [activeId, setActiveId] = useState<string>('');
  const [screen, setScreen] = useState<Screen>('overview');
  const [settingsOpen, setSettingsOpen] = useState(false);
  const [updateOpen, setUpdateOpen] = useState(false);
  const [connectOpen, setConnectOpen] = useState(false);
  const [connectAddr, setConnectAddr] = useState('192.0.2.10:5555');

  const applyPrefsSideEffects = useCallback((p: adb.AppPreferences) => {
    setTheme((p.themeMode as ThemeMode) || 'system');
    setAccent(p.accentColor || '#a07cf7');
    applyTypographyPrefs(p.uiTextSize, p.monoFontSize);
    localStorage.setItem('adbq.uiSize', p.uiTextSize);
    localStorage.setItem('adbq.monoSize', String(p.monoFontSize));
    localStorage.setItem('adbq.logcatCollapse', String(p.logcatDefaultCollapse));
    logcatStore.configure({maxLines: p.logcatMaxLines, defaultShowSystem: p.logcatDefaultShowSystem});
  }, [setTheme, setAccent]);

  const updatePrefs = useCallback((patch: Partial<adb.AppPreferences>) => {
    setPrefs(prev => {
      const next = new adb.AppPreferences({...prev, ...patch});
      applyPrefsSideEffects(next);
      API.SaveAppPreferences(next)
        .then(saved => { if (saved) setPrefs(saved); })
        .catch(e => showToast({title: 'Could not save settings', body: String(e), kind: 'err'}));
      return next;
    });
  }, [applyPrefsSideEffects]);

  const resetPrefs = useCallback(() => {
    API.ResetAppPreferences()
      .then(saved => {
        setPrefs(saved);
        applyPrefsSideEffects(saved);
        showToast({title: 'Settings restored to defaults', kind: 'ok'});
      })
      .catch(e => showToast({title: 'Could not reset settings', body: String(e), kind: 'err'}));
  }, [applyPrefsSideEffects]);

  // Load persisted preferences and software update status on launch.
  useEffect(() => {
    applyTypographyPrefs(prefs.uiTextSize, prefs.monoFontSize);
    API.GetAppPreferences()
      .then(saved => {
        if (!saved) return;
        setPrefs(saved);
        applyPrefsSideEffects(saved);
      })
      .catch(() => {});
    API.GetUpdateState().then(st => { if (st) setUpdateState(st); }).catch(() => {});
    const offUpd = EventsOn('update:state', (st: updater.State) => { if (st) setUpdateState(st); });
    const offOpenUpd = EventsOn('ui:open-updates', () => setUpdateOpen(true));
    const offNav = EventsOn('ui:navigate', (payload: string | {screen?: string; serial?: string; pkg?: string}) => {
      const valid: Screen[] = ['overview', 'logcat', 'shell', 'processes', 'apps', 'files', 'frida', 'forwards', 'network', 'capture', 'iptables', 'emulators'];
      const target = typeof payload === 'string' ? payload : (payload?.screen || '');
      if (typeof payload === 'object' && payload) {
        if (payload.serial) setActiveId(payload.serial);
        if (target === 'logcat' && payload.serial && payload.pkg) {
          logcatStore.setFilter(payload.serial, payload.pkg);
        }
      }
      if (valid.includes(target as Screen)) setScreen(target as Screen);
    });
    return () => { offUpd(); offOpenUpd(); offNav(); };
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, []);

  // ─── Device profiles ──────────────────────────────────────────────────────
  const [profilesVersion, setProfilesVersion] = useState(0);
  const [editor, setEditor] = useState<{profile: adb.Profile | null} | null>(null);
  const [pastOpen, setPastOpen] = useState(false);
  // FIFO queue of pending apply prompts; the head is the one shown. A queue (vs
  // a single value) prevents two devices reconnecting at once from clobbering
  // each other's prompt.
  const [applyQueue, setApplyQueue] = useState<{serial: string; profileId: string; key: string}[]>([]);
  const apply = applyQueue[0] || null;
  const prevOnline = useRef<Record<string, boolean>>({});
  const knownIds = useRef<string[]>([]);
  const pendingApply = useRef<Set<string>>(new Set());

  const bump = () => setProfilesVersion(v => v + 1);
  const enqueueApply = useCallback((serial: string, profileId: string, key: string) => {
    setApplyQueue(q => q.some(e => e.key === key) ? q : [...q, {serial, profileId, key}]);
  }, []);
  const dequeueApply = useCallback(() => {
    setApplyQueue(q => {
      if (q.length) pendingApply.current.delete(q[0].key);
      return q.slice(1);
    });
  }, []);
  const switchProfile = useCallback((serial: string, profileId: string) => {
    const dev = devices.find(d => d.id === serial);
    const key = deviceKey(dev) || serial;
    API.BindDeviceProfile(serial, profileId).then(bump).catch(() => {});
    enqueueApply(serial, profileId, key);
  }, [devices, enqueueApply]);
  const captureProfile = useCallback((serial: string, suggested: string) => {
    promptDialog({title: 'Capture profile from device', label: 'Profile name', defaultValue: suggested})
      .then(name => {
        if (!name) return;
        API.CaptureProfileFromDevice(serial, name)
          .then(p => { bump(); setEditor({profile: p}); showToast({title: 'Captured current settings', kind: 'ok'}); })
          .catch(e => showToast({title: 'Capture failed', body: String(e), kind: 'err'}));
      });
  }, []);

  // applyDevices installs a device list, whatever produced it.
  const applyDevices = useCallback((devs: adb.Device[] | null) => {
    const list = devs || [];
    // Free the logcat buffer and the backend feed of any device that has gone
    // away. Otherwise an unplugged phone keeps an adb process and a periodic
    // on-device poll alive, plus its ring buffer, for the rest of the session.
    // Tracked in a ref rather than inside the state updater, which React may
    // run more than once.
    for (const id of knownIds.current) {
      if (!list.some(d => d.id === id)) logcatStore.release(id);
    }
    knownIds.current = list.map(d => d.id);
    setDevices(list);
    setActiveId(prev => prev && list.some(d => d.id === prev) ? prev : (list[0]?.id || ''));
  }, []);

  const reload = useCallback(() => {
    API.ListDevices()
      .then(applyDevices)
      .catch(e => {
        // Don't spam the user with toasts when the device transiently goes
        // offline (usb replug, screen sleep). Just leave the list as-is.
        const msg = String(e);
        if (!msg.includes('device offline') && !msg.includes('not found')) {
          // eslint-disable-next-line no-console
          console.warn('ListDevices error:', msg);
        }
      });
  }, [applyDevices]);

  // Global handler for stray API rejections — keeps the UI alive instead of
  // bubbling to the React error boundary when a device drops.
  useEffect(() => {
    const onRej = (e: PromiseRejectionEvent) => {
      const msg = String(e.reason || '');
      // Only swallow adb *transport* drops so the UI stays alive when a device
      // disconnects. A bare "not found" must NOT be swallowed — that hides real
      // feature errors like "iptables not found" that screens should surface.
      if (msg.includes('device offline') || /device( '[^']*')? not found/.test(msg) || msg.includes('connection closed')) {
        e.preventDefault();
      }
    };
    window.addEventListener('unhandledrejection', onRej);
    return () => window.removeEventListener('unhandledrejection', onRej);
  }, []);
  // The device list is pushed, not polled. The adb server tells the backend the
  // instant a transport appears or goes away, and the backend forwards that
  // here — so a plugged-in phone shows up immediately instead of up to five
  // seconds later, and an idle app asks adb nothing at all.
  //
  // No timer here as a safety net: the backend owns the fallback (it polls when
  // the push subscription is down) and emits the same event either way. Two
  // independent fallbacks would double the work in exactly the degraded case
  // they exist for.
  useEffect(() => {
    reload();
    return EventsOn('devices:changed', (devs: adb.Device[]) => applyDevices(devs));
  }, [reload, applyDevices]);

  // Keep the titlebar ProfileSelector in sync when a profile is applied, bound,
  // cleared, or captured from the macOS menu bar. Also suppress duplicate in-app
  // modals when the background macOS popup already prompted for a device key.
  useEffect(() => {
    const offChanged = EventsOn('profiles:changed', () => setProfilesVersion(v => v + 1));
    const offPrompted = EventsOn('profiles:prompted', (key: string) => {
      if (!key) return;
      prevOnline.current[key] = true;
      pendingApply.current.delete(key);
      setApplyQueue(q => q.filter(e => e.key !== key));
    });
    return () => { offChanged(); offPrompted(); };
  }, []);

  // Profile auto-apply: whenever a device becomes available (plugged in,
  // reconnected, or already connected when the app opened), if it has a bound
  // profile, prompt to apply it (confirm-first — never silent, always
  // dismissable). `was !== true` = "wasn't already known-online", covering a
  // freshly plugged device (first appearance `undefined`) as well as a
  // reconnect (`false`); the steady state (`true`) is left alone.
  useEffect(() => {
    for (const d of devices) {
      const key = deviceKey(d);
      const was = prevOnline.current[key];
      // Record the device only on first sight or an online-state change, not on
      // every 5s poll (each call writes devices.json).
      if (was === undefined || was !== d.online) {
        API.RegisterDevice(d).catch(() => {});
      }
      if (d.online && was !== true) {
        // Warm the cacheable screens for an instant open later.
        prefetchDeviceData(d);
        // Prompt to apply the bound profile, if enabled in settings.
        if (prefs.autoPromptProfile && !pendingApply.current.has(key)) {
          pendingApply.current.add(key);
          API.LookupDeviceProfile(key)
            .then(pid => {
              if (pid) enqueueApply(d.id, pid, key);
              else pendingApply.current.delete(key);
            })
            .catch(() => pendingApply.current.delete(key));
        }
      }
      prevOnline.current[key] = d.online;
    }
  }, [devices, enqueueApply, prefs.autoPromptProfile]);

  const device = useMemo(() => devices.find(d => d.id === activeId) || devices[0], [devices, activeId]);

  // Sidebar badge counts. These come out of the shared cache rather than their
  // own fetches: the previous version re-ran ListApps and ListForwards on every
  // screen change, uncached, for two numbers — and `pm list packages` is one of
  // the slowest calls adbq makes. The Apps and Forwards screens already populate
  // these exact keys, and the backend invalidates them on install/uninstall and
  // on forward changes, so the badges stay correct without asking again.
  const appsCount = useDeviceData(
    device?.id ? cacheKey('apps', device.id, 'user') : null,
    () => API.ListApps(device!.id, true),
    {staleMs: APPS_STALE_MS},
  ).data?.length ?? 0;
  const forwardsData = getCached<{fwd: unknown[]; rev: unknown[]}>(
    device?.id ? cacheKey('forwards', device.id) : '');
  const forwardsCount = (forwardsData?.fwd?.length ?? 0) + (forwardsData?.rev?.length ?? 0);

  // Global keyboard shortcuts:
  //   Cmd/Ctrl+1..9  → device screens; Cmd/Ctrl+0 → Emulators
  //   Cmd/Ctrl+,     → Settings
  //   Alt+Cmd+=/−/0  → step / reset interface text size
  useEffect(() => {
    const order: Screen[] = [
      'overview', 'logcat', 'shell', 'processes', 'apps',
      'files', 'frida', 'forwards', 'network',
    ];
    const onKey = (e: KeyboardEvent) => {
      if (!(e.metaKey || e.ctrlKey)) return;
      if (e.altKey && !e.shiftKey) {
        if (e.key === '=' || e.key === '+' || e.key === '-' || e.key === '0') {
          e.preventDefault();
          const curIdx = Math.max(0, UI_SIZE_ORDER.indexOf(prefs.uiTextSize as any));
          let nextIdx = curIdx;
          if (e.key === '0') nextIdx = 1;
          else if (e.key === '-' ) nextIdx = Math.max(0, curIdx - 1);
          else nextIdx = Math.min(UI_SIZE_ORDER.length - 1, curIdx + 1);
          updatePrefs({uiTextSize: UI_SIZE_ORDER[nextIdx]});
        }
        return;
      }
      if (e.altKey || e.shiftKey) return;
      if (e.key === ',') {
        e.preventDefault();
        setSettingsOpen(true);
        return;
      }
      if (e.key === '0') {
        e.preventDefault();
        setScreen('emulators');
        return;
      }
      const n = parseInt(e.key, 10);
      if (Number.isNaN(n) || n < 1 || n > order.length) return;
      const target = order[n - 1];
      if (!target) return;
      e.preventDefault();
      setScreen(target);
    };
    window.addEventListener('keydown', onKey);
    return () => window.removeEventListener('keydown', onKey);
  }, [prefs.uiTextSize, updatePrefs]);

  const ScreenComp = {
    overview:   OverviewScreen,
    logcat:     LogcatScreen,
    shell:      ShellScreen,
    apps:       AppsScreen,
    files:      FilesScreen,
    forwards:   ForwardsScreen,
    frida:      FridaScreen,
    network:    NetworkScreen,
    capture:    CaptureScreen,
    iptables:   IptablesScreen,
    processes:  ProcessesScreen,
    emulators:  EmulatorsScreen,
  }[screen];

  return (
    <div className='app'>
      <Titlebar theme={theme}
                setTheme={m => updatePrefs({themeMode: m})}
                onOpenSettings={() => setSettingsOpen(true)}
                onOpenUpdates={() => setUpdateOpen(true)}
                updateState={updateState}
                themeMode={themeMode}
                profileSelector={
                  <ProfileSelector device={device} refreshKey={profilesVersion}
                                   onSwitch={switchProfile}
                                   onEdit={p => setEditor({profile: p})}
                                   onNew={() => setEditor({profile: null})}
                                   onCapture={() => device && captureProfile(device.id, (device.model || 'Device') + ' profile')}
                                   onManage={() => setPastOpen(true)}/>
                }/>
      <DeviceTabs devices={devices} activeId={activeId} onSelect={setActiveId}
                  onAdd={() => setConnectOpen(true)}
                  onClose={(id) => API.DisconnectDevice(id).then(async () => {
                    // Only a network device has something to disconnect; a USB
                    // one just drops out of the list, and claiming a command ran
                    // would be a small lie.
                    if (id.includes(':')) {
                      const c = await API.ConnectCommands(id).catch(() => null);
                      showToast({title: 'Disconnected', body: id, kind: 'ok', mono: true, actions: commandToast(c?.disconnect)});
                    }
                    reload();
                  })}/>
      <Sidebar device={device} screen={screen} setScreen={setScreen}
               counts={{apps: appsCount, forwards: forwardsCount}}
               compact={prefs.sidebarCompact}
               showCounts={prefs.sidebarShowCounts}/>
      <main className='main'>
        {device || HOST_SCREENS.includes(screen)
          ? <ScreenComp device={device as adb.Device} setScreen={setScreen as any}/>
          : <div style={{padding: 40, textAlign: 'center'}}>
              <img src={markUrl} alt='' width={72} height={72} style={{opacity: .9, marginBottom: 12}}/>
              <div style={{fontSize: 16, marginBottom: 6}}>No devices connected</div>
              <div className='muted' style={{marginBottom: 14}}>Plug in a USB device, connect over Wi-Fi, or start an emulator.</div>
              <div style={{display: 'flex', gap: 6, justifyContent: 'center'}}>
                <button className='btn primary' onClick={() => setConnectOpen(true)}><Icon.Plus/>Connect</button>
                <button className='btn' onClick={() => setScreen('emulators')}><Icon.Phone/>Emulators</button>
              </div>
            </div>}
      </main>

      <SettingsModal open={settingsOpen} onClose={() => setSettingsOpen(false)}
                     prefs={prefs} onUpdatePrefs={updatePrefs} onResetPrefs={resetPrefs}
                     updateState={updateState} onOpenUpdates={() => { setSettingsOpen(false); setUpdateOpen(true); }}/>
      <UpdateModal open={updateOpen} onClose={() => setUpdateOpen(false)}
                   state={updateState} prefs={prefs} onUpdatePrefs={updatePrefs}/>

      <Modal open={connectOpen} onClose={() => setConnectOpen(false)} title='Connect over Wi-Fi'
             footer={<>
               <button className='btn' onClick={() => setConnectOpen(false)}>Cancel</button>
               <button className='btn primary' onClick={() =>
                 API.ConnectTCP(connectAddr).then(o => { showToast({title: 'adb connect', body: o, kind: 'ok', mono: true}); setConnectOpen(false); reload(); })
                   .catch(e => showToast({title: 'Connect failed', body: String(e), kind: 'err'}))}>
                 Connect
               </button>
             </>}>
        <div className='field'>
          <label>Address</label>
          <input className='input mono' value={connectAddr} onChange={e => setConnectAddr(e.target.value)} placeholder='192.0.2.10:5555'/>
          <ConnectCommand addr={connectAddr}/>
        </div>
        <div className='muted' style={{marginTop: 10, fontSize: 11}}>
          Device must already be paired (developer options → Wireless debugging) or have ADB over network enabled.
        </div>
      </Modal>

      {editor && (
        <ProfileEditor initial={editor.profile} device={device}
                       onClose={() => setEditor(null)}
                       onSaved={bump}/>
      )}
      {apply && (
        <ApplyConfirm key={apply.key} serial={apply.serial} profileId={apply.profileId}
                      reload={reload}
                      onApplied={bump}
                      onClose={dequeueApply}/>
      )}
      {pastOpen && (
        <PastDevices onClose={() => setPastOpen(false)}
                     onApply={(serial, profileId) => {
                       const k = deviceKey(devices.find(d => d.id === serial)) || serial;
                       enqueueApply(serial, profileId, k);
                     }}/>
      )}

      <ToastHost/>
      <ConfirmHost/>
      <PromptHost/>
      <TasksTray/>
    </div>
  );
}

function Titlebar({
  theme, setTheme, themeMode, onOpenSettings, onOpenUpdates, updateState, profileSelector,
}: {
  theme: string;
  themeMode: ThemeMode;
  setTheme: (t: ThemeMode) => void;
  onOpenSettings: () => void;
  onOpenUpdates: () => void;
  updateState: updater.State;
  profileSelector?: React.ReactNode;
}) {
  const [v, setV] = useState('');
  useEffect(() => { API.Version().then(setV).catch(() => {}); }, []);
  const actionable = isUpdateActionable(updateState);
  return (
    <div className='titlebar'>
      <div className='brand'><img src={markUrl} alt='' width={18} height={18} className='brand-mark'/>adbq</div>
      <span className='meta-line muted'>ADB Manager</span>
      {v && <span className='mono subtle' style={{fontSize: 10.5, marginLeft: 6}}>{v}</span>}
      {actionable && updateState.latest && (
        <button className='update-pill' onClick={onOpenUpdates} title={`New release ${updateState.latest.tag} is available`}>
          <Icon.Download width={11} height={11}/>
          <span>Update {updateState.latest.tag}</span>
        </button>
      )}
      <div className='titlebar-spacer'/>
      {profileSelector}
      <IconBtn title={`Theme: ${themeMode}`} onClick={() => setTheme(themeMode === 'dark' ? 'light' : themeMode === 'light' ? 'system' : 'dark')}>
        {theme === 'dark' ? <Icon.Moon width={14} height={14}/> : <Icon.Sun width={14} height={14}/>}
      </IconBtn>
      <IconBtn title='Settings (⌘,)' onClick={onOpenSettings}><Icon.Settings width={14} height={14}/></IconBtn>
    </div>
  );
}

function ScrcpyButton({serial}: {serial: string}) {
  const active = useScrcpyActive(serial);
  const available = useScrcpyAvailable();
  if (!available) return null;
  return (
    <button className={`iconbtn${active ? ' active' : ''}`} title={active ? 'Stop scrcpy mirror' : 'Mirror screen with scrcpy'}
            onClick={(e) => {
              e.stopPropagation();
              if (active) { API.StopScrcpy(serial).catch(() => {}); }
              else        { API.StartScrcpy(serial).catch(err => showToast({title: 'scrcpy failed', body: String(err), kind: 'err'})); }
            }}>
      <Icon.Monitor width={13} height={13}/>
    </button>
  );
}

function DeviceTabs({devices, activeId, onSelect, onClose, onAdd}:{devices: adb.Device[]; activeId: string; onSelect:(id:string)=>void; onClose:(id:string)=>void; onAdd:()=>void}) {
  return (
    <div className='devicetabs'>
      {devices.map(d => (
        <div key={d.id} className={`devicetab${d.id === activeId ? ' active' : ''}`} onClick={() => onSelect(d.id)}>
          <span className={`led ${d.online ? 'online' : d.state === 'unauthorized' ? 'unauth' : 'offline'}`}/>
          <span className='col'>
            <div className='name'>{d.label || d.model || d.id}</div>
            <div className='sub'>{d.via} · {d.id}</div>
          </span>
          {d.online && d.id === activeId && <ScrcpyButton serial={d.id}/>}
          {d.via === 'Wi-Fi' && (
            <span className='x' onClick={(e) => { e.stopPropagation(); onClose(d.id); }}><Icon.X width={11} height={11}/></span>
          )}
        </div>
      ))}
      <div className='devicetab add' onClick={onAdd}><Icon.Plus width={13} height={13}/>Connect</div>
    </div>
  );
}

function Sidebar({device, screen, setScreen, counts, compact, showCounts}:{device?: adb.Device; screen: Screen; setScreen: (s: Screen) => void; counts: {forwards: number; apps: number}; compact: boolean; showCounts: boolean}) {
  const items: {key: Screen; label: string; icon: React.ReactNode; count?: number}[] = [
    {key: 'overview',   label: 'Overview',  icon: <Icon.Activity/>},
    {key: 'logcat',     label: 'Logcat',    icon: <Icon.Monitor/>},
    {key: 'shell',      label: 'Shell',     icon: <Icon.Terminal/>},
    {key: 'processes',  label: 'Processes', icon: <Icon.Cpu/>},
    {key: 'apps',       label: 'Apps',         icon: <Icon.Grid/>, count: counts.apps},
    {key: 'files',      label: 'Files',        icon: <Icon.Folder/>},
    {key: 'frida',      label: 'Frida',        icon: <Icon.Zap/>},
    {key: 'forwards',   label: 'ADB Forwards', icon: <Icon.Arrows/>, count: counts.forwards},
    {key: 'network',    label: 'Network',      icon: <Icon.Wifi/>},
    {key: 'capture',    label: 'Capture',      icon: <Icon.Globe/>},
    {key: 'iptables',   label: 'iptables',     icon: <Icon.Shield/>},
  ];
  return (
    <aside className='sidebar'>
      {device && (
        <div className={`devicecard${compact ? ' compact' : ''}`}>
          <div className='model'>
            <span>{device.label || device.model || 'Device'}</span>
            {device.root ? <Badge kind='accent'>root</Badge> : <Badge>user</Badge>}
          </div>
          <div className='serial'>{device.id}</div>
          {!compact && (
            <div className='badges'>
              <Badge>{device.via}</Badge>
              {device.androidVersion && <Badge>Android {device.androidVersion}</Badge>}
              {device.online ? <Badge kind='ok'><span className='dot'/>online</Badge> : <Badge kind='warn'>offline</Badge>}
            </div>
          )}
        </div>
      )}
      <div className='group'>
        <div className='label'>Device</div>
        {items.map(it => (
          <div key={it.key} className={`nav${screen === it.key ? ' active' : ''}`} onClick={() => setScreen(it.key)}>
            <span className='icon'>{it.icon}</span>
            <span>{it.label}</span>
            {showCounts && it.count !== undefined && it.count > 0 && <span className='count'>{it.count}</span>}
          </div>
        ))}
      </div>
      <div className='group host'>
        <div className='label'>Host</div>
        <div className={`nav${screen === 'emulators' ? ' active' : ''}`} onClick={() => setScreen('emulators')}>
          <span className='icon'><Icon.Phone/></span>
          <span>Emulators</span>
        </div>
      </div>
      <div className='footer'>
        <span>adbq · {import.meta.env.MODE}</span>
      </div>
    </aside>
  );
}

// ConnectCommand shows the `adb connect` the dialog will run, live as the
// address is typed. From Go like every other command (CLAUDE.md §4.1).
function ConnectCommand({addr}: {addr: string}) {
  const [cmds, setCmds] = useState<string[]>([]);
  useEffect(() => {
    let live = true;
    if (!addr.trim()) { setCmds([]); return; }
    API.ConnectCommands(addr.trim())
      .then(c => { if (live) setCmds(c.connect ?? []); })
      .catch(() => { if (live) setCmds([]); });
    return () => { live = false; };
  }, [addr]);
  return <CommandPreview commands={cmds} defaultOpen/>;
}
