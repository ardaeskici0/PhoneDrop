//go:build windows

package main

import (
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"unsafe"
)

const oldFwRule = "PhoneDrop (phone access)"

func hidden(name string, args ...string) *exec.Cmd {
	c := exec.Command(name, args...)
	c.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: 0x08000000}
	return c
}

// lanIfIndex is the Windows interface number of the Wi-Fi/LAN adapter the phone uses.
func lanIfIndex() int {
	ip := net.ParseIP(lanIP())
	ifs, _ := net.Interfaces()
	for _, ifc := range ifs {
		addrs, _ := ifc.Addrs()
		for _, a := range addrs {
			if n, ok := a.(*net.IPNet); ok && n.IP.Equal(ip) {
				return ifc.Index
			}
		}
	}
	return 0
}

// networkKind is what Windows calls the current network: Private, Public, DomainAuthenticated
// (managed by a company or school), or "" if it can't tell.
func networkKind() string {
	idx := lanIfIndex()
	if idx <= 0 {
		return ""
	}
	out, err := hidden(powershell(), "-NoProfile", "-NonInteractive", "-Command",
		"(Get-NetConnectionProfile -InterfaceIndex "+strconv.Itoa(idx)+" -ErrorAction Stop).NetworkCategory").Output()
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(out))
}

// system32 asks Windows itself where its programs are. PATH and %SystemRoot% can be changed by
// any program running as this user, and one of our helpers runs with administrator rights.
func system32(parts ...string) string {
	buf := make([]uint16, 300)
	n, _, _ := syscall.NewLazyDLL("kernel32.dll").NewProc("GetSystemDirectoryW").Call(uintptr(unsafe.Pointer(&buf[0])), uintptr(len(buf)))
	dir := `C:\Windows\System32`
	if n > 0 && int(n) < len(buf) {
		dir = syscall.UTF16ToString(buf[:n])
	}
	return filepath.Join(append([]string{dir}, parts...)...)
}

func powershell() string { return system32("WindowsPowerShell", "v1.0", "powershell.exe") }

const fwRulesKey = `SYSTEM\CurrentControlSet\Services\SharedAccess\Parameters\FirewallPolicy\FirewallRules`

func firewallRuleMissing() bool {
	exe, err := os.Executable()
	if err != nil {
		return false
	}
	rules, err := registryStrings(syscall.HKEY_LOCAL_MACHINE, fwRulesKey)
	if err != nil {
		return false // can't tell: don't show a warning that may be wrong
	}
	return !firewallLetsUsIn(rules, exe)
}

// registryStrings returns every text value under a registry key.
func registryStrings(root syscall.Handle, path string) ([]string, error) {
	var key syscall.Handle
	pp, err := syscall.UTF16PtrFromString(path)
	if err != nil {
		return nil, err
	}
	if err := syscall.RegOpenKeyEx(root, pp, 0, syscall.KEY_READ, &key); err != nil {
		return nil, err
	}
	defer syscall.RegCloseKey(key)
	enum := syscall.NewLazyDLL("advapi32.dll").NewProc("RegEnumValueW")
	name := make([]uint16, 16384) // the longest a value name can be
	data := make([]uint16, 4096)
	var out []string
	for i := uint32(0); ; {
		nameLen, dataLen, kind := uint32(len(name)), uint32(len(data)*2), uint32(0)
		r, _, _ := enum.Call(uintptr(key), uintptr(i), uintptr(unsafe.Pointer(&name[0])), uintptr(unsafe.Pointer(&nameLen)), 0,
			uintptr(unsafe.Pointer(&kind)), uintptr(unsafe.Pointer(&data[0])), uintptr(unsafe.Pointer(&dataLen)))
		switch syscall.Errno(r) {
		case 0:
			if kind == syscall.REG_SZ || kind == syscall.REG_EXPAND_SZ {
				out = append(out, syscall.UTF16ToString(data[:dataLen/2]))
			}
			i++
		case syscall.ERROR_MORE_DATA:
			data = make([]uint16, max(int(dataLen/2)+1, 2*len(data)))
		case syscall.Errno(259): // ERROR_NO_MORE_ITEMS
			return out, nil
		default:
			return out, syscall.Errno(r)
		}
	}
}

// fixFirewall restarts PhoneDrop.exe elevated (one Windows "Yes" prompt) with fixed
// arguments; the elevated copy runs netsh/PowerShell directly, with no command shell
// parsing anything built from file paths.
func fixFirewall(makePrivate bool) error {
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	mp := "0"
	if makePrivate {
		mp = "1"
	}
	args := "--setup-network " + strconv.Itoa(lanIfIndex()) + " " + mp
	shell32 := syscall.NewLazyDLL("shell32.dll")
	proc := shell32.NewProc("ShellExecuteW")
	verb, _ := syscall.UTF16PtrFromString("runas")
	file, _ := syscall.UTF16PtrFromString(exe)
	params, _ := syscall.UTF16PtrFromString(args)
	r, _, _ := proc.Call(0, uintptr(unsafe.Pointer(verb)), uintptr(unsafe.Pointer(file)),
		uintptr(unsafe.Pointer(params)), 0, 0)
	if r <= 32 {
		return syscall.Errno(r)
	}
	return nil
}

// runSetupNetwork is what the elevated copy does, then it exits.
// args: <interface index> <1 to mark that network Private, else 0>
func runSetupNetwork(args []string) {
	exe, err := os.Executable()
	if err != nil {
		return
	}
	netsh := system32("netsh.exe")
	hidden(netsh, "advfirewall", "firewall", "delete", "rule", "name=all", "program="+exe).Run()
	hidden(netsh, "advfirewall", "firewall", "delete", "rule", "name="+oldFwRule).Run()
	hidden(netsh, "advfirewall", "firewall", "add", "rule", "name="+fwRule, "dir=in", "action=allow",
		"enable=yes", "profile=private", "program="+exe, "protocol=tcp",
		fmt.Sprintf("localport=%d-%d", basePort, basePort+portTries-1)).Run()
	if len(args) >= 2 && args[1] == "1" {
		if idx, err := strconv.Atoi(args[0]); err == nil && idx > 0 {
			// Loaded by its full path, so a module of the same name in the user's folder isn't used.
			module := system32("WindowsPowerShell", "v1.0", "Modules", "NetConnection", "NetConnection.psd1")
			hidden(powershell(), "-NoProfile", "-NonInteractive", "-Command",
				"Import-Module '"+module+"' -ErrorAction SilentlyContinue; Set-NetConnectionProfile -InterfaceIndex "+strconv.Itoa(idx)+" -NetworkCategory Private").Run()
		}
	}
}

// pickFolder shows the Windows "Browse for folder" dialog on top of everything.
// Returns "" if the user cancels.
func pickFolder(current string) (string, error) {
	script := `Add-Type -AssemblyName System.Windows.Forms
[Console]::OutputEncoding = [Text.Encoding]::UTF8
$owner = New-Object System.Windows.Forms.Form -Property @{TopMost = $true; ShowInTaskbar = $false}
$d = New-Object System.Windows.Forms.FolderBrowserDialog
$d.Description = 'Choose where PhoneDrop saves files from your phone'
$d.ShowNewFolderButton = $true
$d.SelectedPath = $env:PD_CUR
if ($d.ShowDialog($owner) -eq [System.Windows.Forms.DialogResult]::OK) { [Console]::Out.Write($d.SelectedPath) }`
	c := hidden(powershell(), "-NoProfile", "-STA", "-ExecutionPolicy", "Bypass", "-Command", script)
	c.Env = append(os.Environ(), "PD_CUR="+current)
	out, err := c.Output()
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(strings.TrimPrefix(string(out), "\ufeff")), nil
}
