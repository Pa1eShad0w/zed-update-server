package worker

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

// fakeGH is an in-memory GHClient. Each release supplies its own asset bytes
// keyed by asset ID. Lets us drive Run() end-to-end without net/http.
type fakeGH struct {
	releases []Release
	bytesByID map[int64][]byte
	downloadCalls int
}

func (f *fakeGH) ListReleases(_ context.Context) ([]Release, error) {
	return f.releases, nil
}

func (f *fakeGH) DownloadAsset(_ context.Context, id int64, w io.Writer) error {
	f.downloadCalls++
	b, ok := f.bytesByID[id]
	if !ok {
		return fmt.Errorf("fakeGH: no bytes for asset id %d", id)
	}
	_, err := w.Write(b)
	return err
}

// helper: build a complete release with sha-matched installer + sums file.
func makeRelease(tag, installerName, body string, installerID, sumsID int64) (Release, map[int64][]byte) {
	installer := []byte("fake installer bytes for " + tag)
	sum := sha256.Sum256(installer)
	sumsLine := fmt.Sprintf("%x *%s\n", sum, installerName)
	r := Release{
		TagName: tag,
		Body:    body,
		Assets: []Asset{
			{ID: installerID, Name: installerName},
			{ID: sumsID, Name: "SHA256SUMS.txt"},
		},
	}
	return r, map[int64][]byte{
		installerID: installer,
		sumsID:      []byte(sumsLine),
	}
}

func TestRun_HappyPath_WritesAssetJsonAndUpdatesLatest(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("symlink swap requires SeCreateSymbolicLink on Windows; deploy target is Linux")
	}
	store := t.TempDir()
	r, bytes := makeRelease(
		"v0.250.0-fork.3",
		"Zed-Fork-0.250.0-fork.3-windows-x64.exe",
		"Highlights\n- first fork release",
		11, 12,
	)
	fake := &fakeGH{releases: []Release{r}, bytesByID: bytes}

	cfg := Config{StoreRoot: store, BaseURL: "http://intra.update.corp"}
	if err := Run(context.Background(), cfg, fake); err != nil {
		t.Fatal(err)
	}

	verDir := filepath.Join(store, "releases", "fork", "0.250.0-fork.3")
	data, err := os.ReadFile(filepath.Join(verDir, "asset.json"))
	if err != nil {
		t.Fatal(err)
	}
	var aj AssetJSON
	if err := json.Unmarshal(data, &aj); err != nil {
		t.Fatal(err)
	}
	if aj.Version != "0.250.0-fork.3" {
		t.Errorf("version=%q", aj.Version)
	}
	if aj.URL != "http://intra.update.corp/blob/Zed-Fork-0.250.0-fork.3-windows-x64.exe" {
		t.Errorf("url=%q", aj.URL)
	}
	expected := fmt.Sprintf("%x", sha256.Sum256([]byte("fake installer bytes for v0.250.0-fork.3")))
	if aj.SHA256 != expected {
		t.Errorf("sha256=%q want %q", aj.SHA256, expected)
	}

	// notes.md present.
	notes, err := os.ReadFile(filepath.Join(verDir, "notes.md"))
	if err != nil {
		t.Fatal(err)
	}
	if string(notes) != "Highlights\n- first fork release" {
		t.Errorf("notes mismatch: %q", notes)
	}

	// SHA256SUMS.txt preserved verbatim.
	if _, err := os.Stat(filepath.Join(verDir, "SHA256SUMS.txt")); err != nil {
		t.Errorf("SHA256SUMS.txt missing: %v", err)
	}

	// Blob landed.
	blob := filepath.Join(store, "blob", "Zed-Fork-0.250.0-fork.3-windows-x64.exe")
	if _, err := os.Stat(blob); err != nil {
		t.Errorf("blob missing: %v", err)
	}

	// latest symlink points at the published version.
	target, err := os.Readlink(filepath.Join(store, "releases", "fork", "latest"))
	if err != nil {
		t.Fatal(err)
	}
	if filepath.Base(target) != "0.250.0-fork.3" {
		t.Errorf("latest -> %s", target)
	}

	// .staging cleared (the per-release scratch dir was removed via
	// defer; the parent .staging dir itself may remain — that's fine).
	staging := filepath.Join(store, ".staging")
	entries, _ := os.ReadDir(staging)
	for _, e := range entries {
		t.Errorf("leftover staging entry: %s", e.Name())
	}
}

func TestRun_SkipsIncompleteRelease(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("symlink swap requires SeCreateSymbolicLink on Windows; deploy target is Linux")
	}
	store := t.TempDir()
	// Good release.
	good, goodBytes := makeRelease(
		"v0.250.0-fork.1",
		"Zed-Fork-0.250.0-fork.1-windows-x64.exe",
		"notes",
		21, 22,
	)
	// Incomplete: SHA256SUMS.txt missing.
	incomplete := Release{
		TagName: "v0.250.0-fork.2",
		Body:    "notes",
		Assets:  []Asset{{ID: 31, Name: "Zed-Fork-0.250.0-fork.2-windows-x64.exe"}},
	}
	fake := &fakeGH{
		releases:  []Release{incomplete, good},
		bytesByID: goodBytes,
	}
	cfg := Config{StoreRoot: store, BaseURL: "http://intra.update.corp"}
	if err := Run(context.Background(), cfg, fake); err != nil {
		t.Fatal(err)
	}

	// fork.1 published.
	if _, err := os.Stat(filepath.Join(store, "releases", "fork", "0.250.0-fork.1", "asset.json")); err != nil {
		t.Errorf("good release not published: %v", err)
	}
	// fork.2 NOT published.
	if _, err := os.Stat(filepath.Join(store, "releases", "fork", "0.250.0-fork.2")); !os.IsNotExist(err) {
		t.Errorf("incomplete release was published: err=%v", err)
	}
	// latest still points at fork.1.
	target, _ := os.Readlink(filepath.Join(store, "releases", "fork", "latest"))
	if filepath.Base(target) != "0.250.0-fork.1" {
		t.Errorf("latest -> %s; want 0.250.0-fork.1", target)
	}
}

func TestRun_SkipsEmptyBody(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("symlink swap requires SeCreateSymbolicLink on Windows; deploy target is Linux")
	}
	store := t.TempDir()
	r, bytes := makeRelease("v0.250.0-fork.0", "x.exe", "   \n  ", 1, 2)
	fake := &fakeGH{releases: []Release{r}, bytesByID: bytes}
	cfg := Config{StoreRoot: store, BaseURL: "http://intra.update.corp"}
	if err := Run(context.Background(), cfg, fake); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(store, "releases", "fork", "0.250.0-fork.0")); !os.IsNotExist(err) {
		t.Errorf("empty-body release was published")
	}
}

func TestRun_RejectsShaMismatch(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("symlink swap requires SeCreateSymbolicLink on Windows; deploy target is Linux")
	}
	store := t.TempDir()
	// Build a release whose SHA256SUMS claims a wrong hash.
	installerName := "Zed-Fork-0.250.0-fork.4-windows-x64.exe"
	wrongHash := "deadbeef" + "00000000000000000000000000000000000000000000000000000000"
	sumsLine := fmt.Sprintf("%s *%s\n", wrongHash, installerName)
	r := Release{
		TagName: "v0.250.0-fork.4",
		Body:    "notes",
		Assets: []Asset{
			{ID: 41, Name: installerName},
			{ID: 42, Name: "SHA256SUMS.txt"},
		},
	}
	fake := &fakeGH{
		releases: []Release{r},
		bytesByID: map[int64][]byte{
			41: []byte("payload"),
			42: []byte(sumsLine),
		},
	}
	cfg := Config{StoreRoot: store, BaseURL: "http://intra.update.corp"}
	if err := Run(context.Background(), cfg, fake); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(store, "releases", "fork", "0.250.0-fork.4")); !os.IsNotExist(err) {
		t.Errorf("sha-mismatch release was published")
	}
}

func TestRun_IgnoresNonForkTag(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("symlink swap requires SeCreateSymbolicLink on Windows; deploy target is Linux")
	}
	store := t.TempDir()
	good, bytes := makeRelease(
		"v0.250.0-fork.0",
		"Zed-Fork.exe",
		"notes",
		1, 2,
	)
	stranger := Release{
		TagName: "v0.250.0", // upstream-style tag
		Body:    "notes",
		Assets: []Asset{
			{ID: 99, Name: "upstream.exe"},
			{ID: 98, Name: "SHA256SUMS.txt"},
		},
	}
	fake := &fakeGH{releases: []Release{stranger, good}, bytesByID: bytes}
	cfg := Config{StoreRoot: store, BaseURL: "http://intra.update.corp"}
	if err := Run(context.Background(), cfg, fake); err != nil {
		t.Fatal(err)
	}
	// Stranger never downloaded.
	if fake.downloadCalls != 2 {
		t.Errorf("downloadCalls=%d; want 2 (sums + installer of the fork tag only)", fake.downloadCalls)
	}
}

func TestRun_IdempotentSecondRun(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("symlink swap requires SeCreateSymbolicLink on Windows; deploy target is Linux")
	}
	store := t.TempDir()
	r, bytes := makeRelease("v0.250.0-fork.0", "Zed-Fork.exe", "notes", 1, 2)
	fake := &fakeGH{releases: []Release{r}, bytesByID: bytes}
	cfg := Config{StoreRoot: store, BaseURL: "http://intra.update.corp"}

	if err := Run(context.Background(), cfg, fake); err != nil {
		t.Fatal(err)
	}
	first := fake.downloadCalls
	if err := Run(context.Background(), cfg, fake); err != nil {
		t.Fatal(err)
	}
	if fake.downloadCalls != first {
		t.Errorf("second Run re-downloaded assets: calls before=%d after=%d", first, fake.downloadCalls)
	}
}

func TestRun_PicksHighestSemverForLatest(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("symlink swap requires SeCreateSymbolicLink on Windows; deploy target is Linux")
	}
	store := t.TempDir()
	r1, b1 := makeRelease("v0.250.0-fork.9", "a.exe", "notes", 1, 2)
	r2, b2 := makeRelease("v0.250.0-fork.10", "b.exe", "notes", 3, 4)
	// Merge bytes.
	bytes := map[int64][]byte{}
	for k, v := range b1 {
		bytes[k] = v
	}
	for k, v := range b2 {
		bytes[k] = v
	}
	// Deliberately list older first to confirm UpdateLatest re-sorts on disk.
	fake := &fakeGH{releases: []Release{r1, r2}, bytesByID: bytes}
	cfg := Config{StoreRoot: store, BaseURL: "http://intra.update.corp"}
	if err := Run(context.Background(), cfg, fake); err != nil {
		t.Fatal(err)
	}
	target, _ := os.Readlink(filepath.Join(store, "releases", "fork", "latest"))
	if filepath.Base(target) != "0.250.0-fork.10" {
		t.Errorf("latest -> %s; want 0.250.0-fork.10 (numeric prerelease sort)", target)
	}
}
