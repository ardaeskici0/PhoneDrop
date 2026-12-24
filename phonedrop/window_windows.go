//go:build windows

package main

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
	"unsafe"
)

// findAppBrowser returns Edge (built into Windows 10/11) or, failing that, Chrome.
func findAppBrowser() string {
	var cands []string
	for _, env := range []string{"ProgramFiles(x86)", "ProgramFiles", "LocalAppData"} {
		if d := os.Getenv(env); d != "" {
			cands = append(cands,
				filepath.Join(d, `Microsoft\Edge\Application\msedge.exe`),
				filepath.Join(d, `Google\Chrome\Application\chrome.exe`))
		}
	}
	for _, c := range cands {
		if st, err := os.Stat(c); err == nil && !st.IsDir() {
			return c
		}
	}
	return ""
}

// openWindow shows PhoneDrop in its own app window (no tabs, no address bar)
// and blocks until that window is closed. Returns false if it could not
// track the window (e.g. fell back to the default browser).
func openWindow(u string) bool {
	exe := findAppBrowser()
	if exe == "" {
		exec.Command(system32("rundll32.exe"), "url.dll,FileProtocolHandler", u).Start()
		return false
	}
	profile := filepath.Join(os.Getenv("LocalAppData"), appName, "window")
	os.MkdirAll(profile, 0o755)
	args := []string{
		"--app=" + u,
		"--user-data-dir=" + profile,
		"--no-first-run",
		"--no-default-browser-check",
		"--disable-background-mode",
		// Otherwise Edge slows a minimized window down to one check a minute, and
		// notifications and link requests would show up late.
		"--disable-background-timer-throttling",
		"--disable-backgrounding-occluded-windows",
		"--disable-renderer-backgrounding",
		"--disable-extensions",
		"--disable-sync",
		"--disable-features=Translate,msEdgeSidebarV2,msHubApps,msImplicitSignin,msUndersideButton,IntensiveWakeUpThrottling,CalculateNativeWinOcclusion",
		"--disable-session-crashed-bubble",
	}
	args = append(args, windowSizeArgs()...)
	cmd := exec.Command(exe, args...)
	if err := cmd.Start(); err != nil {
		exec.Command(system32("rundll32.exe"), "url.dll,FileProtocolHandler", u).Start()
		return false
	}
	cmd.Wait()
	return true
}

// showInExplorer opens Explorer with the file selected. Windows paths can't contain '"',
// so quoting is safe, and explorer.exe parses this itself (no command shell involved).
func showInExplorer(p string) {
	c := exec.Command("explorer")
	c.SysProcAttr = &syscall.SysProcAttr{CmdLine: `explorer /select,"` + p + `"`}
	c.Start()
}

// windowSizeArgs fits the window to the screen it opens on (taskbar excluded):
// up to 1280×920, never more than 92% of the free area, maximized on small screens.
func windowSizeArgs() []string {
	type rect struct{ L, T, R, B int32 }
	var wa rect
	r, _, _ := syscall.NewLazyDLL("user32.dll").NewProc("SystemParametersInfoW").Call(0x30, 0, uintptr(unsafe.Pointer(&wa)), 0)
	w, h := int(wa.R-wa.L), int(wa.B-wa.T)
	if r == 0 || w <= 0 || h <= 0 {
		return []string{"--window-size=1200,800"}
	}
	if w < 1000 || h < 640 {
		return []string{"--start-maximized"}
	}
	ww, wh := min(1280, w*92/100), min(920, h*92/100)
	x, y := int(wa.L)+(w-ww)/2, int(wa.T)+(h-wh)/2
	return []string{fmt.Sprintf("--window-size=%d,%d", ww, wh), fmt.Sprintf("--window-position=%d,%d", x, y)}
}

// openWithDefaultApp opens a file the way double-clicking it would.
func openWithDefaultApp(p string) {
	c := exec.Command("explorer")
	c.SysProcAttr = &syscall.SysProcAttr{CmdLine: `explorer "` + p + `"`}
	c.Start()
}

// markDownloaded adds Windows' "came from another computer" mark (Mark of the Web),
// so Office opens received documents in Protected View and SmartScreen checks programs.
func markDownloaded(p string) {
	os.WriteFile(p+":Zone.Identifier", []byte("[ZoneTransfer]\r\nZoneId=3\r\n"), 0o644)
}

// hideOnWindows hides PhoneDrop's temporary folders from Explorer.
func hideOnWindows(p string) {
	if ptr, err := syscall.UTF16PtrFromString(p); err == nil {
		syscall.SetFileAttributes(ptr, syscall.FILE_ATTRIBUTE_HIDDEN)
	}
}

func showError(msg string) {
	user32 := syscall.NewLazyDLL("user32.dll")
	mb := user32.NewProc("MessageBoxW")
	t, _ := syscall.UTF16PtrFromString("PhoneDrop")
	m, _ := syscall.UTF16PtrFromString(msg)
	mb.Call(0, uintptr(unsafe.Pointer(m)), uintptr(unsafe.Pointer(t)), 0x10)
}
