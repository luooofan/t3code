package main

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

const (
	managedFile  = "deployment.json"
	journalFile  = "deployment.pending"
	manifestFile = "t3code-deployment.json"
	webFile      = "t3code-web.zip"
	pushFile     = "t3code-web-push.zip"
)

var commitPattern = regexp.MustCompile("^[a-f0-9]{40}$")
var digestPattern = regexp.MustCompile("^sha256:[a-f0-9]{64}$")

type releaseManifest struct {
	Schema          int
	Version, Commit string
	Assets          []asset
}

type slot struct {
	Version, Commit, Group                             string
	Web, WebTree, Sender, ServiceTree, Main, PushPlist string
}
type deployment struct {
	ChangeID    string
	Site        site
	Active      slot
	Previous    *slot
	Spare, Held string
	Stopped     bool
}
type transaction struct {
	Before, After deployment
	Swap          string
}

func exists(p string) bool { _, err := os.Lstat(p); return !os.IsNotExist(err) }
func writeAtomic(path string, data []byte) error {
	f, err := os.CreateTemp(filepath.Dir(path), ".t3-")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	_, err = f.Write(data)
	if err = errors.Join(err, f.Sync(), f.Close()); err != nil {
		return err
	}
	if err = os.Rename(f.Name(), path); err != nil {
		return err
	}
	if dir, e := os.Open(filepath.Dir(path)); e == nil {
		_ = dir.Sync()
		dir.Close()
	}
	return nil
}
func saveJSON(path string, v any) error {
	data, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	return writeAtomic(path, data)
}
func readJSON(path string, v any) error {
	data, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	if json.Unmarshal(data, v) != nil {
		return errors.New("unreadable local record or release manifest")
	}
	return nil
}
func checksum(b []byte) string { return fmt.Sprintf("sha256:%x", sha256.Sum256(b)) }

// Fingerprint actual trees, including local overrides. Never follow symlinks out of a release.
func treeHash(root string) (string, error) {
	h := sha256.New()
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			return nil
		}
		name, _ := filepath.Rel(root, path)
		var hash string
		if d.Type().IsRegular() {
			hash, err = fileHash(path)
		} else if d.Type()&os.ModeSymlink != 0 && strings.HasPrefix(filepath.ToSlash(name), "node_modules/.bin/") {
			hash, err = os.Readlink(path)
		} else {
			return errors.New("unexpected link or special file in managed directory")
		}
		if err != nil {
			return err
		}
		fmt.Fprintf(h, "%s\x00%s\x00", name, hash)
		return nil
	})
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("%x", h.Sum(nil)), nil
}

func (u updater) releaseSet(version, work string) (releaseManifest, map[string]asset, string, error) {
	tag := "v" + version + "-custom"
	var m releaseManifest
	fail := func() (releaseManifest, map[string]asset, string, error) {
		return m, nil, "", errors.New("incomplete or mixed release, keeping installed versions until next check")
	}
	body, err := get(u.remote.api + tag)
	if err != nil {
		return fail()
	}
	defer body.Close()
	var r struct {
		Tag               string `json:"tag_name"`
		Body              string
		Draft, Prerelease bool
		Assets            []asset
	}
	if json.NewDecoder(io.LimitReader(body, 2<<20)).Decode(&r) != nil || r.Tag != tag || r.Draft || r.Prerelease {
		return fail()
	}
	assets := map[string]asset{}
	for _, a := range r.Assets {
		if _, found := assets[a.Name]; found {
			return fail()
		}
		assets[a.Name] = a
	}
	meta := assets[manifestFile]
	path := filepath.Join(work, manifestFile)
	if !digestPattern.MatchString(meta.Digest) || meta.Size < 1 || meta.Size > 65536 ||
		!strings.Contains(r.Body, "Deployment "+meta.Digest) || u.remote.download(tag, meta, path) != nil || readJSON(path, &m) != nil ||
		m.Schema != 1 || m.Version != version || !commitPattern.MatchString(m.Commit) || !strings.Contains(r.Body, "Built from `"+m.Commit+"`") || len(m.Assets) != 3 {
		return fail()
	}
	seen := map[string]bool{}
	for _, a := range m.Assets {
		if a != assets[a.Name] || !digestPattern.MatchString(a.Digest) || a.Size < 1 || a.Size > 512<<20 {
			return fail()
		}
		seen[a.Name] = true
	}
	if !seen[webFile] || !seen[pushFile] || !seen["update-frontend.sh"] {
		return fail()
	}
	return m, assets, tag + " " + meta.Digest, nil
}

func (u updater) staged(version, work string, a asset) (string, error) {
	path := filepath.Join(work, a.Name)
	if err := u.remote.download("v"+version+"-custom", a, path); err != nil {
		return "", errors.New("release download or digest failed")
	}
	stage := path + ".dir"
	if err := os.Mkdir(stage, 0700); err != nil {
		return "", err
	}
	if err := unpack(path, stage); err != nil {
		return "", errors.New("invalid release archive")
	}
	return stage, nil
}

func (u updater) prepare(d deployment, version string, auto bool) (slot, string, error) {
	old := d.Active
	work, err := os.MkdirTemp(u.dir, "prepare-")
	if err != nil {
		return old, "", err
	}
	defer os.RemoveAll(work)
	m, assets, group, err := u.releaseSet(version, work)
	if err != nil {
		return old, "", err
	}
	if auto && d.Held == group {
		fmt.Println("Holding rolled-back deployment")
		return old, "", nil
	}
	next := old
	next.Version, next.Group, next.Commit = version, group, m.Commit
	web, push := assets[webFile], assets[pushFile]
	if old.Web != web.Digest || old.Version != version {
		stage, err := u.staged(version, work, web)
		if err != nil {
			return old, "", err
		}
		idx, err := inspect(stage)
		if err != nil {
			return old, "", err
		}
		if _, err = fileHash(filepath.Join(stage, "notification-sw.js")); err != nil {
			return old, "", errors.New("missing notification Worker")
		}
		if err = saveJSON(filepath.Join(stage, stampName), stamp{version, web.Digest, idx}); err != nil {
			return old, "", err
		}
		next.WebTree, err = treeHash(stage)
		if err != nil {
			return old, "", err
		}
		next.Web = web.Digest
	}
	if d.Site.PushPort != 0 && old.Sender != push.Digest {
		stage, err := u.staged(version, work, push)
		if err != nil {
			return old, "", err
		}
		code := filepath.Join(stage, "tools", "web-push")
		target := filepath.Join(u.releasesDir(), m.Commit)
		if err = checkCode(d.Site.Node, code); err != nil {
			return old, "", err
		}
		next.ServiceTree, err = treeHash(code)
		if err != nil {
			return old, "", err
		}
		if err = os.MkdirAll(filepath.Dir(target), 0700); err != nil {
			return old, "", err
		}
		if exists(target) {
			// A previously installed source checkout can include npm-generated links.
			// Give a genuinely different repack its own immutable location.
			if got, e := treeHash(filepath.Join(target, "tools", "web-push")); e != nil || got != next.ServiceTree {
				target = filepath.Join(filepath.Dir(target), "repacked", strings.TrimPrefix(push.Digest, "sha256:"), m.Commit)
				if err = os.MkdirAll(filepath.Dir(target), 0700); err != nil {
					return old, "", err
				}
			}
		}
		if exists(target) {
			if got, e := treeHash(filepath.Join(target, "tools", "web-push")); e != nil || got != next.ServiceTree {
				return old, "", errors.New("local edits in staged sender, refusing overwrite")
			}
		} else if err = u.stageTree(d, stage, target, filepath.Join(target, "tools", "web-push"), next.ServiceTree); err != nil {
			return old, "", err
		}
		next.Main = filepath.Join(target, "tools", "web-push", "main.mjs")
		next.Sender = push.Digest
		next.PushPlist, err = d.Site.senderPlist(old, next.Main)
		if err != nil {
			return old, "", err
		}
	}
	var swap string
	if old.WebTree != next.WebTree {
		swap = work + "-web"
		if err = u.stageTree(d, filepath.Join(work, webFile+".dir"), swap, swap, next.WebTree); err != nil {
			return old, "", err
		}
	}
	return next, swap, nil
}

func (u updater) managed() bool {
	return exists(u.path(managedFile)) || exists(u.path(journalFile)) || exists(u.path("site.pending"))
}
func (u updater) loadDeployment() (deployment, error) {
	var d deployment
	if err := readJSON(u.path(managedFile), &d); err != nil || d.Site.Origin == "" || d.Active.WebTree == "" {
		return d, errors.New("managed record missing or damaged, refusing frontend-only update")
	}
	return d, nil
}
func (u updater) managedUpdate(version string, auto, detect bool) error {
	d, err := u.loadDeployment()
	if err != nil {
		return err
	}
	if d.Stopped {
		return errors.New("LAN stopped, run lan start before updating")
	}
	if err = u.preflight(d); err != nil {
		return err
	}
	next, swap, err := u.prepare(d, version, auto)
	if err != nil {
		return err
	}
	if swap != "" {
		defer func() {
			if exists(u.path(journalFile)) {
				return
			}
			active, e := u.loadDeployment()
			if e == nil && active.Spare != swap {
				if h, e := treeHash(swap); e == nil && h == next.WebTree {
					_ = os.RemoveAll(swap)
				}
			}
		}()
	}
	if next == d.Active {
		if err := u.probe(d); err != nil {
			return err
		}
		u.prune(d)
		return nil
	}
	if detect {
		v, e := u.detect()
		if e != nil || v != version {
			return errors.New("desktop changed while staging, retry")
		}
	}
	after := d
	after.Active, after.Held = next, ""
	if swap == "" && next.Main == d.Active.Main {
		// Only release metadata changed. Do not displace the actual rollback point.
		if err = u.probe(d); err != nil {
			return err
		}
		if err = saveJSON(u.path(managedFile), after); err != nil {
			return err
		}
		u.prune(after)
		return nil
	}
	after.Previous, after.Spare = &d.Active, swap
	return u.change(transaction{d, after, swap})
}
func (u updater) managedRollback() error {
	d, err := u.loadDeployment()
	if err != nil {
		return err
	}
	if d.Stopped || d.Previous == nil {
		return errors.New("no active rollback target")
	}
	if err = u.preflight(d); err != nil {
		return err
	}
	next := d
	next.Active, next.Previous, next.Held = *d.Previous, &d.Active, d.Active.Group
	return u.change(transaction{d, next, d.Spare})
}

// Persist both sides before touching the running pair. The spare directory stays
// on the same filesystem so exchanging it twice is safe after an interrupted swap.
func (u updater) change(t transaction) error {
	if err := u.validateTarget(t); err != nil {
		return err
	}
	if err := saveJSON(u.path(journalFile), t); err != nil {
		return err
	}
	if err := u.applyPair(t, false); err != nil {
		return errors.Join(err, u.recoverDeployment())
	}
	if err := saveJSON(u.path(managedFile), t.After); err != nil {
		return errors.Join(err, u.recoverDeployment())
	}
	if err := removeFile(u.path(journalFile)); err != nil {
		return err
	}
	u.prune(t.After)
	fmt.Println("Installed deployment", t.After.Active.Version, t.After.Active.Commit)
	return nil
}
func (u updater) recoverDeployment() error {
	if !exists(u.path(journalFile)) {
		return nil
	}
	var t transaction
	if err := readJSON(u.path(journalFile), &t); err != nil {
		return err
	}
	d, err := u.loadDeployment()
	if err != nil {
		return err
	}
	if d.Active != t.After.Active {
		if d.Active != t.Before.Active {
			return errors.New("interrupted update has an unexpected active slot")
		}
		if err = u.applyPair(t, true); err != nil {
			return fmt.Errorf("recovery pending, retry after correcting health/configuration: %w", err)
		}
	}
	return removeFile(u.path(journalFile))
}

func (u updater) recordResult(err error) {
	result := "OK"
	if d, e := u.loadDeployment(); e == nil {
		if cert, e := d.Site.leaf(); e == nil && time.Until(cert.NotAfter) < 30*24*time.Hour {
			fmt.Println("Renew HTTPS leaf under the original CA:", validity(cert.NotAfter, 30))
		}
		if d.Site.PushPort != 0 && d.Site.backendUp() {
			if expiry := d.Site.readerExpiry(); strings.Contains(expiry, "WARNING") {
				fmt.Println("Read session:", expiry)
			}
		}
		if !d.Site.Adopted && d.Site.Template != checksum([]byte(nginxTemplate)) {
			fmt.Println("New template available. Review with lan template.")
		}
	}
	if err != nil {
		result = "failed, retry pending"
		if errors.Is(err, errOffline) {
			result = "waiting for desktop Server"
		}
	}
	_ = writeAtomic(u.path("last-deployment"), []byte(time.Now().Format(time.RFC3339)+" "+result))
}
