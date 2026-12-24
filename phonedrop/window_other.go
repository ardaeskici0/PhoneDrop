//go:build !windows

package main

import (
	"fmt"
	"os/exec"
	"runtime"
)

func openWindow(u string) bool {
	if runtime.GOOS == "darwin" {
		exec.Command("open", u).Start()
	} else {
		exec.Command("xdg-open", u).Start()
	}
	return false
}

func showError(msg string) { fmt.Println("ERROR:", msg) }

func showInExplorer(p string) {}

func openWithDefaultApp(p string) { exec.Command("xdg-open", p).Start() }
func markDownloaded(p string)     {}
func hideOnWindows(p string)      {}
