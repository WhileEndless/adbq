//go:build darwin && cgo && (dev || production)

#import <Cocoa/Cocoa.h>
#include <stdlib.h>
#include <string.h>

extern char *ADBQMenuSnapshot(void);
extern void ADBQMenuClick(long);

static NSString *const ADBQStatusAutosaveName = @"adbq.statusItem";

static BOOL ADBQEnsureAccessoryPolicy(void) {
    // Wails launches as a regular app. AppKit suppresses or misroutes a regular
    // app's status menu in another app's full-screen Space.
    if ([NSApp activationPolicy] == NSApplicationActivationPolicyAccessory) {
        return NO;
    }
    if (![NSApp setActivationPolicy:NSApplicationActivationPolicyAccessory]) {
        NSLog(@"adbq: could not switch to menu bar activation policy");
        return NO;
    }
    return YES;
}

// Reduce adbq's phone and terminal mark to a monochrome template so AppKit
// can tint it for menu bar appearance, accent, and selection.
static NSImage *ADBQStatusIcon(void) {
    static NSImage *cachedIcon = nil;
    if (cachedIcon) return cachedIcon;
    NSImage *icon = [NSImage imageWithSize:NSMakeSize(18, 18) flipped:NO drawingHandler:^BOOL(NSRect rect) {
        [[NSColor blackColor] setStroke];
        NSBezierPath *phone = [NSBezierPath bezierPathWithRoundedRect:NSMakeRect(3.5, 1.5, 11, 15) xRadius:3 yRadius:3];
        phone.lineWidth = 1.35;
        [phone stroke];

        NSBezierPath *prompt = [NSBezierPath bezierPath];
        prompt.lineWidth = 1.35;
        prompt.lineCapStyle = NSLineCapStyleRound;
        prompt.lineJoinStyle = NSLineJoinStyleRound;
        [prompt moveToPoint:NSMakePoint(6.0, 11.2)];
        [prompt lineToPoint:NSMakePoint(8.6, 9.1)];
        [prompt lineToPoint:NSMakePoint(6.0, 7.0)];
        [prompt moveToPoint:NSMakePoint(9.8, 7.0)];
        [prompt lineToPoint:NSMakePoint(11.9, 7.0)];
        [prompt stroke];
        return YES;
    }];
    icon.template = YES;
    cachedIcon = [icon retain];
    return cachedIcon;
}

@interface ADBQStatusMenu : NSObject <NSMenuDelegate>
@property (retain) NSStatusItem *statusItem;
@property (assign) NSMenu *activeRootMenu;
@property (assign) NSWindow *rootMenuWindow;
@property (retain) id clickMonitor;
@property (nonatomic) BOOL menuOpen;
@property (nonatomic) BOOL rebuildPending;
@property (nonatomic) BOOL observersRegistered;
@property (nonatomic) NSUInteger rebuildGeneration;
- (void)installStatusItem;
- (void)removeStatusItem;
- (void)registerObservers;
- (void)unregisterObservers;
- (void)scheduleRebuild;
- (void)populateMenu:(NSMenu *)menu;
- (void)addRows:(NSArray *)rows toMenu:(NSMenu *)menu;
- (void)handleStatusClick:(NSStatusBarButton *)sender;
- (void)finishMenuTracking;
- (void)runItem:(NSMenuItem *)item;
@end

static ADBQStatusMenu *controller;

@implementation ADBQStatusMenu

- (void)installStatusItem {
    [self removeStatusItem];
    ADBQEnsureAccessoryPolicy();

    NSStatusItem *item = [[NSStatusBar systemStatusBar] statusItemWithLength:NSSquareStatusItemLength];
    item.autosaveName = ADBQStatusAutosaveName;
    item.visible = YES;

    NSStatusBarButton *button = item.button;
    button.image = ADBQStatusIcon();
    button.toolTip = @"adbq quick actions";
    [button setAccessibilityLabel:@"adbq quick actions"];
    button.target = self;
    button.action = @selector(handleStatusClick:);
    [button sendActionOn:NSEventMaskLeftMouseDown | NSEventMaskRightMouseDown];

    // Present the menu explicitly on click instead of leaving statusItem.menu
    // passively attached: after screen lock/unlock or Space transitions,
    // passive status menus can drop behind a foreign full-screen Space.
    item.menu = nil;
    self.statusItem = item;
}

- (void)removeStatusItem {
    if (!self.statusItem) return;
    self.statusItem.menu = nil;
    self.statusItem.button.target = nil;
    self.statusItem.button.action = NULL;
    [[NSStatusBar systemStatusBar] removeStatusItem:self.statusItem];
    self.statusItem = nil;
}

- (void)registerObservers {
    if (self.observersRegistered) return;
    self.observersRegistered = YES;

    NSNotificationCenter *nc = [NSNotificationCenter defaultCenter];
    [nc addObserver:self
           selector:@selector(handleDidFinishLaunching:)
               name:NSApplicationDidFinishLaunchingNotification
             object:NSApp];
    [nc addObserver:self
           selector:@selector(handleEnvironmentChange:)
               name:NSApplicationDidChangeScreenParametersNotification
             object:nil];

    NSNotificationCenter *wnc = [[NSWorkspace sharedWorkspace] notificationCenter];
    [wnc addObserver:self
            selector:@selector(handleEnvironmentChange:)
                name:NSWorkspaceDidWakeNotification
              object:nil];
    [wnc addObserver:self
            selector:@selector(handleEnvironmentChange:)
                name:NSWorkspaceScreensDidWakeNotification
              object:nil];
    [wnc addObserver:self
            selector:@selector(handleEnvironmentChange:)
                name:NSWorkspaceSessionDidBecomeActiveNotification
              object:nil];

    [[NSDistributedNotificationCenter defaultCenter]
        addObserver:self
           selector:@selector(handleEnvironmentChange:)
               name:@"com.apple.screenIsUnlocked"
             object:nil];
}

- (void)unregisterObservers {
    if (!self.observersRegistered) return;
    self.observersRegistered = NO;
    [[NSNotificationCenter defaultCenter] removeObserver:self];
    [[[NSWorkspace sharedWorkspace] notificationCenter] removeObserver:self];
    [[NSDistributedNotificationCenter defaultCenter] removeObserver:self];
}

- (void)handleDidFinishLaunching:(NSNotification *)notification {
    // Defeat the launch race with Wails AppDelegate's applicationWillFinishLaunching:,
    // which forces NSApplicationActivationPolicyRegular while OnStartup runs concurrently.
    BOOL changed = ADBQEnsureAccessoryPolicy();
    if (changed || self.statusItem == nil) {
        [self scheduleRebuild];
    }
}

- (void)handleEnvironmentChange:(NSNotification *)notification {
    [self scheduleRebuild];
}

- (void)scheduleRebuild {
    self.rebuildGeneration += 1;
    NSUInteger gen = self.rebuildGeneration;
    // Give WindowServer and Control Center a beat to rebuild Spaces and the
    // full-screen menu bar host after unlock, wake, or display changes.
    dispatch_after(dispatch_time(DISPATCH_TIME_NOW, (int64_t)(500 * NSEC_PER_MSEC)), dispatch_get_main_queue(), ^{
        if (controller != self || self.rebuildGeneration != gen) return;
        if (self.menuOpen) {
            self.rebuildPending = YES;
            return;
        }
        [self installStatusItem];
    });
}

- (void)handleStatusClick:(NSStatusBarButton *)sender {
    if (self.menuOpen || sender == nil) return;
    ADBQEnsureAccessoryPolicy();
    // Safety net if the user manually hid the app (e.g. Cmd+H): Cocoa's
    // NSPopupMenuWindow can fail to appear over full-screen Spaces while NSApp
    // is hidden. Because closing the window orders it out rather than hiding
    // NSApp, unhiding without activation will not surface a closed window or
    // yank the user out of a full-screen Space.
    if ([NSApp isHidden]) {
        [NSApp unhideWithoutActivation];
    }

    NSMenu *menu = [[[NSMenu alloc] initWithTitle:@"adbq"] autorelease];
    menu.delegate = self;
    [self populateMenu:menu];
    if (menu.numberOfItems == 0) return;

    self.menuOpen = YES;
    self.activeRootMenu = menu;
    self.rootMenuWindow = nil;

    // AppKit ignores action clicks on an NSMenuItem that also has a submenu.
    // Monitor mouse-up / Return while tracking so clicking directly on a
    // clickable submenu parent (e.g. an app row → Start with Frida) runs its
    // primary action and closes the menu, while hovering into its submenu still
    // lets the user pick any secondary action normally.
    ADBQStatusMenu *menuSelf = self;
    self.clickMonitor = [NSEvent addLocalMonitorForEventsMatchingMask:(NSEventMaskLeftMouseUp | NSEventMaskKeyDown)
                                                              handler:^NSEvent *(NSEvent *event) {
        NSMenu *root = menuSelf.activeRootMenu;
        if (root == nil) return event;
        NSMenuItem *hi = root.highlightedItem;
        if (hi == nil || !hi.enabled || hi.submenu == nil || hi.tag <= 0) {
            return event;
        }
        if (hi.submenu.highlightedItem != nil) {
            return event;
        }
        if (event.type == NSEventTypeKeyDown) {
            if (event.keyCode != 36 && event.keyCode != 76) return event;
        } else if (event.type == NSEventTypeLeftMouseUp) {
            NSPoint pt = [NSEvent mouseLocation];
            if (menuSelf.rootMenuWindow != nil && menuSelf.rootMenuWindow.visible) {
                if (!NSPointInRect(pt, menuSelf.rootMenuWindow.frame)) return event;
            } else {
                NSWindow *win = event.window;
                if (win != nil && (win.level < NSPopUpMenuWindowLevel || !NSPointInRect(pt, win.frame))) {
                    return event;
                }
            }
        }
        NSInteger tag = hi.tag;
        [root cancelTrackingWithoutAnimation];
        dispatch_async(dispatch_get_main_queue(), ^{
            ADBQMenuClick(tag);
        });
        return nil;
    }];

    // Attach the fresh menu only for this click and present it through
    // NSStatusItem's native path so AppKit anchors directly below the menu bar
    // (notched, external, or full-screen) without clipping or late-revealing
    // the top row. Detached immediately on close in finishMenuTracking.
    self.statusItem.menu = menu;
    [sender performClick:nil];
    [self finishMenuTracking];
}

- (void)finishMenuTracking {
    if (!self.menuOpen && self.statusItem.menu == nil && self.clickMonitor == nil) return;
    if (self.clickMonitor != nil) {
        [NSEvent removeMonitor:self.clickMonitor];
        self.clickMonitor = nil;
    }
    if (self.statusItem.menu != nil) {
        self.statusItem.menu = nil;
    }
    self.activeRootMenu = nil;
    self.rootMenuWindow = nil;
    self.menuOpen = NO;

    if (self.rebuildPending) {
        self.rebuildPending = NO;
        [self scheduleRebuild];
    }
}

- (void)menuDidClose:(NSMenu *)menu {
    if (menu == self.activeRootMenu) {
        [self finishMenuTracking];
    }
}

- (void)menu:(NSMenu *)menu willHighlightItem:(NSMenuItem *)item {
    if (menu != self.activeRootMenu || item == nil) return;
    if (self.rootMenuWindow != nil && self.rootMenuWindow.visible) return;
    NSPoint pt = [NSEvent mouseLocation];
    for (NSWindow *win in [NSApp windows]) {
        if (win.visible && win.level >= NSPopUpMenuWindowLevel && NSPointInRect(pt, win.frame)) {
            self.rootMenuWindow = win;
            break;
        }
    }
}

- (void)populateMenu:(NSMenu *)menu {
    char *snapshot = ADBQMenuSnapshot();
    if (snapshot == NULL) return;
    NSData *data = [NSData dataWithBytes:snapshot length:strlen(snapshot)];
    free(snapshot);
    NSArray *rows = [NSJSONSerialization JSONObjectWithData:data options:0 error:NULL];
    [menu removeAllItems];
    if (rows != nil) [self addRows:rows toMenu:menu];
}

- (void)addRows:(NSArray *)rows toMenu:(NSMenu *)menu {
    menu.autoenablesItems = NO;
    for (NSDictionary *row in rows) {
        if ([row[@"separator"] boolValue]) {
            [menu addItem:[NSMenuItem separatorItem]];
            continue;
        }
        NSNumber *identifier = row[@"id"];
        NSMenuItem *item = [[[NSMenuItem alloc] initWithTitle:row[@"title"]
                                                    action:identifier ? @selector(runItem:) : NULL
                                             keyEquivalent:@""] autorelease];
        item.enabled = ![row[@"disabled"] boolValue];
        item.state = [row[@"checked"] boolValue] ? NSControlStateValueOn : NSControlStateValueOff;
        if ([row[@"alternate"] boolValue]) {
            item.alternate = YES;
            item.keyEquivalentModifierMask = NSEventModifierFlagOption;
        } else {
            // AppKit requires the primary item preceding an alternate to have
            // an empty modifier mask when keyEquivalent is @"".
            item.keyEquivalentModifierMask = 0;
        }
        if (identifier) {
            item.target = self;
            item.tag = identifier.integerValue;
        }
        NSString *symbol = row[@"icon"];
        if (@available(macOS 11.0, *)) {
            if (symbol) {
                static NSImageSymbolConfiguration *symConfig = nil;
                if (!symConfig) {
                    symConfig = [[NSImageSymbolConfiguration configurationWithPointSize:13 weight:NSFontWeightRegular] retain];
                }
                NSImage *icon = [NSImage imageWithSystemSymbolName:symbol accessibilityDescription:nil];
                item.image = [icon imageWithSymbolConfiguration:symConfig];
            }
        }
        NSArray *children = row[@"children"];
        if (children.count > 0) {
            NSMenu *submenu = [[[NSMenu alloc] initWithTitle:item.title] autorelease];
            [self addRows:children toMenu:submenu];
            item.submenu = submenu;
        }
        if (identifier) {
            item.tag = identifier.integerValue;
        }
        [menu addItem:item];
    }
}

- (void)runItem:(NSMenuItem *)item {
    ADBQMenuClick(item.tag);
}

- (void)dealloc {
    [self finishMenuTracking];
    [self unregisterObservers];
    [self removeStatusItem];
    [super dealloc];
}

@end

void ADBQMountMenu(void) {
    dispatch_async(dispatch_get_main_queue(), ^{
        if (controller) return;
        controller = [[ADBQStatusMenu alloc] init];
        [controller registerObservers];
        [controller installStatusItem];
    });
}

void ADBQUnmountMenu(void) {
    dispatch_async(dispatch_get_main_queue(), ^{
        if (!controller) return;
        controller.rebuildGeneration += 1;
        [controller unregisterObservers];
        [controller removeStatusItem];
        [controller release];
        controller = nil;
    });
}
