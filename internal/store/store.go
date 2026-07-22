// Package store provides the two file-system primitives the worker relies on
// for crash-safe publication: WriteAtomic (sibling tempfile + rename) and
// UpdateLatest (atomic symlink swap to the highest semver version dir).
//
// Both primitives are designed so a concurrent nginx reader can never observe
// a partially-written file or a dangling symlink — readers see either the old
// state or the new state in full, nothing in between.
package store

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"

	"golang.org/x/mod/semver"
)

// WriteAtomic writes data to path by creating a sibling temp file in the same
// directory, fsyncing it, then renaming over the destination. The sibling
// location matters: rename(2) is atomic only within a single filesystem, so a
// /tmp staging dir + rename across mountpoints can return EXDEV.
//
// If the rename fails, the temp file is cleaned up by the deferred os.Remove.
// (When the rename succeeds, removing the now-vanished temp path is a no-op.)
func WriteAtomic(path string, data []byte) error {
	dir := filepath.Dir(path)
	f, err := os.CreateTemp(dir, ".tmp-*")
	if err != nil {
		return err
	}
	tmpName := f.Name()
	defer os.Remove(tmpName) // no-op when rename succeeded.
	// os.CreateTemp defaults to mode 0600 (owner-only). nginx runs as a
	// different uid than the worker (worker=uid 100, nginx=uid 101 per
	// docker-compose.yml), so 0600 would 403 every client request.
	// Chmod before write so the final renamed file is world-readable.
	if err := os.Chmod(tmpName, 0644); err != nil {
		f.Close()
		return err
	}
	if _, err := f.Write(data); err != nil {
		f.Close()
		return err
	}
	if err := f.Sync(); err != nil {
		f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	return os.Rename(tmpName, path)
}

// UpdateLatest scans releasesDir for version-named subdirectories
// (e.g. "0.250.0-fork.3"), picks the highest by semver, and repoints
// releasesDir/latest at it via an atomic symlink swap.
//
// The "latest" entry itself is excluded so re-running this function is
// idempotent. Non-semver entries are skipped silently — they may be leftover
// staging dirs or future ops scratch space.
//
// The swap protocol is:
//  1. Remove any stale latest.tmp from a previous interrupted run.
//  2. Create the new latest.tmp symlink pointing at the chosen version.
//  3. Rename latest.tmp -> latest. On Linux this replaces an existing
//     symlink in place (POSIX rename(2) semantics).
func UpdateLatest(releasesDir string) error {
	entries, err := os.ReadDir(releasesDir)
	if err != nil {
		return err
	}
	var versions []string
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		if e.Name() == "latest" {
			continue
		}
		// semver.IsValid wants a leading 'v'; our dir names omit it.
		if !semver.IsValid("v" + e.Name()) {
			continue
		}
		versions = append(versions, e.Name())
	}
	if len(versions) == 0 {
		return fmt.Errorf("no valid versions in %s", releasesDir)
	}
	sort.Slice(versions, func(i, j int) bool {
		return semver.Compare("v"+versions[i], "v"+versions[j]) < 0
	})
	top := versions[len(versions)-1]

	linkPath := filepath.Join(releasesDir, "latest")
	tmpLink := linkPath + ".tmp"
	_ = os.Remove(tmpLink) // tolerate leftover from interrupted prior run.
	if err := os.Symlink(top, tmpLink); err != nil {
		return err
	}
	return os.Rename(tmpLink, linkPath)
}
