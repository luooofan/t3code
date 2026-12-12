package main

import (
	"archive/zip"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

const stampName = ".t3-frontend.json"

type stamp struct{ Version, Digest, Index string }

func readStamp(dir string) stamp {
	var s stamp
	b, err := os.ReadFile(filepath.Join(dir, stampName))
	if err != nil || json.Unmarshal(b, &s) != nil {
		return stamp{}
	}
	return s
}

func unpack(path, dir string) error {
	zr, err := zip.OpenReader(path)
	if err != nil {
		return err
	}
	defer zr.Close()
	if len(zr.File) > 30000 {
		return errors.New("too many ZIP entries")
	}
	remaining := int64(2 << 30)
	for _, z := range zr.File {
		name := strings.TrimSuffix(z.Name, "/")
		local, err := filepath.Localize(name)
		if err != nil || name == "." || strings.ContainsAny(name, "\\:") || strings.EqualFold(name, stampName) || z.Mode()&os.ModeSymlink != 0 {
			return fmt.Errorf("invalid ZIP path %q", name)
		}
		dest := filepath.Join(dir, local)
		if z.FileInfo().IsDir() {
			if err := os.MkdirAll(dest, 0700); err != nil {
				return err
			}
			continue
		}
		if !z.Mode().IsRegular() || z.UncompressedSize64 > uint64(remaining) {
			return fmt.Errorf("invalid ZIP entry %q", name)
		}
		remaining -= int64(z.UncompressedSize64)
		if err := os.MkdirAll(filepath.Dir(dest), 0700); err != nil {
			return err
		}
		if err := extract(z, dest); err != nil {
			return err
		}
	}
	return nil
}

func extract(z *zip.File, path string) error {
	in, err := z.Open()
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return err
	}
	// Reading to EOF also verifies the CRC for this file.
	_, err = io.Copy(out, in)
	return errors.Join(err, out.Close())
}

var links = regexp.MustCompile(`(?:src|href)=["']/?(assets/[^"'?#]+)["']`)

func inspect(dir string) (string, error) {
	index, err := os.ReadFile(filepath.Join(dir, "index.html"))
	if err != nil {
		return "", err
	}
	script := false
	for _, match := range links.FindAllSubmatch(index, -1) {
		asset, err := filepath.Localize(string(match[1]))
		if err != nil {
			return "", err
		}
		info, err := os.Lstat(filepath.Join(dir, asset))
		if err != nil || !info.Mode().IsRegular() || info.Size() == 0 {
			return "", fmt.Errorf("missing or invalid %s", asset)
		}
		if strings.HasSuffix(asset, ".js") {
			script = true
		}
	}
	if !script || !strings.Contains(string(index), "T3 Code") {
		return "", errors.New("expected a T3 Code index.html and JavaScript assets at ZIP root")
	}
	return fmt.Sprintf("%x", sha256.Sum256(index)), nil
}

func verify(dir string) error {
	hash, err := inspect(dir)
	if err != nil {
		return err
	}
	if s := readStamp(dir); s.Index != "" && s.Index != hash {
		return errors.New("index.html checksum mismatch")
	}
	return nil
}

func (u updater) frontend(version string, automatic, detected bool) error {
	tag := "v" + version + "-custom"
	a, err := u.remote.lookup(tag, "t3code-web.zip")
	if err != nil {
		return err
	}
	current := readStamp(u.live)
	if current.Version == version && current.Digest == a.Digest && current.Index != "" && verify(u.live) == nil {
		fmt.Println(tag, "already installed", a.Digest)
		return nil
	}
	if held, err := os.ReadFile(u.path("held")); automatic && err == nil && string(held) == tag+" "+a.Digest {
		fmt.Println("Holding rolled-back build", tag)
		return nil
	}
	if info, err := os.Lstat(u.live); err == nil {
		if !info.IsDir() {
			return fmt.Errorf("refusing to replace link or file %s", u.live)
		}
		if current.Index == "" {
			entries, err := os.ReadDir(u.live)
			if err != nil {
				return err
			}
			if len(entries) > 0 && verify(u.live) != nil {
				return fmt.Errorf("unrecognized existing directory: %s", u.live)
			}
		}
	} else if !os.IsNotExist(err) {
		return err
	}

	archive := u.path("download.zip")
	if err := removeFile(archive); err != nil {
		return err
	}
	defer os.Remove(archive)
	fmt.Println("Downloading", tag, a.Digest)
	if err := u.remote.download(tag, a, archive); err != nil {
		return err
	}
	stage := u.path("staging")
	if err := os.RemoveAll(stage); err != nil {
		return err
	}
	if err := os.Mkdir(stage, 0700); err != nil {
		return err
	}
	if err := unpack(archive, stage); err != nil {
		return err
	}
	index, err := inspect(stage)
	if err != nil {
		return err
	}
	data, err := json.Marshal(stamp{version, a.Digest, index})
	if err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(stage, stampName), data, 0600); err != nil {
		return err
	}
	if detected {
		latest, err := u.detect()
		if err != nil {
			return err
		}
		if latest != version {
			return fmt.Errorf("desktop changed during download from %s to %s, retry", version, latest)
		}
	}
	if err := replace(u.live, stage, u.path("previous"), verify); err != nil {
		return err
	}
	fmt.Println("Installed", tag, "at", u.live)
	return removeFile(u.path("held"))
}

func (u updater) rollback() error {
	previous := u.path("previous")
	if err := verify(previous); err != nil {
		return fmt.Errorf("no usable previous frontend: %w", err)
	}
	bad := readStamp(u.live)
	if err := os.WriteFile(u.path("held"), []byte("v"+bad.Version+"-custom "+bad.Digest), 0600); err != nil {
		return err
	}
	if err := exchange(u.live, previous); err != nil {
		return err
	}
	fmt.Println("Restored previous frontend. Use update to retry the held build.")
	return nil
}
