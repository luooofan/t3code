package main

import (
	"encoding/xml"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
)

const label = "com.luooofan.t3-frontend"
const unit = "t3-frontend"

func run(name string, args ...string) error {
	out, err := exec.Command(name, args...).CombinedOutput()
	if err != nil {
		return fmt.Errorf("%s: %w: %s", name, err, out)
	}
	return nil
}

func writeConfig(path, text string) error {
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return err
	}
	return os.WriteFile(path, []byte(text), 0600)
}

func (u updater) schedule(enable bool) error {
	switch runtime.GOOS {
	case "darwin":
		file := filepath.Join(u.home, "Library", "LaunchAgents", label+".plist")
		domain := "gui/" + strconv.Itoa(os.Getuid())
		job := domain + "/" + label
		if run("launchctl", "print", job) == nil {
			if err := run("launchctl", "bootout", job); err != nil {
				return err
			}
		}
		if !enable {
			return removeFile(file)
		}
		var exe strings.Builder
		if err := xml.EscapeText(&exe, []byte(u.exe())); err != nil {
			return err
		}
		if err := writeConfig(file, fmt.Sprintf(`<?xml version="1.0" encoding="UTF-8"?>
<plist version="1.0"><dict>
<key>Label</key><string>%s</string>
<key>ProgramArguments</key><array><string>%s</string><string>check</string></array>
<key>RunAtLoad</key><true/>
<key>StartInterval</key><integer>3600</integer>
</dict></plist>
`, label, exe.String())); err != nil {
			return err
		}
		return run("launchctl", "bootstrap", domain, file)
	case "windows":
		if !enable {
			_, err := powershell(`if (Get-ScheduledTask -TaskName 'T3 Custom Frontend' -ErrorAction SilentlyContinue) {
     Unregister-ScheduledTask -TaskName 'T3 Custom Frontend' -Confirm:$false
   }`)
			return err
		}
		_, err := powershell(`
$me = [Security.Principal.WindowsIdentity]::GetCurrent().Name
$action = New-ScheduledTaskAction -Execute (Join-Path $HOME '.t3\frontend-updater\t3-frontend.exe') -Argument 'check'
$login = New-ScheduledTaskTrigger -AtLogOn -User $me
$hourly = New-ScheduledTaskTrigger -Once -At (Get-Date).AddHours(1) -RepetitionInterval (New-TimeSpan -Hours 1)
$principal = New-ScheduledTaskPrincipal -UserId $me -LogonType Interactive -RunLevel Limited
$options = New-ScheduledTaskSettingsSet -AllowStartIfOnBatteries -DontStopIfGoingOnBatteries -StartWhenAvailable -MultipleInstances IgnoreNew
Register-ScheduledTask -TaskName 'T3 Custom Frontend' -Action $action -Trigger @($login,$hourly) -Principal $principal -Settings $options -Force | Out-Null`)
		return err
	default:
		return u.linuxSchedule(enable)
	}
}

func powershell(code string) (string, error) {
	out, err := exec.Command("powershell.exe", "-NoProfile", "-NonInteractive", "-Command", "$ErrorActionPreference='Stop'; "+code).CombinedOutput()
	if err != nil {
		return "", fmt.Errorf("PowerShell: %w: %s", err, out)
	}
	return string(out), nil
}

func (u updater) autostart() string {
	return filepath.Join(u.home, ".config", "autostart", unit+".desktop")
}

func (u updater) linuxSchedule(enable bool) error {
	dir := filepath.Join(u.home, ".config", "systemd", "user")
	timer := filepath.Join(dir, unit+".timer")
	service := filepath.Join(dir, unit+".service")
	if !enable {
		if err := removeFile(u.autostart()); err != nil {
			return err
		}
		if _, err := os.Stat(timer); os.IsNotExist(err) {
			return nil
		}
		if err := run("systemctl", "--user", "disable", "--now", unit+".timer"); err != nil {
			return err
		}
		if err := removeFile(timer); err != nil {
			return err
		}
		if err := removeFile(service); err != nil {
			return err
		}
		return run("systemctl", "--user", "daemon-reload")
	}
	if run("systemctl", "--user", "show", "--property=Version") != nil {
		// Desktops without a user service manager start an hourly loop on login.
		exe := strings.NewReplacer("\\", "\\\\\\\\", "\"", "\\\\\"", "$", "\\\\$", "\x60", "\\\\\x60", "%", "%%").Replace(u.exe())
		fmt.Println("Using desktop autostart from the next login (no systemd user session).")
		return writeConfig(u.autostart(), fmt.Sprintf("[Desktop Entry]\nType=Application\nName=T3 Custom Frontend\nExec=\"%s\" watch\n", exe))
	}
	if err := removeFile(u.autostart()); err != nil {
		return err
	}
	if err := writeConfig(service, `[Unit]
Description=Update T3 Code custom frontend
[Service]
Type=oneshot
ExecStart="%h/.t3/frontend-updater/t3-frontend" check
TimeoutStartSec=30min
`); err != nil {
		return err
	}
	if err := writeConfig(timer, `[Unit]
Description=Check T3 Code custom frontend at login and hourly
[Timer]
OnStartupSec=30s
OnUnitActiveSec=1h
[Install]
WantedBy=timers.target
`); err != nil {
		return err
	}
	if err := run("systemctl", "--user", "daemon-reload"); err != nil {
		return err
	}
	return run("systemctl", "--user", "enable", "--now", unit+".timer")
}
