package gh

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"

	"github.com/google/go-github/v62/github"
)

// Client is a thin wrapper around go-github with the methods the worker
// actually needs. Keeping it small makes it trivial to replace with a fake
// in tests (see internal/worker/worker_test.go).
type Client struct {
	gh    *github.Client
	owner string
	repo  string
}

// NewClient reads the GitHub token from tokenFile (so it can be 0600 and
// rotated without touching the binary) and returns a ready-to-use Client.
func NewClient(owner, repo, tokenFile string) (*Client, error) {
	tok, err := os.ReadFile(tokenFile)
	if err != nil {
		return nil, fmt.Errorf("read token file: %w", err)
	}
	httpClient := &http.Client{}
	c := github.NewClient(httpClient).WithAuthToken(strings.TrimSpace(string(tok)))
	return &Client{gh: c, owner: owner, repo: repo}, nil
}

// ListReleases pages through all GitHub releases for the configured repo.
func (c *Client) ListReleases(ctx context.Context) ([]*github.RepositoryRelease, error) {
	var all []*github.RepositoryRelease
	opt := &github.ListOptions{PerPage: 100}
	for {
		rels, resp, err := c.gh.Repositories.ListReleases(ctx, c.owner, c.repo, opt)
		if err != nil {
			return nil, err
		}
		all = append(all, rels...)
		if resp.NextPage == 0 {
			break
		}
		opt.Page = resp.NextPage
	}
	return all, nil
}

// DownloadAsset streams the release asset identified by assetID into w.
// The caller is responsible for closing whatever w is.
func (c *Client) DownloadAsset(ctx context.Context, assetID int64, w io.Writer) error {
	rc, _, err := c.gh.Repositories.DownloadReleaseAsset(ctx, c.owner, c.repo, assetID, http.DefaultClient)
	if err != nil {
		return err
	}
	defer rc.Close()
	_, err = io.Copy(w, rc)
	return err
}
