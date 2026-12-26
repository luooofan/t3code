package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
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

// The desktop launches its bundled server with the same release version.
// A standalone CLI can also own server-runtime.json. Check the actual process
// before using the record, which can survive a crash or PID reuse.
func desktopBackend(pid int) bool {
	id := strconv.Itoa(pid)
	var cmdline string
	switch runtime.GOOS {
	case "linux":
		raw, err := os.ReadFile("/proc/" + id + "/cmdline")
		if err != nil {
			return false
		}
		cmdline = strings.ReplaceAll(string(raw), "\x00", " ")
	case "darwin":
		raw, err := exec.Command("/bin/ps", "-ww", "-p", id, "-o", "command=").Output()
		if err != nil {
			return false
		}
		cmdline = string(raw)
	case "windows":
		raw, err := powershell("(Get-CimInstance Win32_Process -Filter 'ProcessId = " + id + "').CommandLine")
		if err != nil {
			return false
		}
		cmdline = raw
	}
	return isDesktopCommand(cmdline)
}

func isDesktopCommand(cmdline string) bool {
	cmdline = strings.ReplaceAll(cmdline, `\`, "/")
	return strings.Contains(cmdline, "--bootstrap-fd") &&
		(strings.Contains(cmdline, "/app.asar/apps/server/dist/bin.mjs") ||
			strings.Contains(cmdline, "/server.asar/apps/server/dist/bin.mjs"))
}

func runningDesktop(state string, isDesktop func(int) bool) string {
	f, err := os.Open(filepath.Join(state, "server-runtime.json"))
	if err != nil {
		return ""
	}
	defer f.Close()
	var record struct {
		PID                   int
		ServerVersion, DevURL string
		ServiceManaged        bool
	}
	if json.NewDecoder(io.LimitReader(f, 64<<10)).Decode(&record) != nil ||
		record.PID <= 0 || record.ServerVersion == "" || record.DevURL != "" ||
		record.ServiceManaged || !isDesktop(record.PID) {
		return ""
	}
	return record.ServerVersion
}

func (u updater) detect() (string, error) {
	root := strings.TrimSpace(os.Getenv("T3CODE_HOME"))
	if root == "" {
		root = filepath.Dir(u.dir)
		if data, err := os.ReadFile(u.path("desktop-home")); err == nil {
			root = string(data)
		} else if !os.IsNotExist(err) {
			return "", err
		}
	}
	if !filepath.IsAbs(root) {
		return "", errors.New("T3CODE_HOME must be absolute")
	}
	state := filepath.Join(root, "userdata")
	if version := runningDesktop(state, desktopBackend); version != "" {
		return parseVersion(version)
	}
	return u.installedVersion(state, u.installations())
}

var packageRevision = regexp.MustCompile(`-[0-9]+(\.[0-9]+)*$`)

func (u updater) installations() []string {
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
			for _, v := range strings.Fields(out) {
				if strings.Count(v, ".") == 3 {
					v = strings.TrimSuffix(v, ".0")
				}
				candidates = append(candidates, v)
			}
		}
	case "linux":
		if b, err := exec.Command("dpkg-query", "-W", "-f=${db:Status-Status} ${Version}", "t3code").Output(); err == nil && strings.HasPrefix(string(b), "installed ") {
			candidates = append(candidates, packageRevision.ReplaceAllString(strings.TrimSpace(strings.TrimPrefix(string(b), "installed ")), ""))
		}
		if b, err := exec.Command("pacman", "-Q", "t3code-bin").Output(); err == nil {
			if fields := strings.Fields(string(b)); len(fields) == 2 {
				candidates = append(candidates, packageRevision.ReplaceAllString(fields[1], ""))
			}
		}
	}
	return candidates
}

func (u updater) installedVersion(state string, candidates []string) (string, error) {
	var detected string
	for _, value := range candidates {
		v, err := parseVersion(value)
		if err != nil {
			return "", err
		}
		if detected != "" && detected != v {
			return "", errors.New("multiple installations: launch the desired T3 Code desktop or use update --version X.Y.Z")
		}
		detected = v
	}
	if detected != "" {
		return detected, nil
	}

	// Legacy builds wrote this marker. Never let it undo a newer install
	// or override evidence of a later desktop session.
	unknown := errors.New("cannot identify desktop: open stable T3 Code and keep it running, or use update --version X.Y.Z")
	marker := filepath.Join(state, "desktop-last-started-version")
	info, err := os.Stat(marker)
	if err != nil {
		return "", unknown
	}
	for _, path := range []string{"server-runtime.json", "logs/desktop.trace.ndjson"} {
		other, err := os.Stat(filepath.Join(state, path))
		if os.IsNotExist(err) {
			continue
		}
		if err != nil || other.ModTime().After(info.ModTime()) {
			return "", unknown
		}
	}
	data, err := os.ReadFile(marker)
	if err != nil {
		return "", err
	}
	version, err := parseVersion(string(data))
	if err != nil {
		return "", err
	}
	if current := readStamp(u.live).Version; current != "" && current != version {
		return "", unknown
	}
	return version, nil
}
