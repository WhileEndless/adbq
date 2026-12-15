import React, {useCallback, useEffect, useMemo, useState} from 'react';
import {adb, updater} from '../../wailsjs/go/models';
import * as API from '../../wailsjs/go/main/App';
import {EventsOn} from '../../wailsjs/runtime/runtime';
import {Icon} from '../icons';
import {Badge, CodeBlock, Modal, Switch, confirmDialog, showToast, ThemeMode} from '../ui';
import {invalidateJadxInfo, jadxInfo} from '../lib/jadx';
import {usePoll} from '../lib/poll';
import markUrl from '../assets/brand-mark.png';

export const ACCENT_PALETTE: {hex: string; name: string}[] = [
  {hex: '#a07cf7', name: 'Violet'},
  {hex: '#7aa2ff', name: 'Blue'},
  {hex: '#4cc9e0', name: 'Cyan'},
  {hex: '#5ed29a', name: 'Mint'},
  {hex: '#e9b454', name: 'Amber'},
  {hex: '#f0875b', name: 'Coral'},
  {hex: '#ec6a73', name: 'Rose'},
  {hex: '#c5a3ff', name: 'Lavender'},
];

const LOGCAT_BUFFER_SIZES = [2000, 5000, 10000, 20000];

const REPO_URL = 'https://github.com/WhileEndless/adbq';
const ISSUES_URL = 'https://github.com/WhileEndless/adbq/issues';

type SettingsTab = 'general' | 'appearance' | 'logcat' | 'tools' | 'diagnostics';

interface SearchEntry {
  tab: SettingsTab;
  tabLabel: string;
  title: string;
  detail: string;
  keywords: string;
}

const SEARCH_ENTRIES: SearchEntry[] = [
  {tab: 'general', tabLabel: 'General', title: 'Software updates', detail: 'Automatic update checks, beta channel, release notes and version skip', keywords: 'update check daily beta prerelease release github version'},
  {tab: 'general', tabLabel: 'General', title: 'Profile auto-prompt', detail: 'Ask to apply the bound profile when a known device connects', keywords: 'profile connect prompt auto apply'},
  {tab: 'general', tabLabel: 'General', title: 'Default screenshot folder', detail: 'Where screenshots from overview and the menu bar are saved', keywords: 'screenshot folder directory pictures path'},
  {tab: 'general', tabLabel: 'General', title: 'Restore defaults', detail: 'Reset visual, logcat and update preferences to defaults', keywords: 'reset restore defaults factory'},
  {tab: 'appearance', tabLabel: 'Appearance', title: 'Theme & accent color', detail: 'Light, dark or system appearance and accent palette', keywords: 'theme dark light system accent color palette'},
  {tab: 'appearance', tabLabel: 'Appearance', title: 'Interface & code text size', detail: 'Compact, default or comfortable UI scale and monospace font size', keywords: 'font size scale compact comfortable mono text zoom'},
  {tab: 'appearance', tabLabel: 'Appearance', title: 'Sidebar layout', detail: 'Compact device card and badge counts in navigation', keywords: 'sidebar compact counts badges navigation'},
  {tab: 'logcat', tabLabel: 'Logcat', title: 'Default logcat filters', detail: 'System log visibility and repeat collapsing on newly opened logs', keywords: 'logcat system logs collapse repeats filter'},
  {tab: 'logcat', tabLabel: 'Logcat', title: 'Logcat buffer capacity', detail: 'Maximum number of lines kept in memory per device', keywords: 'logcat buffer lines memory ring limit'},
  {tab: 'tools', tabLabel: 'Tools & SDK', title: 'ADB executable & Android SDK', detail: 'Override adb binary path and Android SDK root directory', keywords: 'adb binary path android sdk root emulator'},
  {tab: 'tools', tabLabel: 'Tools & SDK', title: 'jadx decompiler & Java', detail: 'Download, verify, update or point to your own jadx and Java runtime', keywords: 'jadx java decompiler apk staged'},
  {tab: 'diagnostics', tabLabel: 'Diagnostics', title: 'ADB process load', detail: 'Spawns per second, active streams, device tracking mode and busiest commands', keywords: 'adb load spawns performance diagnostics tracking poll push'},
];

const TABS: {id: SettingsTab; label: string; icon: React.ReactNode}[] = [
  {id: 'general', label: 'General', icon: <Icon.Settings width={13} height={13}/>},
  {id: 'appearance', label: 'Appearance', icon: <Icon.Sun width={13} height={13}/>},
  {id: 'logcat', label: 'Logcat', icon: <Icon.Monitor width={13} height={13}/>},
  {id: 'tools', label: 'Tools & SDK', icon: <Icon.Terminal width={13} height={13}/>},
  {id: 'diagnostics', label: 'Diagnostics', icon: <Icon.Activity width={13} height={13}/>},
];

export function SettingsModal({
  open, onClose, prefs, onUpdatePrefs, onResetPrefs, updateState, onOpenUpdates,
}: {
  open: boolean;
  onClose: () => void;
  prefs: adb.AppPreferences;
  onUpdatePrefs: (patch: Partial<adb.AppPreferences>) => void;
  onResetPrefs: () => void;
  updateState: updater.State;
  onOpenUpdates: () => void;
}) {
  const [tab, setTab] = useState<SettingsTab>('general');
  const [search, setSearch] = useState('');
  const [appVersion, setAppVersion] = useState('');

  useEffect(() => {
    if (!open) return;
    API.Version().then(setAppVersion).catch(() => {});
  }, [open]);

  const trimmed = search.trim().toLowerCase();
  const matches = useMemo(() => {
    if (!trimmed) return [];
    return SEARCH_ENTRIES.filter(e =>
      `${e.title} ${e.detail} ${e.tabLabel} ${e.keywords}`.toLowerCase().includes(trimmed));
  }, [trimmed]);

  return (
    <Modal open={open} onClose={onClose} title='Settings' width={680}
           footer={<button className='btn primary' onClick={onClose}>Done</button>}>
      <div className='settings-shell'>
        <div className='settings-search-row'>
          <span className='search-wrap' style={{flex: 1}}>
            <Icon.Search width={13} height={13}/>
            <input className='input search' value={search} onChange={e => setSearch(e.target.value)}
                   placeholder='Search settings…' aria-label='Search all settings'/>
          </span>
          {search && <button className='btn sm' onClick={() => setSearch('')}>Clear</button>}
        </div>

        {trimmed ? (
          <div className='settings-search-results'>
            {matches.length === 0 ? (
              <div className='muted' style={{padding: 24, textAlign: 'center'}}>
                No settings match “{search.trim()}”.
              </div>
            ) : matches.map(m => (
              <button key={m.tab + m.title} className='settings-result-row'
                      onClick={() => { setTab(m.tab); setSearch(''); }}>
                <div style={{flex: 1, minWidth: 0, textAlign: 'left'}}>
                  <div style={{fontWeight: 500}}>{m.title}</div>
                  <div className='muted' style={{fontSize: 11.5}}>{m.detail}</div>
                </div>
                <Badge>{m.tabLabel}</Badge>
              </button>
            ))}
          </div>
        ) : (
          <>
            <div className='settings-tabs' role='tablist'>
              {TABS.map(t => (
                <button key={t.id} role='tab' aria-selected={tab === t.id}
                        className={`settings-tab${tab === t.id ? ' active' : ''}`}
                        onClick={() => setTab(t.id)}>
                  {t.icon}
                  <span>{t.label}</span>
                  {t.id === 'general' && isUpdateActionable(updateState) && <span className='settings-tab-dot'/>}
                </button>
              ))}
            </div>

            <div className='settings-pane'>
              {tab === 'general' && (
                <GeneralTab prefs={prefs} onUpdatePrefs={onUpdatePrefs} onResetPrefs={onResetPrefs}
                            updateState={updateState} onOpenUpdates={onOpenUpdates} appVersion={appVersion}/>
              )}
              {tab === 'appearance' && (
                <AppearanceTab prefs={prefs} onUpdatePrefs={onUpdatePrefs}/>
              )}
              {tab === 'logcat' && (
                <LogcatTab prefs={prefs} onUpdatePrefs={onUpdatePrefs}/>
              )}
              {tab === 'tools' && (
                <ToolsTab open={open}/>
              )}
              {tab === 'diagnostics' && (
                <AdbLoadPanel open={open}/>
              )}
            </div>
          </>
        )}
      </div>
    </Modal>
  );
}

// ─── General tab ─────────────────────────────────────────────────────────────

function GeneralTab({
  prefs, onUpdatePrefs, onResetPrefs, updateState, onOpenUpdates, appVersion,
}: {
  prefs: adb.AppPreferences;
  onUpdatePrefs: (patch: Partial<adb.AppPreferences>) => void;
  onResetPrefs: () => void;
  updateState: updater.State;
  onOpenUpdates: () => void;
  appVersion: string;
}) {
  const pickScreenshotDir = async () => {
    try {
      const dir = await API.PickScreenshotDir();
      if (dir) onUpdatePrefs({screenshotDir: dir});
    } catch (e) {
      showToast({title: 'Could not select folder', body: String(e), kind: 'err'});
    }
  };

  const confirmReset = async () => {
    const ok = await confirmDialog({
      title: 'Restore settings to defaults?',
      body: 'Visual preferences, logcat defaults, and update settings will return to defaults. Your Android SDK, adb, jadx, and Java paths are kept.',
      confirmLabel: 'Restore Defaults',
      danger: true,
    });
    if (ok) onResetPrefs();
  };

  return (
    <div className='settings-stack'>
      <div className='settings-section'>
        <div className='settings-section-title'>Software Updates</div>
        <div className='card'>
          <div className='card-body settings-group'>
            <UpdateStatusBlock state={updateState} compact onOpenUpdates={onOpenUpdates}/>
            <div className='settings-divider'/>
            <SettingToggleRow
              title='Check for updates automatically'
              detail='Checks GitHub Releases shortly after launch and once daily. Turn off to prevent all update network requests.'
              on={prefs.checkUpdates}
              onChange={v => onUpdatePrefs({checkUpdates: v})}
            />
            <SettingToggleRow
              title='Include beta releases'
              detail='Receive pre-release tags in addition to stable releases.'
              on={prefs.includePrereleases}
              onChange={v => onUpdatePrefs({includePrereleases: v})}
            />
          </div>
        </div>
      </div>

      <div className='settings-section'>
        <div className='settings-section-title'>Workflow</div>
        <div className='card'>
          <div className='card-body settings-group'>
            <SettingToggleRow
              title='Prompt to apply bound profile on connect'
              detail='Shows the profile apply confirmation automatically whenever a device with a bound profile comes online.'
              on={prefs.autoPromptProfile}
              onChange={v => onUpdatePrefs({autoPromptProfile: v})}
            />
            <div className='settings-divider'/>
            <div className='settings-row'>
              <div style={{flex: 1, minWidth: 0}}>
                <div className='settings-row-title'>Default screenshot folder</div>
                <div className='mono subtle' style={{fontSize: 11, marginTop: 2, overflow: 'hidden', textOverflow: 'ellipsis', whiteSpace: 'nowrap'}}
                     title={prefs.screenshotDir || '~/Pictures/adbq'}>
                  {prefs.screenshotDir || '~/Pictures/adbq (default)'}
                </div>
              </div>
              <div style={{display: 'flex', gap: 6, flexShrink: 0}}>
                <button className='btn sm' onClick={pickScreenshotDir}>Choose…</button>
                {prefs.screenshotDir && (
                  <button className='btn sm' onClick={() => onUpdatePrefs({screenshotDir: ''})}>Default</button>
                )}
              </div>
            </div>
          </div>
        </div>
      </div>

      <div className='settings-section'>
        <div className='card'>
          <div className='card-body settings-group'>
            <div className='settings-row'>
              <div>
                <div className='settings-row-title'>Restore settings to defaults</div>
                <div className='muted' style={{fontSize: 11.5}}>Keeps custom SDK, adb, jadx, and Java paths intact.</div>
              </div>
              <button className='btn sm danger' onClick={confirmReset}>Restore Defaults…</button>
            </div>
            <div className='settings-divider'/>
            <div className='settings-row' style={{fontSize: 12}}>
              <span className='mono subtle'>adbq {appVersion || updateState.currentVersion}</span>
              <div style={{display: 'flex', gap: 8}}>
                <button className='btn sm ghost' onClick={() => API.OpenExternalURL(REPO_URL).catch(() => {})}>GitHub</button>
                <button className='btn sm ghost' onClick={() => API.OpenExternalURL(ISSUES_URL).catch(() => {})}>Report an Issue</button>
              </div>
            </div>
          </div>
        </div>
      </div>
    </div>
  );
}

// ─── Appearance tab ──────────────────────────────────────────────────────────

function AppearanceTab({
  prefs, onUpdatePrefs,
}: {
  prefs: adb.AppPreferences;
  onUpdatePrefs: (patch: Partial<adb.AppPreferences>) => void;
}) {
  const sizes: {id: string; label: string}[] = [
    {id: 'compact', label: 'Compact'},
    {id: 'default', label: 'Default'},
    {id: 'comfortable', label: 'Comfortable'},
  ];

  return (
    <div className='settings-stack'>
      <div className='settings-section'>
        <div className='settings-section-title'>Theme</div>
        <div className='card'>
          <div className='card-body settings-group'>
            <div className='theme-picker-grid'>
              {(['system', 'light', 'dark'] as ThemeMode[]).map(m => (
                <button key={m} className={`theme-card${prefs.themeMode === m ? ' active' : ''}`}
                        onClick={() => onUpdatePrefs({themeMode: m})}>
                  <div className={`theme-preview ${m}`}>
                    <div className='tp-bar'><span/><span/><span/></div>
                    <div className='tp-body'>
                      <div className='tp-side'/>
                      <div className='tp-main'>
                        <div className='tp-line' style={{width: '62%'}}/>
                        <div className='tp-line accent' style={{width: '44%'}}/>
                        <div className='tp-line' style={{width: '78%'}}/>
                      </div>
                    </div>
                  </div>
                  <span className='theme-card-label'>{m === 'system' ? 'Automatic' : m === 'light' ? 'Light' : 'Dark'}</span>
                </button>
              ))}
            </div>

            <div className='settings-divider'/>

            <div className='settings-row'>
              <div>
                <div className='settings-row-title'>Accent color</div>
                <div className='muted' style={{fontSize: 11.5}}>
                  {ACCENT_PALETTE.find(a => a.hex.toLowerCase() === prefs.accentColor.toLowerCase())?.name || prefs.accentColor}
                </div>
              </div>
              <div className='accent-swatches'>
                {ACCENT_PALETTE.map(c => (
                  <button key={c.hex} title={c.name} aria-label={c.name}
                          className={`accent-swatch${prefs.accentColor.toLowerCase() === c.hex.toLowerCase() ? ' active' : ''}`}
                          style={{background: c.hex}}
                          onClick={() => onUpdatePrefs({accentColor: c.hex})}/>
                ))}
              </div>
            </div>
          </div>
        </div>
      </div>

      <div className='settings-section'>
        <div className='settings-section-title'>Typography & Density</div>
        <div className='card'>
          <div className='card-body settings-group'>
            <div className='settings-row'>
              <div>
                <div className='settings-row-title'>Interface size</div>
                <div className='muted' style={{fontSize: 11.5}}>Also adjustable anytime with ⌥⌘+ / ⌥⌘− / ⌥⌘0.</div>
              </div>
              <div className='segmented'>
                {sizes.map(s => (
                  <button key={s.id} className={prefs.uiTextSize === s.id ? 'active' : ''}
                          onClick={() => onUpdatePrefs({uiTextSize: s.id})}>
                    {s.label}
                  </button>
                ))}
              </div>
            </div>

            <div className='settings-divider'/>

            <div className='settings-row'>
              <div>
                <div className='settings-row-title'>Code & log font size</div>
                <div className='muted' style={{fontSize: 11.5}}>Applies to Logcat, command previews, and code blocks.</div>
              </div>
              <div className='stepper'>
                <button className='btn sm' disabled={prefs.monoFontSize <= 10}
                        onClick={() => onUpdatePrefs({monoFontSize: Math.max(10, prefs.monoFontSize - 1)})}>−</button>
                <span className='mono' style={{minWidth: 44, textAlign: 'center', fontSize: 12}}>{prefs.monoFontSize} px</span>
                <button className='btn sm' disabled={prefs.monoFontSize >= 16}
                        onClick={() => onUpdatePrefs({monoFontSize: Math.min(16, prefs.monoFontSize + 1)})}>+</button>
              </div>
            </div>
            <div className='mono-preview'>
              <span className='subtle'>12:04:18.042</span>{' '}
              <span style={{color: 'var(--log-i)'}}>I</span>{' '}
              <span>ActivityManager</span>{' '}
              <span className='muted'>Displayed com.example.app/.MainActivity: +142ms</span>
            </div>
          </div>
        </div>
      </div>

      <div className='settings-section'>
        <div className='settings-section-title'>Sidebar</div>
        <div className='card'>
          <div className='card-body settings-group'>
            <SettingToggleRow
              title='Compact device card'
              detail='Hides extra connection badges in the sidebar header to leave more room for navigation.'
              on={prefs.sidebarCompact}
              onChange={v => onUpdatePrefs({sidebarCompact: v})}
            />
            <SettingToggleRow
              title='Show item counts'
              detail='Display installed app and active port-forward counts next to navigation items.'
              on={prefs.sidebarShowCounts}
              onChange={v => onUpdatePrefs({sidebarShowCounts: v})}
            />
          </div>
        </div>
      </div>
    </div>
  );
}

// ─── Logcat tab ──────────────────────────────────────────────────────────────

function LogcatTab({
  prefs, onUpdatePrefs,
}: {
  prefs: adb.AppPreferences;
  onUpdatePrefs: (patch: Partial<adb.AppPreferences>) => void;
}) {
  return (
    <div className='settings-stack'>
      <div className='settings-section'>
        <div className='settings-section-title'>Logcat Defaults</div>
        <div className='card'>
          <div className='card-body settings-group'>
            <SettingToggleRow
              title='Show system logs by default'
              detail='Include OS-owned lines (kernel, daemons, system_server) when opening a device log for the first time.'
              on={prefs.logcatDefaultShowSystem}
              onChange={v => onUpdatePrefs({logcatDefaultShowSystem: v})}
            />
            <SettingToggleRow
              title='Collapse repeated lines by default'
              detail='When an app filter is selected, fold identical lines repeated within 10 seconds into the first occurrence.'
              on={prefs.logcatDefaultCollapse}
              onChange={v => onUpdatePrefs({logcatDefaultCollapse: v})}
            />
            <div className='settings-divider'/>
            <div className='settings-row'>
              <div>
                <div className='settings-row-title'>Buffer capacity per device</div>
                <div className='muted' style={{fontSize: 11.5}}>Maximum lines kept in memory for scrolling and search.</div>
              </div>
              <div className='segmented'>
                {LOGCAT_BUFFER_SIZES.map(n => (
                  <button key={n} className={prefs.logcatMaxLines === n ? 'active' : ''}
                          onClick={() => onUpdatePrefs({logcatMaxLines: n})}>
                    {(n / 1000).toFixed(0)}k
                  </button>
                ))}
              </div>
            </div>
          </div>
        </div>
      </div>
    </div>
  );
}

// ─── Tools & SDK tab ─────────────────────────────────────────────────────────

function ToolsTab({open}: {open: boolean}) {
  const [adbVer, setAdbVer] = useState('');
  const [hostSettings, setHostSettings] = useState<adb.HostSettings | null>(null);
  const [sdkInfo, setSdkInfo] = useState<adb.AndroidSDKInfo | null>(null);

  const reload = useCallback(() => {
    API.ADBVersion().then(setAdbVer).catch(() => setAdbVer(''));
    API.HostSettings().then(setHostSettings).catch(() => {});
    API.AndroidSDK().then(setSdkInfo).catch(() => {});
  }, []);

  useEffect(() => { if (open) reload(); }, [open, reload]);

  const pickADB = async () => {
    try {
      const p = await API.PickADBPath();
      if (!p) return;
      await API.SetADBPath(p);
      showToast({title: 'adb binary updated', body: p, kind: 'ok', mono: true});
      reload();
    } catch (e) {
      showToast({title: 'Could not set adb binary', body: String(e), kind: 'err'});
    }
  };

  const resetADB = async () => {
    try {
      await API.SetADBPath('');
      showToast({title: 'Restored automatic adb detection', kind: 'ok'});
      reload();
    } catch (e) {
      showToast({title: 'Could not reset adb path', body: String(e), kind: 'err'});
    }
  };

  const pickSDK = async () => {
    try {
      const dir = await API.PickSDKRoot();
      if (!dir) return;
      const info = await API.SetSDKRoot(dir);
      setSdkInfo(info);
      showToast({title: 'Android SDK updated', body: info.sdkRoot || dir, kind: 'ok', mono: true});
      reload();
    } catch (e) {
      showToast({title: 'Could not set SDK root', body: String(e), kind: 'err'});
    }
  };

  return (
    <div className='settings-stack'>
      <div className='settings-section'>
        <div className='settings-section-title'>ADB & Android SDK</div>
        <div className='card'>
          <div className='card-body settings-group' style={{fontSize: 12}}>
            <div className='spread'>
              <span className='muted'>adb version</span>
              <span className='mono subtle' style={{fontSize: 11}}>{(adbVer || 'not found').split('\n')[0]}</span>
            </div>
            <div className='spread'>
              <span className='muted'>adb override</span>
              <span className='mono subtle' style={{fontSize: 11}}>{hostSettings?.adbPath || 'auto-detect'}</span>
            </div>
            <div style={{display: 'flex', gap: 6}}>
              <button className='btn sm' onClick={pickADB}>Choose adb binary…</button>
              {hostSettings?.adbPath && <button className='btn sm' onClick={resetADB}>Auto-detect</button>}
            </div>

            <div className='settings-divider'/>

            <div className='spread'>
              <span className='muted'>Android SDK root</span>
              <span className='mono subtle' style={{fontSize: 11}}>{sdkInfo?.sdkRoot || 'not detected'}</span>
            </div>
            <div style={{display: 'flex', gap: 6}}>
              <button className='btn sm' onClick={pickSDK}>Choose SDK root…</button>
              <button className='btn sm' onClick={() => API.RecheckAndroidSDK().then(setSdkInfo).catch(() => {})}>Recheck</button>
            </div>
          </div>
        </div>
      </div>

      <JadxSettings open={open}/>
    </div>
  );
}

// ─── Software update UI (shared by Settings & UpdateModal) ───────────────────

export function isUpdateActionable(state: updater.State): boolean {
  return state.status === 'available' && !!state.latest && state.skippedVersion !== state.latest.tag;
}

function UpdateStatusBlock({
  state, compact, onOpenUpdates,
}: {
  state: updater.State;
  compact?: boolean;
  onOpenUpdates?: () => void;
}) {
  const checking = state.status === 'checking';
  const rel = state.latest;
  const skipped = !!rel && state.skippedVersion === rel.tag;

  const checkNow = () => {
    API.CheckForUpdates(true).catch(e => {
      showToast({title: 'Update check failed', body: String(e), kind: 'err'});
    });
  };

  const skip = (tag: string) => {
    API.SkipUpdateVersion(tag).catch(e => {
      showToast({title: 'Could not update preference', body: String(e), kind: 'err'});
    });
  };

  let heading = `adbq ${state.currentVersion}`;
  let detail = `Installed version: ${state.currentVersion}.`;
  let badgeKind: string | undefined;
  let badgeLabel = '';

  switch (state.status) {
    case 'checking':
      heading = 'Checking for updates…';
      detail = 'Querying GitHub Releases for adbq.';
      break;
    case 'up-to-date':
      heading = `adbq ${state.currentVersion} is up to date`;
      detail = state.checkedAt ? `Last checked ${formatTime(state.checkedAt)}.` : 'No newer release found.';
      badgeKind = 'ok';
      badgeLabel = 'up to date';
      break;
    case 'available':
      if (rel) {
        heading = `adbq ${rel.tag} is available`;
        detail = skipped
          ? `You skipped ${rel.tag}. Currently running ${state.currentVersion}.`
          : `You have ${state.currentVersion}.${rel.publishedAt ? ` Published ${rel.publishedAt.slice(0, 10)}.` : ''}`;
        badgeKind = skipped ? 'muted' : 'accent';
        badgeLabel = skipped ? 'skipped' : 'new release';
      }
      break;
    case 'error':
      heading = 'Update check failed';
      detail = state.error || 'Could not reach GitHub Releases.';
      badgeKind = 'warn';
      badgeLabel = 'error';
      break;
  }

  return (
    <div style={{display: 'flex', flexDirection: 'column', gap: 8}}>
      <div className='spread' style={{alignItems: 'flex-start', gap: 10}}>
        <div style={{minWidth: 0}}>
          <div style={{fontWeight: compact ? 500 : 600, fontSize: compact ? 12.5 : 14}}>{heading}</div>
          <div className='muted' style={{fontSize: 11.5, marginTop: 2}}>{detail}</div>
        </div>
        {badgeLabel && <Badge kind={badgeKind}>{badgeLabel}</Badge>}
      </div>

      <div style={{display: 'flex', gap: 6, flexWrap: 'wrap'}}>
        <button className='btn sm' disabled={checking} onClick={checkNow}>
          <Icon.Refresh width={12} height={12}/>{checking ? 'Checking…' : 'Check Now'}
        </button>
        {rel && (
          <button className='btn sm primary' onClick={() => API.OpenExternalURL(rel.pageUrl).catch(e => showToast({title: 'Could not open release page', body: String(e), kind: 'err'}))}>
            <Icon.Download width={12} height={12}/>Open Release Page
          </button>
        )}
        {compact && rel && onOpenUpdates && (
          <button className='btn sm' onClick={onOpenUpdates}>Release Notes…</button>
        )}
        {rel && !skipped && (
          <button className='btn sm' onClick={() => skip(rel.tag)}>Skip {rel.tag}</button>
        )}
        {rel && skipped && (
          <button className='btn sm' onClick={() => skip('')}>Unskip</button>
        )}
      </div>
    </div>
  );
}

export function UpdateModal({
  open, onClose, state, prefs, onUpdatePrefs,
}: {
  open: boolean;
  onClose: () => void;
  state: updater.State;
  prefs: adb.AppPreferences;
  onUpdatePrefs: (patch: Partial<adb.AppPreferences>) => void;
}) {
  const rel = state.latest;
  return (
    <Modal open={open} onClose={onClose} title='Software Update' width={560}
           footer={
             <div style={{display: 'flex', alignItems: 'center', gap: 12, width: '100%'}}>
               <label className='check-inline'>
                 <input type='checkbox' checked={prefs.checkUpdates} onChange={e => onUpdatePrefs({checkUpdates: e.target.checked})}/>
                 <span>Check daily</span>
               </label>
               <label className='check-inline'>
                 <input type='checkbox' checked={prefs.includePrereleases} onChange={e => onUpdatePrefs({includePrereleases: e.target.checked})}/>
                 <span>Include betas</span>
               </label>
               <div style={{flex: 1}}/>
               <button className='btn primary' onClick={onClose}>Done</button>
             </div>
           }>
      <div style={{display: 'flex', gap: 14, alignItems: 'flex-start', marginBottom: 14}}>
        <img src={markUrl} alt='' width={48} height={48} style={{borderRadius: 10, flexShrink: 0}}/>
        <div style={{flex: 1, minWidth: 0}}>
          <UpdateStatusBlock state={state}/>
        </div>
      </div>

      <div className='card'>
        <div className='card-header'>
          <span className='title' style={{fontSize: 12}}>
            {rel ? `What's New in ${rel.tag}` : 'Release Notes'}
          </span>
          {rel && rel.assetName && (rel.assetSize ?? 0) > 0 && (
            <span className='mono subtle' style={{fontSize: 11}}>
              {rel.assetName} · {((rel.assetSize ?? 0) / (1024 * 1024)).toFixed(1)} MB
            </span>
          )}
        </div>
        <div className='card-body release-notes-scroll'>
          <ReleaseNotesView markdown={rel?.notes || ''}/>
        </div>
      </div>
    </Modal>
  );
}

// ReleaseNotesView renders GitHub release Markdown safely as React nodes
// (headings, bullet lists, paragraphs, and inline code) with zero raw HTML.
function ReleaseNotesView({markdown}: {markdown: string}) {
  const blocks = useMemo(() => {
    const out: ({kind: 'heading'; level: number; text: string} | {kind: 'bullet'; text: string} | {kind: 'para'; text: string})[] = [];
    let para: string[] = [];
    const flush = () => {
      if (para.length) {
        out.push({kind: 'para', text: para.join(' ')});
        para = [];
      }
    };
    for (const raw of (markdown || '').replace(/\r\n/g, '\n').split('\n')) {
      const line = raw.trim();
      if (!line) { flush(); continue; }
      if (line.startsWith('#')) {
        flush();
        const m = /^(#+)\s*(.*)$/.exec(line);
        if (m) out.push({kind: 'heading', level: m[1].length, text: m[2]});
      } else if (line.startsWith('- ') || line.startsWith('* ')) {
        flush();
        out.push({kind: 'bullet', text: line.slice(2).trim()});
      } else if (out.length && out[out.length - 1].kind === 'bullet' && raw.startsWith('  ')) {
        out[out.length - 1].text += ' ' + line;
      } else {
        para.push(line);
      }
    }
    flush();
    return out;
  }, [markdown]);

  if (blocks.length === 0) {
    return <div className='muted' style={{fontSize: 12}}>When a newer version is found, its release notes appear here.</div>;
  }

  return (
    <div className='release-notes'>
      {blocks.map((b, i) => {
        if (b.kind === 'heading') {
          return <div key={i} className={`rn-h rn-h${Math.min(3, b.level)}`}>{renderInline(b.text)}</div>;
        }
        if (b.kind === 'bullet') {
          return (
            <div key={i} className='rn-bullet'>
              <span className='rn-dot'>•</span>
              <span>{renderInline(b.text)}</span>
            </div>
          );
        }
        return <p key={i} className='rn-p'>{renderInline(b.text)}</p>;
      })}
    </div>
  );
}

function renderInline(text: string): React.ReactNode {
  const parts = text.split(/(`[^`]+`)/g);
  return parts.map((p, i) => {
    if (p.length >= 2 && p.startsWith('`') && p.endsWith('`')) {
      return <code key={i} className='rn-code'>{p.slice(1, -1)}</code>;
    }
    return <React.Fragment key={i}>{p}</React.Fragment>;
  });
}

function formatTime(iso: string): string {
  const d = new Date(iso);
  if (Number.isNaN(d.getTime())) return iso;
  return d.toLocaleTimeString([], {hour: '2-digit', minute: '2-digit'});
}

function SettingToggleRow({title, detail, on, onChange}: {title: string; detail: string; on: boolean; onChange: (v: boolean) => void}) {
  return (
    <div className='settings-row'>
      <div style={{flex: 1, minWidth: 0}}>
        <div className='settings-row-title'>{title}</div>
        <div className='muted' style={{fontSize: 11.5, marginTop: 1}}>{detail}</div>
      </div>
      <Switch on={on} onChange={onChange}/>
    </div>
  );
}

// ─── Diagnostics: ADB load panel ─────────────────────────────────────────────

function AdbLoadPanel({open}: {open: boolean}) {
  const [stats, setStats] = useState<adb.ADBStats | null>(null);
  const [tracking, setTracking] = useState<adb.TrackerState | null>(null);
  const tick = useCallback(() => {
    API.ADBStats().then(setStats).catch(() => {});
    API.DeviceTracking().then(setTracking).catch(() => {});
  }, []);
  useEffect(() => { if (open) tick(); }, [open, tick]);
  usePoll(tick, 1000, open);
  if (!stats) return <div className='muted' style={{padding: 20}}>Loading diagnostics…</div>;
  const top = stats.topCommands ?? [];
  const busiest = Math.max(1, ...top.map(c => c.count));
  return (
    <div className='settings-stack'>
      <div className='settings-section'>
        <div className='settings-section-title'>ADB Process Load</div>
        <div className='card'>
          <div className='card-body'>
            <div className='spread' style={{alignItems: 'baseline', marginBottom: 10}}>
              <strong style={{fontSize: 12}}>Live process spawn counter</strong>
              <button className='btn sm' onClick={() => API.ResetADBStats().then(() => API.ADBStats().then(setStats))}>
                Reset window
              </button>
            </div>
            <div className='spread'>
              <span className='muted'>processes / second</span>
              <span className='mono' style={{fontSize: 13, fontWeight: 600}}>{stats.perSecond.toFixed(2)}</span>
            </div>
            <div className='spread'>
              <span className='muted'>one-shot spawns</span>
              <span className='mono subtle' style={{fontSize: 11}}>
                {stats.spawns.toLocaleString()} in {Math.round(stats.windowSeconds)}s
              </span>
            </div>
            <div className='spread'>
              <span className='muted'>live streams</span>
              <span className='mono subtle' style={{fontSize: 11}}>{stats.streams}</span>
            </div>
            <div className='spread'>
              <span className='muted'>device tracking</span>
              <span className='mono subtle' style={{fontSize: 11}}>
                {stats.trackingDevices
                  ? `push${tracking?.longForm === false ? ' (short form)' : ''}`
                  : 'polling (fallback)'}
              </span>
            </div>
            {!stats.trackingDevices && tracking?.lastError && (
              <div className='spread'>
                <span className='muted'>last tracking error</span>
                <span className='mono subtle' style={{fontSize: 10.5, maxWidth: 320, overflow: 'hidden', textOverflow: 'ellipsis', whiteSpace: 'nowrap'}}
                      title={tracking.lastError}>{tracking.lastError}</span>
              </div>
            )}
            {top.length > 0 && (
              <div style={{marginTop: 10, borderTop: '1px solid var(--border)', paddingTop: 8}}>
                {top.map(c => (
                  <div key={c.command} style={{display: 'flex', alignItems: 'center', gap: 8, marginBottom: 3}}>
                    <span className='mono subtle' style={{fontSize: 10.5, flex: 1, minWidth: 0, overflow: 'hidden', textOverflow: 'ellipsis', whiteSpace: 'nowrap'}}>
                      {c.command}
                    </span>
                    <span style={{width: 110, height: 5, background: 'var(--bg-inset)', borderRadius: 3, overflow: 'hidden', flexShrink: 0}}>
                      <span style={{display: 'block', height: '100%', width: `${(c.count / busiest) * 100}%`, background: 'var(--accent)'}}/>
                    </span>
                    <span className='mono subtle' style={{fontSize: 10.5, width: 46, textAlign: 'right'}}>{c.count.toLocaleString()}</span>
                  </div>
                ))}
              </div>
            )}
          </div>
        </div>
      </div>
    </div>
  );
}

// ─── jadx decompiler management ──────────────────────────────────────────────

function JadxSettings({open}: {open: boolean}) {
  const [info, setInfo] = useState<adb.JadxInfo | null>(null);
  const [busy, setBusy] = useState('');
  const [stage, setStage] = useState('');
  const [staged, setStaged] = useState('');

  const refresh = useCallback(() => {
    invalidateJadxInfo();
    jadxInfo(true).then(setInfo).catch(() => setInfo(null));
  }, []);

  useEffect(() => {
    if (!open) return;
    jadxInfo().then(setInfo).catch(() => setInfo(null));
    API.StagedApkDir().then(setStaged).catch(() => {});
    const off = EventsOn('jadx:progress', (p: any) => setStage(String(p?.stage ?? '')));
    return () => { off(); setStage(''); };
  }, [open]);

  const download = async () => {
    if (!info) return;
    const ok = await confirmDialog({
      title: 'Download jadx?',
      body: [...(info.disclosures ?? []), '', `Source: ${info.asset}`, `SHA-256: ${info.sha256}`].join('\n'),
      confirmLabel: 'Download and verify',
    });
    if (!ok) return;
    setBusy('download');
    try {
      setInfo(await API.DownloadJadx());
      invalidateJadxInfo();
    } catch (e) {
      showToast({title: 'Download failed', body: String(e), kind: 'err'});
    } finally {
      setBusy(''); setStage(''); refresh();
    }
  };

  const checkForUpdate = async () => {
    setBusy('check');
    try {
      const rel = await API.JadxLatest();
      if (!rel.newer && info?.version === rel.version) {
        showToast({title: `jadx ${rel.version} is the newest release`, body: 'Nothing to do.', kind: 'ok'});
        return;
      }
      if (!rel.sha256) {
        showToast({
          title: `jadx ${rel.version} cannot be verified`,
          body: 'That release publishes no checksum, so adbq will not download it. Install it yourself and point adbq at it below.',
          kind: 'err', ttl: 9000,
        });
        return;
      }
      const ok = await confirmDialog({
        title: `Install jadx ${rel.version}?`,
        body: [
          `adbq ships pinned to ${info?.pinnedVersion ?? ''}. This installs a newer release instead.`,
          '',
          `Version: ${rel.version}${rel.published ? ` (published ${rel.published.slice(0, 10)})` : ''}`,
          `Source: ${rel.asset}`,
          `SHA-256 (published by GitHub): ${rel.sha256}`,
          '',
          'The download is verified against that digest before anything is unpacked.',
        ].join('\n'),
        confirmLabel: 'Download and verify',
      });
      if (!ok) return;
      setBusy('download');
      setInfo(await API.UpdateJadx(rel));
      invalidateJadxInfo();
    } catch (e) {
      showToast({title: 'Could not check for a newer release', body: String(e), kind: 'err'});
    } finally {
      setBusy(''); setStage(''); refresh();
    }
  };

  const remove = async () => {
    const ok = await confirmDialog({
      title: 'Remove the downloaded jadx?',
      body: 'Only the copy adbq downloaded is deleted. It can be downloaded again at any time.',
      confirmLabel: 'Remove', danger: true,
    });
    if (!ok) return;
    setBusy('remove');
    try {
      setInfo(await API.RemoveJadx());
      invalidateJadxInfo();
    } catch (e) {
      showToast({title: 'Could not remove jadx', body: String(e), kind: 'err'});
    } finally {
      setBusy(''); refresh();
    }
  };

  const pick = async (what: 'jadx' | 'java') => {
    const p = what === 'jadx' ? await API.PickJadxPath() : await API.PickJavaPath();
    if (!p) return;
    try {
      setInfo(what === 'jadx' ? await API.SetJadxPath(p) : await API.SetJavaPath(p));
      invalidateJadxInfo();
    } catch (e) {
      showToast({title: 'Could not use that path', body: String(e), kind: 'err'});
    }
  };

  const clear = async (what: 'jadx' | 'java') => {
    setInfo(what === 'jadx' ? await API.SetJadxPath('') : await API.SetJavaPath(''));
    invalidateJadxInfo();
  };

  return (
    <div className='settings-section'>
      <div className='settings-section-title'>jadx Decompiler</div>
      <div className='card'>
        <div className='card-header'>
          <span className='title' style={{fontSize: 12}}>jadx</span>
          <Badge kind={info?.installed ? (info.java ? 'ok' : 'warn') : 'muted'}>
            {info?.installed ? (info.kind === 'managed' ? `downloaded ${info.version}` : 'your own install') : 'not installed'}
          </Badge>
        </div>
        <div className='card-body' style={{display: 'flex', flexDirection: 'column', gap: 8, fontSize: 12}}>
          <div className='spread'>
            <span className='muted'>Launcher</span>
            <span className='mono subtle' style={{fontSize: 11}}>{info?.bin || '—'}</span>
          </div>
          <div className='spread'>
            <span className='muted'>Java</span>
            <span className='mono subtle' style={{fontSize: 11}}>
              {info?.java ? `${info.javaVersion} · ${info.javaSource}` : '—'}
            </span>
          </div>
          {info && !info.java && (
            <div className='muted' style={{fontSize: 11, color: 'var(--err)'}}>{info.javaError}</div>
          )}
          {stage && <div className='muted' style={{fontSize: 11}}>{stage}…</div>}
          {info && !info.installed && (
            <CodeBlock multiline>{`${info.source}\nversion ${info.pinnedVersion}\nSHA-256 ${info.sha256}`}</CodeBlock>
          )}
          <div style={{display: 'flex', gap: 6, flexWrap: 'wrap'}}>
            {info?.kind !== 'external' && (
              <button className='btn sm' disabled={busy !== '' || info?.installed} onClick={download}>Download</button>
            )}
            <button className='btn sm' disabled={busy !== ''} onClick={checkForUpdate}>Check for a newer release</button>
            {info?.kind === 'managed' && (
              <button className='btn sm' disabled={busy !== ''} onClick={remove}>Remove</button>
            )}
            <button className='btn sm' disabled={busy !== ''} onClick={() => pick('jadx')}>Use my own…</button>
            {info?.kind === 'external' && (
              <button className='btn sm' disabled={busy !== ''} onClick={() => clear('jadx')}>Back to auto-detect</button>
            )}
            <button className='btn sm' disabled={busy !== ''} onClick={() => pick('java')}>Set Java…</button>
          </div>
          {staged && (
            <div className='spread' style={{marginTop: 4}}>
              <span className='muted' style={{fontSize: 11}}>APKs copied here for analysis</span>
              <button className='btn sm' disabled={busy !== ''} onClick={() => {
                API.ClearStagedApks()
                  .then(() => showToast({title: 'Staged APKs cleared', kind: 'ok'}))
                  .catch(e => showToast({title: 'Could not clear them', body: String(e), kind: 'err'}));
              }}>Clear</button>
            </div>
          )}
        </div>
      </div>
    </div>
  );
}
