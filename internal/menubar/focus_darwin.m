//go:build darwin && cgo && (dev || production)

#import <ApplicationServices/ApplicationServices.h>
#import <Cocoa/Cocoa.h>
#import <CoreGraphics/CoreGraphics.h>
#import <errno.h>
#import <signal.h>

// ADBQTryFocusProcess inspects pid and, once it has both registered as a
// regular Cocoa app and created a real window on any Space, brings it to the
// foreground so externally spawned tools such as scrcpy receive focus on macOS.
//
// Return values:
//   1  target is confirmed active (focused)
//   2  window found and activation requested (retry briefly to confirm)
//   0  process is still starting up (no regular app or window yet)
//  -1  process has exited
int ADBQTryFocusProcess(int pid, int tryFallback) {
    if (pid <= 0) return -1;
    if (kill(pid, 0) != 0 && errno == ESRCH) return -1;

    @autoreleasepool {
        // Use kCGWindowListOptionAll (not OnScreenOnly) so a window that opens
        // on a desktop Space while the user is in a foreign Full-Screen Space
        // is still detected and activated.
        BOOL hasWindow = NO;
        CFArrayRef list = CGWindowListCopyWindowInfo(
            kCGWindowListOptionAll | kCGWindowListExcludeDesktopElements,
            kCGNullWindowID);
        if (list != NULL) {
            NSArray *windows = (NSArray *)list;
            for (NSDictionary *win in windows) {
                NSNumber *owner = win[(id)kCGWindowOwnerPID];
                if (owner == nil || owner.intValue != pid) continue;
                NSNumber *layer = win[(id)kCGWindowLayer];
                int l = layer != nil ? layer.intValue : 0;
                if (l < 0 || l >= 25) continue;
                NSDictionary *boundsDict = win[(id)kCGWindowBounds];
                CGRect bounds = CGRectZero;
                if (boundsDict != nil && CGRectMakeWithDictionaryRepresentation((CFDictionaryRef)boundsDict, &bounds)) {
                    if (bounds.size.width >= 50.0 && bounds.size.height >= 50.0) {
                        hasWindow = YES;
                        break;
                    }
                }
            }
            CFRelease(list);
        }

        __block int result = 0;
        void (^activate)(void) = ^{
            NSRunningApplication *target = [NSRunningApplication runningApplicationWithProcessIdentifier:pid];
            if (target == nil) {
                result = 0;
                return;
            }
            if (target.terminated) {
                result = -1;
                return;
            }
            if (!hasWindow || target.activationPolicy == NSApplicationActivationPolicyProhibited) {
                result = 0;
                return;
            }
            if (target.active) {
                result = 1;
                return;
            }

            // If adbq itself is currently active, yield activation first so
            // macOS 14+ cooperative activation transfers smoothly.
            if (@available(macOS 14.0, *)) {
                if ([NSApp isActive]) {
                    [NSApp yieldActivationToApplication:target];
                }
            }
            [target activateWithOptions:NSApplicationActivateAllWindows];

            if (!target.active && tryFallback) {
                ProcessSerialNumber psn = {0, 0};
#pragma clang diagnostic push
#pragma clang diagnostic ignored "-Wdeprecated-declarations"
                if (GetProcessForPID(pid, &psn) == noErr) {
                    SetFrontProcessWithOptions(&psn, 0);
                }
#pragma clang diagnostic pop
            }
            result = target.active ? 1 : 2;
        };

        if ([NSThread isMainThread]) {
            activate();
        } else {
            dispatch_sync(dispatch_get_main_queue(), activate);
        }
        return result;
    }
}
