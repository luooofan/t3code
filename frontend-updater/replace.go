package main

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
)

func removeFile(path string) error {
	err := os.Remove(path)
	if os.IsNotExist(err) {
		return nil
	}
	return err
}

// The desktop stores the real directory path. Never switch a symlink under it.
func replace(live, stage, previous string, check func(string) error) error {
	if _, err := os.Lstat(live); os.IsNotExist(err) {
		if err := os.Rename(stage, live); err != nil {
			return err
		}
		if err := check(live); err != nil {
			return errors.Join(err, os.Rename(live, stage))
		}
		return nil
	} else if err != nil {
		return err
	}
	if err := exchange(live, stage); err != nil {
		return err
	}
	if err := check(live); err != nil {
		return errors.Join(err, exchange(live, stage))
	}
	if err := os.RemoveAll(previous); err != nil {
		return errors.Join(err, exchange(live, stage))
	}
	if err := os.Rename(stage, previous); err != nil {
		return errors.Join(err, exchange(live, stage))
	}
	return nil
}

// Windows can't exchange two nonempty directories. Restore the old name
// immediately if promotion fails, or recover an interrupted rename next run.
func renamePair(live, stage string) error {
	temp := filepath.Join(filepath.Dir(stage), filepath.Base(live)+".moving")
	if _, err := os.Lstat(temp); !os.IsNotExist(err) {
		return fmt.Errorf("busy: %s", temp)
	}
	if err := os.Rename(live, temp); err != nil {
		return err
	}
	if err := os.Rename(stage, live); err != nil {
		return errors.Join(err, os.Rename(temp, live))
	}
	if err := os.Rename(temp, stage); err != nil {
		return errors.Join(err, os.Rename(live, stage), os.Rename(temp, live))
	}
	return nil
}

func recoverMove(live, previous string) error {
	temp := filepath.Join(filepath.Dir(previous), filepath.Base(live)+".moving")
	if _, err := os.Lstat(temp); os.IsNotExist(err) {
		return nil
	} else if err != nil {
		return err
	}
	if _, err := os.Lstat(live); os.IsNotExist(err) {
		return os.Rename(temp, live)
	} else if err != nil {
		return err
	}
	if err := os.RemoveAll(previous); err != nil {
		return err
	}
	return os.Rename(temp, previous)
}
