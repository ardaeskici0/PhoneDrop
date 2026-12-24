//go:build windows

package main

import (
	"os"
	"path/filepath"
	"syscall"
	"testing"
	"unsafe"
)

// Runs the Windows-only code for real (on Windows, or under Wine).
func TestWindowsPieces(t *testing.T) {
	if f, err := freeSpace(shareDir()); err != nil || f <= 0 {
		t.Errorf("free space: %d %v", f, err)
	}
	args := windowSizeArgs()
	t.Log("window:", args)
	if len(args) == 0 {
		t.Error("no window size")
	}
	d := filepath.Join(shareDir(), "hidden")
	os.Mkdir(d, 0o755)
	hideOnWindows(d)
	p, _ := syscall.UTF16PtrFromString(d)
	if a, _ := syscall.GetFileAttributes(p); a&syscall.FILE_ATTRIBUTE_HIDDEN == 0 {
		t.Error("temporary folder isn't hidden")
	}
}

func TestWindowsRegistryRules(t *testing.T) {
	exe, _ := os.Executable()
	adv := syscall.NewLazyDLL("advapi32.dll")
	const key = `Software\PhoneDropTest`
	kp, _ := syscall.UTF16PtrFromString(key)
	var h syscall.Handle
	if r, _, _ := adv.NewProc("RegCreateKeyExW").Call(uintptr(syscall.HKEY_CURRENT_USER), uintptr(unsafe.Pointer(kp)), 0, 0, 0, 0xF003F, 0, uintptr(unsafe.Pointer(&h)), 0); r != 0 {
		t.Fatal("create key", r)
	}
	defer adv.NewProc("RegDeleteKeyW").Call(uintptr(syscall.HKEY_CURRENT_USER), uintptr(unsafe.Pointer(kp)))
	set := func(name, val string) {
		n, _ := syscall.UTF16PtrFromString(name)
		v, _ := syscall.UTF16FromString(val)
		adv.NewProc("RegSetValueExW").Call(uintptr(h), uintptr(unsafe.Pointer(n)), 0, 1, uintptr(unsafe.Pointer(&v[0])), uintptr(len(v)*2))
	}
	long := make([]byte, 20000) // longer than the first buffer
	for i := range long {
		long[i] = 'x'
	}
	set("{A}", "v2.31|Name="+string(long)+"|")
	set("{B}", "v2.31|Action=Allow|Active=TRUE|Dir=In|Profile=Private|App="+exe+"|Name="+fwRule+"|")
	set("{C}", "v2.31|App=C:\\Test Çğış Iı\\x.exe|")
	got, err := registryStrings(syscall.HKEY_CURRENT_USER, key)
	if err != nil || len(got) != 3 || len(got[0]) < 20000 || got[2] != "v2.31|App=C:\\Test Çğış Iı\\x.exe|" {
		t.Fatalf("read %d values, err %v", len(got), err)
	}
	if !firewallLetsUsIn(got, exe) {
		t.Error("rule not recognised")
	}
}

func TestWindowsFoldersAndTools(t *testing.T) {
	for _, p := range []string{system32("netsh.exe"), system32("rundll32.exe"), powershell()} {
		if st, err := os.Stat(p); err != nil || st.IsDir() || !filepath.IsAbs(p) {
			t.Errorf("%s: %v", p, err)
		}
	}
	home, _ := os.UserHomeDir()
	for d, want := range map[string]bool{
		`C:\`: true, `C:\Users`: true, `c:\windows`: true, `C:\Windows\Temp`: true, `C:\Program Files\x`: true, home: true,
		home + `\AppData\Local\x`: true, home + `\Downloads\PhoneDrop`: false, home + `\Pictures`: false, `D:\Phone`: false, `C:\Windows photos`: false,
	} {
		if got := checkFolder(d) != nil; got != want {
			t.Errorf("%s refused=%v, want %v", d, got, want)
		}
	}
}
