package main

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
)

var stable = regexp.MustCompile(`^(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)$`)

func parseVersion(value string) (string, error) {
	version := strings.TrimPrefix(strings.TrimSpace(value), "v")
	if !stable.MatchString(version) {
		return "", fmt.Errorf("expected stable desktop X.Y.Z, got %q", version)
	}
	return version, nil
}

// DesktopStartupRecovery records the version once the desktop backend is ready.
// This also works for portable AppImages, Scoop, Nix and custom install paths.
func (u updater) detect() (string, error) {
	root := filepath.Dir(u.dir)
	if data, err := os.ReadFile(u.path("desktop-home")); err == nil {
		root = string(data)
	} else if !os.IsNotExist(err) {
		return "", err
	}
	marker := filepath.Join(root, "userdata", "desktop-last-started-version")
	if data, err := os.ReadFile(marker); err == nil {
		return parseVersion(string(data))
	} else if !os.IsNotExist(err) {
		return "", err
	}
	// Best effort before the first launch. Never guess from a server CLI or the latest release.
	var candidates []string
	switch runtime.GOOS {
	case "darwin":
		for _, dir := range []string{"/Applications", filepath.Join(u.home, "Applications")} {
			for _, app := range []string{"T3 Code.app", "T3 Code (Beta).app"} {
				plist := filepath.Join(dir, app, "Contents", "Info.plist")
				if b, err := exec.Command("/usr/libexec/PlistBuddy", "-c", "Print :CFBundleShortVersionString", plist).Output(); err == nil {
					candidates = append(candidates, string(b))
				}
			}
		}
	case "windows":
		out, err := powershell(`
    $paths = @("$env:LOCALAPPDATA\Programs\t3code","$env:LOCALAPPDATA\Programs\T3 Code","$env:ProgramFiles\T3 Code","$env:LOCALAPPDATA\Programs\T3 Code (Beta)","$env:ProgramFiles\T3 Code (Beta)","$HOME\scoop\apps\t3code\current")
    if ($env:SCOOP) { $paths += "$env:SCOOP\apps\t3code\current" }
    foreach ($path in $paths) {
      foreach ($name in @('T3 Code (Beta).exe','T3 Code.exe')) {
        $exe = Join-Path $path $name
        if (Test-Path -LiteralPath $exe) { (Get-Item -LiteralPath $exe).VersionInfo.ProductVersion }
      }
    }`)
		if err == nil {
			candidates = strings.Fields(out)
		}
	case "linux":
		if b, err := exec.Command("dpkg-query", "-W", "-f=${db:Status-Status} ${Version}", "t3code").Output(); err == nil && strings.HasPrefix(string(b), "installed ") {
			candidates = append(candidates, strings.TrimPrefix(string(b), "installed "))
		}
		if b, err := exec.Command("pacman", "-Q", "t3code-bin").Output(); err == nil {
			if fields := strings.Fields(string(b)); len(fields) == 2 {
				candidates = append(candidates, regexp.MustCompile(`-[0-9.]+$`).ReplaceAllString(fields[1], ""))
			}
		}
	}
	var detected string
	for _, value := range candidates {
		v, err := parseVersion(value)
		if err != nil {
			return "", err
		}
		if detected != "" && detected != v {
			return "", errors.New("multiple installations: launch the desired T3 Code desktop first")
		}
		detected = v
	}
	if detected == "" {
		return "", fmt.Errorf("launch stable T3 Code once, then run update (missing %s)", marker)
	}
	return detected, nil
}
