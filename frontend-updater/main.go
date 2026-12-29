package main

import (
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"
)

var build = "dev"

func suffix() string {
	if runtime.GOOS == "windows" {
		return ".exe"
	}
	return ""
}

type updater struct {
	home, dir, live string
	remote          releases
}

func newUpdater(home string) updater {
	base := filepath.Join(home, ".t3")
	return updater{home, filepath.Join(base, "frontend-updater"), filepath.Join(base, "custom-frontend"), github}
}

func (u updater) path(name string) string { return filepath.Join(u.dir, name) }

func (u updater) exe() string { return u.path("t3-frontend" + suffix()) }

func checkBinary(path string) error {
	out, err := exec.Command(path, "version").Output()
	if err != nil {
		return err
	}
	if !strings.HasPrefix(string(out), "t3-frontend ") {
		return errors.New("updater failed its startup check")
	}
	return nil
}

func (u updater) installBinary(stage string) error {
	if err := os.Chmod(stage, 0700); err != nil {
		return err
	}
	if err := checkBinary(stage); err != nil {
		return err
	}
	if u.managed() || exists(u.path("install.pending")) {
		if out, err := exec.Command(stage, "deployment-protocol").Output(); err != nil || string(out) != "1\n" {
			return errors.New("refusing updater without managed deployment support")
		}
	}
	// A repeated manual install must not evict the last distinct binary.
	if installed, err := fileHash(u.exe()); err == nil {
		if candidate, err := fileHash(stage); err == nil && candidate == installed {
			return removeFile(stage)
		}
	}
	return replace(u.exe(), stage, u.path("previous-updater.bin"), checkBinary)
}

func (u updater) selfUpdate() error {
	if strings.HasPrefix(build, "preview-") {
		return nil
	}
	name := "t3-frontend-" + runtime.GOOS + "-" + runtime.GOARCH + suffix()
	a, err := u.remote.lookup(updaterTag, name)
	if err != nil {
		return err
	}
	hash, err := fileHash(u.exe())
	if err != nil {
		return err
	}
	if hash == a.Digest {
		return nil
	}
	stage := u.path("new" + suffix())
	if err := removeFile(stage); err != nil {
		return err
	}
	if err := u.remote.download(updaterTag, a, stage); err != nil {
		return err
	}
	if err := u.installBinary(stage); err != nil {
		return err
	}
	fmt.Println("Updater upgraded for the next run", a.Digest)
	return nil
}

func (u updater) install(schedule, binaryOnly bool) error {
	src, err := os.Executable()
	if err != nil {
		return err
	}
	if src != u.exe() {
		stage := u.path("new" + suffix())
		if err := removeFile(stage); err != nil {
			return err
		}
		if err := copyFile(src, stage); err != nil {
			return err
		}
		if err := u.installBinary(stage); err != nil {
			return err
		}
	}
	if binaryOnly {
		return nil
	}
	if root := os.Getenv("T3CODE_HOME"); root != "" {
		if !filepath.IsAbs(root) {
			return errors.New("T3CODE_HOME must be absolute")
		}
		if err := os.WriteFile(u.path("desktop-home"), []byte(root), 0600); err != nil {
			return err
		}
	}
	fmt.Println("Updater:", u.exe())
	fmt.Println("View > Use Custom Frontend... select once:", u.live)
	if schedule && runtime.GOOS == "darwin" && exists(u.agent(label)) {
		if err := u.knownSchedule(); err != nil {
			return err
		}
		if err := u.start(label); err != nil {
			return err
		}
		schedule = false
	}
	if schedule {
		if err := u.schedule(true); err != nil {
			return err
		}
		fmt.Println("Enabled login and hourly checks.")
	}
	return u.update("", true)
}

func copyFile(src, dest string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.OpenFile(dest, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0700)
	if err != nil {
		return err
	}
	_, err = io.Copy(out, in)
	return errors.Join(err, out.Close())
}

func (u updater) update(override string, auto bool) error {
	var version string
	var err error
	if override != "" {
		version, err = parseVersion(override)
	} else {
		version, err = u.detect()
	}
	if err != nil {
		return err
	}
	if u.managed() {
		return u.managedUpdate(version, auto, override == "")
	}
	if exists(u.path("install.pending")) {
		return errors.New("LAN setup pending, resume lan install before updating")
	}
	return u.frontend(version, auto, override == "")
}

func (u updater) status() error {
	fmt.Println("Updater:", build, u.exe())
	v, err := u.detect()
	if err != nil {
		fmt.Println(err)
	} else {
		fmt.Println("Desktop:", v)
	}
	if u.managed() {
		d, e := u.loadDeployment()
		if e != nil {
			return e
		}
		u.lanStatus(d)
		return verify(u.live)
	}
	for _, dir := range []string{u.live, u.path("previous")} {
		s := readStamp(dir)
		fmt.Println(dir, s.Version, s.Digest)
	}
	if held, err := os.ReadFile(u.path("held")); err == nil {
		fmt.Println("Held:", string(held))
	}
	if log, err := os.ReadFile(u.path("check.log")); err == nil {
		fmt.Println("Last scheduled check:", string(log))
	}
	return verify(u.live)
}

func (u updater) run(args []string) (result error) {
	if len(args) == 0 {
		return errors.New("use install [--no-schedule | --binary-only], check, status, update [--version X.Y.Z], rollback, lan, version or uninstall")
	}
	cmd := args[0]
	if cmd == "status" {
		return u.status()
	}
	if cmd == "lan" {
		if runtime.GOOS != "darwin" {
			return errors.New("LAN management requires macOS")
		}
		if args[len(args)-1] != "--apply" {
			return u.lan(args[1:])
		}
		exe, e := os.Executable()
		if e != nil || exe != u.exe() {
			return errors.New("use the installed updater for --apply")
		}
	}
	if cmd == "watch" && runtime.GOOS == "linux" {
		for {
			if _, err := os.Stat(u.autostart()); err != nil {
				return nil
			}
			_ = exec.Command(u.exe(), "check").Run()
			time.Sleep(time.Hour)
		}
	}
	if err := os.MkdirAll(u.dir, 0700); err != nil {
		return err
	}
	if info, err := os.Lstat(u.dir); err != nil || !info.IsDir() {
		return errors.New("expected a real updater directory")
	}
	file, err := os.OpenFile(u.path("lock"), os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return err
	}
	defer file.Close()
	if err := lock(file); err != nil {
		if cmd == "check" {
			return nil
		}
		return fmt.Errorf("another update may be running: %w", err)
	}
	if runtime.GOOS == "windows" {
		if err := errors.Join(recoverMove(u.live, u.path("previous")), recoverMove(u.exe(), u.path("previous-updater.bin"))); err != nil {
			return err
		}
	}
	if u.managed() {
		if err := u.recoverInstall(); err != nil {
			return err
		}
		if cmd == "check" || cmd == "update" {
			defer func() { u.recordResult(result) }()
		}
		if err := u.recoverConfig(); err != nil {
			return err
		}
		if err := u.recoverDeployment(); err != nil {
			return err
		}
	}
	switch cmd {
	case "lan":
		return u.lan(args[1:])
	case "install":
		if len(args) == 2 && args[1] == "--binary-only" {
			return u.install(false, true)
		}
		if len(args) > 1 && args[1] != "--no-schedule" {
			return errors.New("install [--no-schedule]")
		}
		return u.install(len(args) == 1, false)
	case "uninstall":
		if runtime.GOOS == "darwin" && exists(u.agent(label)) {
			if err := u.knownSchedule(); err != nil {
				return err
			}
		}
		if err := u.schedule(false); err != nil {
			return err
		}
		fmt.Println("Schedule removed. Frontend and backups retained. See README for complete removal.")
		return nil
	case "rollback":
		if u.managed() {
			return u.managedRollback()
		}
		if exists(u.path("install.pending")) {
			return errors.New("installation pending")
		}
		return u.rollback()
	case "check", "update":
		override := ""
		if len(args) > 1 {
			if len(args) != 3 || args[1] != "--version" {
				return errors.New("update [--version X.Y.Z]")
			}
			override = args[2]
		}
		// A problem with one release should not block the other.
		return errors.Join(u.selfUpdate(), u.update(override, cmd == "check"))
	default:
		return fmt.Errorf("unknown command %q", cmd)
	}
}

func main() {
	if len(os.Args) == 2 && os.Args[1] == "deployment-protocol" {
		fmt.Println("1")
		return
	}
	if len(os.Args) == 2 && os.Args[1] == "version" {
		fmt.Println("t3-frontend", build)
		return
	}
	home, err := os.UserHomeDir()
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	u := newUpdater(home)
	if len(os.Args) == 2 && os.Args[1] == "check" {
		if log, e := os.OpenFile(u.path("check.log"), os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0600); e == nil {
			os.Stdout, os.Stderr = log, log
			fmt.Println(time.Now().Format(time.RFC3339), build)
		}
	}
	if err := u.run(os.Args[1:]); err != nil {
		var pe *os.PathError
		if errors.As(err, &pe) && (u.managed() || os.Args[1] == "lan") {
			fmt.Fprintln(os.Stderr, "Protected file operation failed:", pe.Op, pe.Err)
		} else {
			fmt.Fprintln(os.Stderr, err)
		}
		os.Exit(1)
	}
}
