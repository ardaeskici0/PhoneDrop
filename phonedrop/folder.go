package main

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"time"
)

var errTooBroad = errors.New("pick a folder inside your user folder, not the whole user folder or drive")

var errSystemFolder = errors.New("this folder belongs to Windows or your programs")

// guardedFolders hold settings and programs. That includes PhoneDrop's own settings, where the
// PC's private key is: a linked phone can fetch every file in the shared folder.
func guardedFolders() []string {
	home, _ := os.UserHomeDir()
	out := []string{settingsDir()}
	if cfg, err := os.UserConfigDir(); err == nil {
		out = append(out, cfg)
	}
	if runtime.GOOS == "windows" {
		out = append(out, filepath.Join(home, "AppData"))
		for _, v := range []string{"LocalAppData", "SystemRoot", "ProgramFiles", "ProgramFiles(x86)", "ProgramData"} {
			out = append(out, os.Getenv(v))
		}
	}
	return out
}

// tooSensitive: a whole drive, the user folder or anything above it, or inside a guarded folder.
func tooSensitive(d, home string, guarded []string) bool {
	inside := func(p, dir string) bool {
		p, dir = strings.ToLower(filepath.Clean(p)), strings.ToLower(filepath.Clean(dir))
		return p == dir || strings.HasPrefix(p, strings.TrimSuffix(dir, string(filepath.Separator))+string(filepath.Separator))
	}
	d = filepath.Clean(d)
	if d == filepath.Dir(d) || (home != "" && inside(home, d)) {
		return true
	}
	return slices.ContainsFunc(guarded, func(g string) bool { return g != "" && inside(d, g) })
}

// checkFolder refuses folders that a phone shouldn't see, also when a link points there.
func checkFolder(d string) error {
	home, _ := os.UserHomeDir()
	real, err := filepath.EvalSymlinks(d)
	if err != nil {
		real = d
	}
	for _, p := range []string{d, real} {
		if tooSensitive(p, home, nil) {
			return errTooBroad
		}
		if tooSensitive(p, home, guardedFn()) {
			return errSystemFolder
		}
	}
	return nil
}

var guardedFn = guardedFolders // replaced in tests

// shareDir is the folder files are received into and shared from.
func shareDir() string {
	dirMu.RLock()
	defer dirMu.RUnlock()
	return shareDirV
}

func folderConfigPath() string {
	cfg, err := os.UserConfigDir()
	if err != nil {
		return ""
	}
	return filepath.Join(cfg, appName, "folder.txt")
}

func loadSavedFolder() string {
	p := folderConfigPath()
	if p == "" {
		return ""
	}
	b, err := os.ReadFile(p)
	if err != nil {
		return ""
	}
	d := strings.TrimSpace(string(b))
	if st, err := os.Stat(d); err == nil && st.IsDir() && checkFolder(d) == nil {
		return d
	}
	return ""
}

func setShareDir(d string) error {
	d = filepath.Clean(d)
	st, err := os.Stat(d)
	if err != nil {
		return err
	}
	if !st.IsDir() {
		return os.ErrInvalid
	}
	if err := checkFolder(d); err != nil {
		return err
	}
	dirMu.Lock()
	shareDirV = d
	dirMu.Unlock()
	if p := folderConfigPath(); p != "" {
		os.MkdirAll(filepath.Dir(p), 0o700)
		os.WriteFile(p, []byte(d), 0o600)
	}
	return nil
}

// POST /api/folder — PC only. Opens the Windows folder picker, or {"reset": true}.
// A folder can't be set from a request body: only a person using the picker can choose one.
func handleFolder(w http.ResponseWriter, r *http.Request) {
	if !isLocal(r) || r.Method != http.MethodPost {
		http.Error(w, "PC only", http.StatusForbidden)
		return
	}
	var in struct {
		Reset bool `json:"reset"`
	}
	json.NewDecoder(io.LimitReader(r.Body, 8192)).Decode(&in)
	chosen := ""
	if in.Reset {
		home, _ := os.UserHomeDir()
		chosen = filepath.Join(home, "Downloads", appName)
		os.MkdirAll(chosen, 0o755)
	} else {
		// The dialog stays open as long as the person needs.
		http.NewResponseController(w).SetReadDeadline(time.Time{})
		var err error
		chosen, err = pickFolder(shareDir())
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		if chosen == "" {
			writeJSON(w, map[string]any{"cancelled": true, "folder": shareDir()})
			return
		}
	}
	if err := setShareDir(chosen); err != nil {
		http.Error(w, "That folder can’t be used: "+err.Error(), http.StatusBadRequest)
		return
	}
	writeJSON(w, map[string]any{"folder": shareDir()})
}
