package store

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

func TestWriteAtomic_OverwritesExistingFile(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "asset.json")
	if err := os.WriteFile(path, []byte("old"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := WriteAtomic(path, []byte("new")); err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != "new" {
		t.Errorf("got %q want 'new'", got)
	}
}

func TestWriteAtomic_NewFile(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "fresh.json")
	if err := WriteAtomic(path, []byte("hello")); err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != "hello" {
		t.Errorf("got %q", got)
	}
}

func TestWriteAtomic_NoTempLeftoverOnSuccess(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "x")
	if err := WriteAtomic(path, []byte("y")); err != nil {
		t.Fatal(err)
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 || entries[0].Name() != "x" {
		var names []string
		for _, e := range entries {
			names = append(names, e.Name())
		}
		t.Errorf("expected only [x], got %v", names)
	}
}

func TestUpdateLatestSymlink_PointsToNewer(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("symlink creation on Windows requires SeCreateSymbolicLink privilege; deploy target is Linux")
	}
	dir := t.TempDir()
	for _, v := range []string{"0.250.0-fork.0", "0.250.0-fork.1"} {
		if err := os.MkdirAll(filepath.Join(dir, v), 0755); err != nil {
			t.Fatal(err)
		}
	}
	if err := UpdateLatest(dir); err != nil {
		t.Fatal(err)
	}
	target, err := os.Readlink(filepath.Join(dir, "latest"))
	if err != nil {
		t.Fatal(err)
	}
	if filepath.Base(target) != "0.250.0-fork.1" {
		t.Errorf("latest -> %s; want 0.250.0-fork.1", target)
	}
}

func TestUpdateLatestSymlink_AtomicallyReplaces(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("symlink creation on Windows requires SeCreateSymbolicLink privilege; deploy target is Linux")
	}
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, "0.250.0-fork.0"), 0755); err != nil {
		t.Fatal(err)
	}
	if err := UpdateLatest(dir); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(dir, "0.250.0-fork.1"), 0755); err != nil {
		t.Fatal(err)
	}
	if err := UpdateLatest(dir); err != nil {
		t.Fatal(err)
	}
	target, err := os.Readlink(filepath.Join(dir, "latest"))
	if err != nil {
		t.Fatal(err)
	}
	if filepath.Base(target) != "0.250.0-fork.1" {
		t.Errorf("not bumped: %s", target)
	}
}

func TestUpdateLatestSymlink_HandlesDoubleDigitForkN(t *testing.T) {
	// Guards the semver-numeric-sort property: fork.10 must beat fork.9.
	if runtime.GOOS == "windows" {
		t.Skip("symlink creation on Windows requires SeCreateSymbolicLink privilege; deploy target is Linux")
	}
	dir := t.TempDir()
	for _, v := range []string{"0.250.0-fork.9", "0.250.0-fork.10"} {
		if err := os.MkdirAll(filepath.Join(dir, v), 0755); err != nil {
			t.Fatal(err)
		}
	}
	if err := UpdateLatest(dir); err != nil {
		t.Fatal(err)
	}
	target, err := os.Readlink(filepath.Join(dir, "latest"))
	if err != nil {
		t.Fatal(err)
	}
	if filepath.Base(target) != "0.250.0-fork.10" {
		t.Errorf("latest -> %s; want 0.250.0-fork.10 (numeric prerelease compare)", target)
	}
}

func TestUpdateLatestSymlink_IgnoresNonSemverDirs(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("symlink creation on Windows requires SeCreateSymbolicLink privilege; deploy target is Linux")
	}
	dir := t.TempDir()
	for _, v := range []string{"0.250.0-fork.0", ".staging", "scratch", "0.250.0-fork.1"} {
		if err := os.MkdirAll(filepath.Join(dir, v), 0755); err != nil {
			t.Fatal(err)
		}
	}
	if err := UpdateLatest(dir); err != nil {
		t.Fatal(err)
	}
	target, _ := os.Readlink(filepath.Join(dir, "latest"))
	if filepath.Base(target) != "0.250.0-fork.1" {
		t.Errorf("latest -> %s; want 0.250.0-fork.1", target)
	}
}

func TestUpdateLatestSymlink_ErrorsWhenEmpty(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("symlink creation on Windows requires SeCreateSymbolicLink privilege; deploy target is Linux")
	}
	dir := t.TempDir()
	if err := UpdateLatest(dir); err == nil {
		t.Fatal("expected error when no version dirs exist")
	}
}
