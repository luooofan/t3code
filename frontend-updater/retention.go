package main

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"sort"
	"strings"
	"time"
)

// The last pair can share a component with the live pair. Keep its last
// distinct predecessor independently, without changing the rollback target.
// Trees also holds staged releases until a healthy check settles their fate.
type retention struct {
	Web, Sender string
	Trees       map[string]string
}

const retentionFile = "retention.json"

var spareName = regexp.MustCompile(`^prepare-[0-9]+-web$`)
var legacyBackup = regexp.MustCompile(`^offline-[0-9]{1,10}$`)
var backupTime = regexp.MustCompile(`^[0-9]{19}$`)

func (u updater) releasesDir() string { return filepath.Join(u.home, ".t3", "web-push", "releases") }
func (s site) backupsDir() string     { return filepath.Join(filepath.Dir(s.State), ".t3-private-backups") }

// Only register a tree handed to us by the installer or deployment record.
// A commit-shaped name alone is never proof that we own a directory.
func (u updater) inventory(d deployment) (retention, error) {
	var r retention
	err := readJSON(u.path(retentionFile), &r)
	if err != nil && !os.IsNotExist(err) {
		return r, errors.New("cannot read updater retention record")
	}
	if r.Trees == nil {
		r.Trees = make(map[string]string)
	}
	// The standalone updater may already have a previous frontend at adoption.
	if old := u.path("previous"); os.IsNotExist(err) && exists(old) && isolated(old) {
		if st := readStamp(old); digestPattern.MatchString(st.Digest) && st.Index != "" && verify(old) == nil {
			if hash, err := treeHash(old); err == nil {
				r.Trees[old] = hash
				r.Web = old
			}
		}
	}
	if prev := d.Previous; prev != nil {
		if d.Spare != "" && prev.WebTree != d.Active.WebTree {
			r.Web = d.Spare
			r.Trees[r.Web] = prev.WebTree
		}
		if prev.Main != "" && prev.Main != d.Active.Main {
			r.Sender = filepath.Dir(prev.Main)
			r.Trees[r.Sender] = prev.ServiceTree
		}
	}
	return r, nil
}

// Persist ownership before publishing a newly staged directory. If interrupted
// or rolled back, the next healthy check can remove the unused candidate.
func (u updater) stageTree(d deployment, src, dest, tree, hash string) error {
	r, err := u.inventory(d)
	if err != nil {
		return err
	}
	r.Trees[tree] = hash
	if err := saveJSON(u.path(retentionFile), r); err != nil {
		return err
	}
	return os.Rename(src, dest)
}

func (u updater) senderTree(path string) bool {
	rel, err := filepath.Rel(u.releasesDir(), path)
	if err != nil {
		return false
	}
	parts := strings.Split(filepath.ToSlash(rel), "/")
	if len(parts) == 5 && parts[0] == "repacked" && digestPattern.MatchString("sha256:"+parts[1]) {
		parts = parts[2:]
	}
	return len(parts) == 3 && commitPattern.MatchString(parts[0]) && parts[1] == "tools" && parts[2] == "web-push"
}

func (d deployment) protected(path string) bool {
	s := d.Site
	for _, p := range []string{s.State, s.Prefix, s.Root, s.Cert, s.Key, s.Node, s.Nginx, s.CLI, d.Active.Main, d.Spare} {
		if p != "" && under(path, p) {
			return true
		}
	}
	return d.Previous != nil && under(path, d.Previous.Main)
}

func (u updater) removeTree(d deployment, path, hash string) error {
	sender := u.senderTree(path)
	web := filepath.Dir(path) == u.dir && (filepath.Base(path) == "previous" || spareName.MatchString(filepath.Base(path)))
	if !safePath(path) || (!web && !sender) || !isolated(path) || d.protected(path) ||
		sender && d.Site.PushPort == 0 || d.Site.State != "" && under(d.Site.State, path) {
		return errors.New("unexpected or protected location")
	}
	if !exists(path) {
		return nil
	}
	if got, err := treeHash(path); err != nil || got != hash {
		return errors.New("retired tree was edited")
	}
	if err := os.RemoveAll(path); err != nil {
		return err
	}
	// Never recursively delete an adopted checkout or a repack's siblings.
	if sender {
		for dir := filepath.Dir(path); dir != u.releasesDir() && dir != filepath.Join(u.releasesDir(), "repacked"); dir = filepath.Dir(dir) {
			if os.Remove(dir) != nil {
				break
			}
		}
	}
	return nil
}

func (u updater) pruneTrees(d deployment) error {
	r, err := u.inventory(d)
	if err != nil {
		return err
	}
	var warning error
	for path, hash := range r.Trees {
		if path == r.Web || path == r.Sender {
			continue
		}
		if path != filepath.Dir(d.Active.Main) {
			if err := u.removeTree(d, path, hash); err != nil {
				warning = errors.New("retired files kept, check local changes or permissions")
				continue
			}
		}
		delete(r.Trees, path)
	}
	var old retention
	if readJSON(u.path(retentionFile), &old) != nil || !reflect.DeepEqual(r, old) {
		if err := saveJSON(u.path(retentionFile), r); err != nil {
			return err
		}
	}
	return warning
}

// New snapshots are scoped to the actual serve path, even after credential
// renewal. Older installers used a random number with no ownership record.
func (s site) backupPrefix() string {
	return "offline-" + strings.TrimPrefix(checksum([]byte(s.State)), "sha256:")[:16] + "-"
}

func (s site) ownsBackup(path string) bool {
	name := filepath.Base(path)
	suffix, current := strings.CutPrefix(name, s.backupPrefix())
	legacy := legacyBackup.MatchString(name)
	if !(current && backupTime.MatchString(suffix)) && !legacy {
		return false
	}
	if !privateDir(path) || !isolated(path) {
		return false
	}
	config := filepath.Join(path, "config.json")
	if st, e := os.Lstat(config); e != nil || !st.Mode().IsRegular() || st.Size() == 0 {
		return false
	}
	if legacy {
		a, e := fileHash(config)
		b, f := fileHash(filepath.Join(s.State, "config.json"))
		if e != nil || f != nil || a != b {
			return false
		}
	}
	db := filepath.Join(path, "subscriptions.bin")
	if exists(db) || legacy && exists(filepath.Join(s.State, "subscriptions.bin")) {
		if st, e := os.Lstat(db); e != nil || !st.Mode().IsRegular() || st.Size() == 0 {
			return false
		}
	}
	return true
}

func (s site) pruneBackups() error {
	parent := s.backupsDir()
	if s.PushPort == 0 || !exists(parent) {
		return nil
	}
	if !privateDir(parent) || !isolated(parent) || under(parent, s.State) {
		return errors.New("unsafe backup parent")
	}
	entries, err := os.ReadDir(parent)
	if err != nil {
		return err
	}
	type snapshot struct {
		path string
		when time.Time
	}
	var copies []snapshot
	for _, entry := range entries {
		path := filepath.Join(parent, entry.Name())
		if !entry.IsDir() || !s.ownsBackup(path) {
			continue
		}
		info, e := entry.Info()
		if e != nil {
			return e
		}
		copies = append(copies, snapshot{path, info.ModTime()})
	}
	sort.Slice(copies, func(i, j int) bool {
		if copies[i].when.Equal(copies[j].when) {
			return copies[i].path > copies[j].path
		}
		return copies[i].when.After(copies[j].when)
	})
	for _, snap := range copies[min(2, len(copies)):] {
		if err := os.RemoveAll(snap.path); err != nil {
			return err
		}
	}
	return nil
}

// Call only after the deployed pair passed its probes and the journal was
// committed. Bookkeeping failures must not trigger a second service switch.
func (u updater) prune(d deployment) {
	for _, name := range []string{journalFile, "site.pending", "install.pending", "install.ready"} {
		if exists(u.path(name)) {
			return
		}
	}
	if err := u.pruneTrees(d); err != nil {
		fmt.Fprintln(os.Stderr, "Version cleanup incomplete. Check local edits or permissions. Will retry after the next healthy check.")
	}
	if err := d.Site.pruneBackups(); err != nil {
		fmt.Fprintln(os.Stderr, "Private backup cleanup incomplete. Check permissions. Will retry after the next healthy check.")
	}
}
