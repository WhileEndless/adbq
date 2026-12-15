//go:build darwin && cgo && (dev || production)

package menubar

/*
#cgo LDFLAGS: -framework Cocoa -framework CoreGraphics -framework ApplicationServices

int ADBQTryFocusProcess(int pid, int tryFallback);
*/
import "C"

import "time"

// FocusProcess waits for pid to create a window on any Space (up to 15s,
// cancelling early if done closes) and activates it so externally spawned GUI
// tools such as scrcpy come to the foreground on macOS.
func FocusProcess(pid int, done <-chan struct{}) {
	if pid <= 0 {
		return
	}
	go func() {
		deadline := time.NewTimer(15 * time.Second)
		defer deadline.Stop()
		tick := time.NewTicker(100 * time.Millisecond)
		defer tick.Stop()
		attemptsAfterWindow := 0
		for {
			fallback := 0
			if attemptsAfterWindow >= 2 {
				fallback = 1
			}
			switch int(C.ADBQTryFocusProcess(C.int(pid), C.int(fallback))) {
			case 1:
				return
			case 2:
				attemptsAfterWindow++
				if attemptsAfterWindow >= 15 {
					return
				}
			case -1:
				return
			}
			select {
			case <-done:
				return
			case <-deadline.C:
				return
			case <-tick.C:
			}
		}
	}()
}
