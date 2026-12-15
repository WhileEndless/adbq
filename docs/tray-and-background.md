# Sistem Tepsisi, Menü Bar ve Arka Plana Gizleme

## macOS hızlı işlemleri

adbq'nun menü çubuğu ikonu en üstte **Open adbq** ve hemen altında aktif **Device** (`Copy serial`, `Copy IP`, `Refresh devices`) seçicisiyle açılır:
- **Apps · Click: Start with Frida**: Frida geçmişindeki ve script bağlı uygulamalar tek bir birleşik listede görünür. Satıra **doğrudan tıklamak** (gerekirse kurulu `frida-server`'ı otomatik başlatarak) doğrudan **Start with Frida** çalıştırır; satırın **alt menüsüne** girildiğinde `Start/Restart with Frida`, `Attach with Frida`, aktifse `Stop Frida session`, o uygulamaya filtrelenmiş `Open Logcat`, `Launch`, `Restart`, `Force stop` ve onaylı `Clear data…` bulunur. Aktif Frida oturumu olan uygulamalar dolu şimşek ikonuyla (`bolt.circle.fill`) gösterilir ve tekrar tıklandığında mevcut oturumu durdurup uygulamayı kapatıp baştan Frida ile başlatır.
- **Frida**: Aktif oturumları tek tıkla durdurma, `frida-server` başlatma/durdurma, `Forward Frida (27042 → 27042)` ve `Open Frida in adbq`.
- **Hızlı cihaz eylemleri**: `Start/Stop scrcpy`, `Open Logcat`, `Take screenshot` (bitince `Reveal in Finder` destekli bildirim paneliyle), `Start/Stop screen record`.
- **Alt araçlar (Device Tools / Emulators / Profile)**: *Device Tools* (Network & Proxy, Forwards & Reverses, Connectivity & ADB, Power), *Emulators* (bağlı cihaz olmasa bile yerel AVD başlatma/durdurma) ve en altta *Profile* alt menüsü (manuel profil seçme/temizleme/yakalama).
- **Otomatik profil popup'ı**: Bağlı profili olan bir cihaz takıldığında ana pencere açıksa uygulama içi onay penceresi, pencere menü çubuğuna gizliyse odak çalmayan yüzer macOS onay popup'ı (`menubar.ShowDialog`) doğrudan ekranda açılarak profili adımları ve komutlarıyla uygulamak isteyip istemediğinizi sorar (Ayarlar → General'dan kapatılabilir).
- **Anlık geri bildirim**: Hatalar, profil uygulama raporları ve ekran görüntüsü/kayıt çıktıları odak çalmayan (`NonactivatingPanel`, `FullScreenAuxiliary`) yüzer panelde komutlarla birlikte gösterilir.

Pencereyi `X` ile kapatınca `OnBeforeClose` yalnızca ana pencereyi gizler (`runtime.WindowHide` → `orderOut:nil`); Wails v2'nin `HideWindowOnClose` seçeneği `[NSApp hide:nil]` çağırdığı için kullanılmaz. **Open adbq** pencereyi geri getirir, **Quit adbq** arka plan işlemlerini de kapatır.

Başka bir uygulamanın tam ekran alanında (ve ekran kilitleyip açma / uyku-uyanma sonrasında) menünün güvenilir biçimde açılabilmesi için:
- `build/darwin/Info.plist` içinde `LSUIElement = true` tanımlıdır ve `internal/menubar/status_darwin.m` açılışta (ve `NSApplicationDidFinishLaunchingNotification` sonrasında) `NSApplicationActivationPolicyAccessory` politikasını garanti eder.
- Menü sürekli pasif `statusItem.menu` olarak bırakılmak yerine `NSStatusBarButton` tıklamasında taze oluşturulup yalnızca o tıklama süresince `statusItem.menu` üzerine geçici olarak atanarak yerel `performClick:` ile açılır (`menuDidClose:` anında ayrılır); böylece hem tam ekran Space'lerde güvenilir açılır hem de menü çubuğunun tam altına hizalanarak ilk satırın kırpılması veya sonradan belirmesi engellenir.
- Ekran kilidi açma (`NSWorkspaceSessionDidBecomeActiveNotification`, `com.apple.screenIsUnlocked`), uyku/uyanma (`NSWorkspaceDidWakeNotification`, `NSWorkspaceScreensDidWakeNotification`) ve ekran değişikliği (`NSApplicationDidChangeScreenParametersNotification`) olaylarında `NSStatusItem` konumunu koruyarak (`autosaveName`) yeniden kurulur.

`toolbar.go` cihaz/profil seçimine, aksiyon tanımlarına ve sonuçlara sahip. `internal/menubar` menü modelini AppKit ana kuyruğunda çizer. Menü açılırken yalnızca bellek içi durum (cihaz izleyicisi, profil deposu, önbellekli AVD listesi ve Frida geçmişi) okunur. Yeni bir cihaz/paket aksiyonu eklerken Go'daki aksiyon tanımına etiketi, komut önizlemesini ve çalıştırıcıyı ekle.

## Diğer platformlar için tasarım notları

Aşağıdaki Wails v2 ve systray örnekleri olası platform entegrasyonlarını tarif eder.

## 1. Genel Mimari

İki bağımsız problem var, ayrı çözülür:

1. **Tepsi/Menü bar ikonu**: Wails v2'nin **dahili** sistem tepsisi API'si **yoktur**. Bunun için ayrı bir kütüphane çalıştırılır — projede `github.com/getlantern/systray` veya `github.com/energye/systray` kullanılır. Bu kütüphane Wails ile birlikte aynı süreçte çalışabilir.
2. **Pencere yaşam döngüsü**: Wails'in `OnBeforeClose` / `WindowHide` / `WindowShow` API'leri ile pencere kapatma yerine gizleme davranışı yapılır.

```
        ┌────────────────────────┐
        │   Wails App süreci     │
        │  ┌──────────────────┐  │
        │  │ Wails main window│  │ ← runtime.WindowHide/Show
        │  └──────────────────┘  │
        │  ┌──────────────────┐  │
        │  │ systray goroutine│  │ ← tray ikon + menu
        │  └──────────────────┘  │
        └────────────────────────┘
```

## 2. Bağımlılık Ekleme

```bash
go get github.com/getlantern/systray
```

**Linux** ek gereksinim:

```bash
sudo apt install libgtk-3-dev libayatana-appindicator3-dev
```

> Lisans: `getlantern/systray` Apache-2.0 — projemizle uyumlu.

## 3. Pencereyi X ile Kapatınca Gizleme

`options.App`'te:

```go
HideWindowOnClose: true,
```

Bu tek başına çoğu durumda yeter; X'e basılınca pencere `WindowHide` ile gizlenir, uygulama yaşamaya devam eder.

**Ya da** daha programatik kontrol için `OnBeforeClose`:

```go
func (a *App) beforeClose(ctx context.Context) (prevent bool) {
    // "Gerçekten kapat?" diyalogu, vs. burada olabilir
    runtime.WindowHide(ctx)
    return true   // true = kapanmayı engelle
}
```

Aynı anda **ikisini birden kullanma** — `HideWindowOnClose: false` bırakıp tüm kararı `OnBeforeClose`'a vermek daha esnek.

## 4. Açılışta Pencereyi Gösterme/Gizleme

```go
options.App{
    StartHidden: true,   // sadece tray'de başla
    ...
}
```

Sonra tray menüsünden "Show" ile `runtime.WindowShow(ctx)`.

## 5. Tray Mantığı — Cross-Platform

`internal/tray/tray.go`:

```go
package tray

import (
    "context"
    _ "embed"

    "github.com/getlantern/systray"
    "github.com/wailsapp/wails/v2/pkg/runtime"
)

//go:embed icon.ico   // Windows için .ico, macOS için .png template, Linux için .png
var iconData []byte

type Tray struct {
    ctx context.Context
}

func New(ctx context.Context) *Tray { return &Tray{ctx: ctx} }

func (t *Tray) Run() {
    // systray.Run BLOCKING; ayrı goroutine'de çağır
    go systray.Run(t.onReady, t.onExit)
}

func (t *Tray) onReady() {
    systray.SetIcon(iconData)
    systray.SetTitle("adbq")
    systray.SetTooltip("adbq")

    mShow := systray.AddMenuItem("Göster", "Pencereyi aç")
    mHide := systray.AddMenuItem("Gizle", "Pencereyi gizle")
    systray.AddSeparator()
    mQuit := systray.AddMenuItem("Çıkış", "Uygulamayı kapat")

    go func() {
        for {
            select {
            case <-mShow.ClickedCh:
                runtime.WindowShow(t.ctx)
            case <-mHide.ClickedCh:
                runtime.WindowHide(t.ctx)
            case <-mQuit.ClickedCh:
                runtime.Quit(t.ctx)
                return
            }
        }
    }()
}

func (t *Tray) onExit() {
    // tray kapandığında temizlik
}
```

`app.go` içinde:

```go
import "adbq/internal/tray"

func (a *App) startup(ctx context.Context) {
    a.ctx = ctx
    tray.New(ctx).Run()
}
```

## 6. macOS — Menü Bar Uygulaması (Dock'ta Görünmesin)

macOS'ta tray uygulaması = menü bar uygulaması. Dock'tan saklamak için iki yol:

### 6.1. AppKit ile

Wails v2.12 açılışta `NSApplicationActivationPolicyRegular` uygular ve `mac.Options` üzerinden bu ayarı sunmaz. adbq menü çubuğu ikonunu kurduğu sırada ana kuyrukta `setActivationPolicy:` çağırır. Bu yol hem geliştirme hem üretim derlemesinde çalışır.

### 6.2. Info.plist ile (her sürümde çalışır)

`build/darwin/Info.plist` dosyasına ekle:

```xml
<key>LSUIElement</key>
<true/>
```

Bu hem dock ikonunu kaldırır hem Cmd+Tab'da görünmemeyi sağlar.

### 6.3. Menü bar ikonu — şeffaf template

macOS'ta menü bar ikonu **siyah-şeffaf "template image"** olmalı ki açık/koyu temada otomatik renklensin. PNG'yi şeffaf zeminli, sadece siyah/alfa olarak hazırla. `getlantern/systray`'de macOS için `SetTemplateIcon([]byte, []byte)` veya `SetIcon` ile vereceğin PNG template formatında olmalı.

## 7. Windows — System Tray ikonu

- Format: `.ico` (16x16 ve 32x32 içeren), `//go:embed icon.ico`.
- `WebView2 Runtime` kullanıcı makinesinde değilse uygulama açılmaz — bunu **bootstrapper** ile gömmek için:
  ```bash
  wails build -webview2 embed
  ```
- "Kapat" yerine "Gizle" davranışı: bölüm 3'teki `HideWindowOnClose: true` Windows'ta da aynı şekilde çalışır.

### Görev çubuğunda da görünmesin (yalnızca tray) — ileri seviye

Bu Wails'in `options.Windows` ile doğrudan sağladığı bir alan değil. Çözüm:
- Pencere oluşturulduktan sonra Win32 API ile `WS_EX_TOOLWINDOW` style'ı uygulanır. Bunu güvenli ve kütüphane içinden yapmak için pencere gizliyken bu davranış zaten örtüktür. Görünür pencere için ToolWindow uygulamak istiyorsan `golang.org/x/sys/windows` ile `SetWindowLongPtr(GWL_EXSTYLE, ...)` çağrısı gerekir; bunu yapmak zorunluysa `internal/platform/windows_taskbar.go` altına Windows-only build tag (`//go:build windows`) ile yaz.

## 8. Linux

- GNOME 3.26+ varsayılan olarak system tray'i kaldırdı; **AppIndicator** uzantısı (ör. "AppIndicator and KStatusNotifierItem Support") yüklü olmalı.
- `getlantern/systray` Linux'ta `libayatana-appindicator3` aracılığıyla çalışır.
- "Görev çubuğunda gösterme" Linux'ta WM bağımlıdır; standart bir API yok. Bağımsız davranış için sadece `runtime.WindowHide` yeterlidir.

## 9. Tek Örnek Şartı (Single Instance)

Tray'de zaten çalışan uygulamayı tekrar açmaya çalıştığında ikinci süreç açılmasın istersen:

- macOS: `LSMultipleInstancesProhibited = true` (Info.plist)
- Windows/Linux: Lock file veya named pipe ile sürüm kontrolü. Hazır paket: `github.com/marcsauter/single` (MIT, basit, bakımlı).

```go
s := single.New("adbq")
if err := s.CheckLock(); err != nil {
    // başka süreç var, ona "show" sinyali gönder ve çık
    os.Exit(0)
}
defer s.TryUnlock()
```

## 10. Uçtan Uca Akış (özet)

```
┌──────────────┐  X tıklandı   ┌──────────────┐
│  Main Window │ ────────────► │ OnBeforeClose│
└──────▲───────┘               └──────┬───────┘
       │                              │ WindowHide
       │ WindowShow                   ▼
       │                       ┌──────────────┐
       └─────────────────── tray "Göster" ────┤
                              └──────┬───────┘
                                     │ "Çıkış"
                                     ▼
                              runtime.Quit
```

## 11. Yapma Listesi

- `systray.Run`'ı **ana goroutine** dışında çağırma — bazı platformlarda main-thread kısıtı vardır. `getlantern/systray` bunu kendi başlatma akışında yönetir; örnekte gösterildiği gibi `go systray.Run(...)` ile başlat ve Wails'in event loop'una ana thread'i bırak.
- Tray ikonunu her tıklamada yeniden oluşturma — `onReady` bir kez çalışır.
- macOS'ta normal `.png` koyup "ikonum renkli görünüyor" deme — template image kullan.
- Linux'ta AppIndicator olmadan deneme ve "çalışmıyor" deme; tray paketi sessiz başarısız olabilir, log'a bak.
