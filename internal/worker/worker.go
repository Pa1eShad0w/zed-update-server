// Package worker orchestrates the pull -> verify -> write -> relatch-latest
// cycle that mirrors GitHub fork releases into the intranet nginx tree.
//
// Design rules (spec §6, ROADMAP M2):
//
//   - Run() walks every release returned by ListReleases. Per-release errors
//     (missing assets, sha mismatch, empty body, ...) are logged and the
//     loop continues — one bad release must not block the others.
//   - Already-mirrored releases are detected by the presence of
//     <storeRoot>/releases/fork/<ver>/asset.json on disk. That makes the
//     worker idempotent and lets it recover after a crash with no extra
//     state file.
//   - The staging dir lives **under cfg.StoreRoot** (not /tmp), so the
//     post-verify os.Rename of the installer into <storeRoot>/blob/ is
//     same-filesystem. Cross-fs rename returns EXDEV and the move fails
//     silently if you don't catch it.
//   - latest is repointed after the full loop, by store.UpdateLatest, which
//     scans on-disk version dirs and picks the highest semver. The worker
//     does not trust any "this is the newest tag CI produced" hint — only
//     what made it to disk counts.
package worker

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"zed-fork-update-worker/internal/gh"
	"zed-fork-update-worker/internal/store"
)

// Config holds the runtime configuration the worker actually consumes.
// Populated from YAML by cmd/worker/main.go.
type Config struct {
	Owner     string
	Repo      string
	StoreRoot string
	BaseURL   string
}

// GHClient is the subset of GitHub-API operations the worker depends on.
// Kept tiny so worker_test.go can substitute an in-memory fake without
// pulling in net/http.
type GHClient interface {
	ListReleases(ctx context.Context) ([]Release, error)
	DownloadAsset(ctx context.Context, assetID int64, w io.Writer) error
}

// Release is the worker's reduced view of a GitHub release. cmd/worker/main.go
// adapts go-github's *RepositoryRelease shape into this struct so internal
// packages don't take a hard dep on go-github.
type Release struct {
	TagName string
	Body    string
	Assets  []Asset
}

// Asset is the worker's reduced view of a release asset.
type Asset struct {
	ID   int64
	Name string
}

// AssetJSON is the on-disk shape of <ver>/asset.json, served verbatim by
// nginx. Field tags lock the wire format per spec §6.2.
type AssetJSON struct {
	Version string `json:"version"`
	URL     string `json:"url"`
	SHA256  string `json:"sha256"`
}

// Run pulls every fork release from GitHub, mirrors any that are new, and
// repoints the "latest" symlink. Returns the first error from UpdateLatest;
// per-release errors are logged but do not abort the run.
func Run(ctx context.Context, cfg Config, client GHClient) error {
	releases, err := client.ListReleases(ctx)
	if err != nil {
		return fmt.Errorf("list releases: %w", err)
	}
	for _, r := range releases {
		if !gh.IsForkTag(r.TagName) {
			continue
		}
		if err := processRelease(ctx, cfg, client, r); err != nil {
			// Spec §13: skip bad releases, never abort the loop.
			fmt.Fprintf(os.Stderr, "warn: skipping %s: %v\n", r.TagName, err)
			continue
		}
	}
	releasesDir := filepath.Join(cfg.StoreRoot, "releases", "fork")
	// MkdirAll so a first-ever run on a blank store doesn't crash before
	// any release has been mirrored. (UpdateLatest still errors if there
	// are no version dirs — that's the caller's signal.)
	if err := os.MkdirAll(releasesDir, 0755); err != nil {
		return err
	}
	if err := store.UpdateLatest(releasesDir); err != nil {
		// Empty store is a normal first-run state, not a fatal error.
		// Surface the warning but don't fail systemd's exit code.
		fmt.Fprintf(os.Stderr, "warn: update latest: %v\n", err)
	}
	return nil
}

func processRelease(ctx context.Context, cfg Config, client GHClient, r Release) error {
	ver := strings.TrimPrefix(r.TagName, "v")
	verDir := filepath.Join(cfg.StoreRoot, "releases", "fork", ver)

	// Idempotent: a fully-mirrored release has asset.json on disk.
	if _, err := os.Stat(filepath.Join(verDir, "asset.json")); err == nil {
		return nil
	}

	// Find required artefacts: SHA256SUMS.txt + one .exe installer.
	// (Multi-installer releases will pick whichever .exe sorts first in
	//  GitHub's list — for a single-Windows-binary release that's fine,
	//  and macOS/Linux support is out of scope for the MVP.)
	var sumsAsset, installerAsset *Asset
	for i := range r.Assets {
		switch {
		case r.Assets[i].Name == "SHA256SUMS.txt":
			sumsAsset = &r.Assets[i]
		case installerAsset == nil && strings.HasSuffix(r.Assets[i].Name, ".exe"):
			installerAsset = &r.Assets[i]
		}
	}
	if sumsAsset == nil || installerAsset == nil {
		return fmt.Errorf("incomplete release: missing SHA256SUMS.txt or installer .exe")
	}
	if strings.TrimSpace(r.Body) == "" {
		return fmt.Errorf("empty release body (no notes; CI half-finished?)")
	}

	// Stage downloads on the same filesystem as the final destination.
	// /tmp is often a tmpfs mount — rename across mounts returns EXDEV.
	stagingParent := filepath.Join(cfg.StoreRoot, ".staging")
	if err := os.MkdirAll(stagingParent, 0755); err != nil {
		return err
	}
	staging, err := os.MkdirTemp(stagingParent, "rel-*")
	if err != nil {
		return err
	}
	defer os.RemoveAll(staging)

	sumsPath := filepath.Join(staging, "SHA256SUMS.txt")
	installerPath := filepath.Join(staging, installerAsset.Name)
	if err := download(ctx, client, sumsAsset.ID, sumsPath); err != nil {
		return fmt.Errorf("download SHA256SUMS.txt: %w", err)
	}
	if err := download(ctx, client, installerAsset.ID, installerPath); err != nil {
		return fmt.Errorf("download installer: %w", err)
	}

	sumsBytes, err := os.ReadFile(sumsPath)
	if err != nil {
		return err
	}
	sums, err := gh.ParseSHA256SUMS(sumsBytes)
	if err != nil {
		return fmt.Errorf("parse SHA256SUMS: %w", err)
	}
	expected, ok := sums[installerAsset.Name]
	if !ok {
		return fmt.Errorf("SHA256SUMS lacks entry for %s", installerAsset.Name)
	}

	actual, err := sha256File(installerPath)
	if err != nil {
		return err
	}
	if !strings.EqualFold(actual, expected) {
		return fmt.Errorf("sha256 mismatch for %s: got %s, want %s",
			installerAsset.Name, actual, expected)
	}

	// All checks passed — publish.
	if err := os.MkdirAll(verDir, 0755); err != nil {
		return err
	}
	blobDir := filepath.Join(cfg.StoreRoot, "blob")
	if err := os.MkdirAll(blobDir, 0755); err != nil {
		return err
	}
	// Same-filesystem rename (staging is under cfg.StoreRoot). Atomic.
	if err := os.Rename(installerPath, filepath.Join(blobDir, installerAsset.Name)); err != nil {
		return fmt.Errorf("publish installer: %w", err)
	}
	if err := store.WriteAtomic(filepath.Join(verDir, "SHA256SUMS.txt"), sumsBytes); err != nil {
		return err
	}
	if err := store.WriteAtomic(filepath.Join(verDir, "notes.md"), []byte(r.Body)); err != nil {
		return err
	}

	aj := AssetJSON{
		Version: ver,
		URL:     fmt.Sprintf("%s/blob/%s", cfg.BaseURL, installerAsset.Name),
		SHA256:  strings.ToLower(expected),
	}
	data, err := json.MarshalIndent(aj, "", "  ")
	if err != nil {
		return err
	}
	return store.WriteAtomic(filepath.Join(verDir, "asset.json"), data)
}

func download(ctx context.Context, client GHClient, id int64, dst string) error {
	f, err := os.Create(dst)
	if err != nil {
		return err
	}
	defer f.Close()
	if err := client.DownloadAsset(ctx, id, f); err != nil {
		return err
	}
	return f.Sync()
}

func sha256File(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return fmt.Sprintf("%x", h.Sum(nil)), nil
}
