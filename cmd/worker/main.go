// Command worker is the entrypoint binary for the intranet pull worker.
// It loads a YAML config, opens a GitHub-authenticated client, and runs
// one pull cycle (workflow: gh -> verify -> publish -> repoint latest).
//
// Single-instance enforcement is the systemd unit's job (flock -n), not
// this binary's. Keeping locking out of the program means ops can also
// run it manually under the same lock for one-off troubleshooting.
package main

import (
	"context"
	"flag"
	"io"
	"log"
	"os"

	"gopkg.in/yaml.v3"

	"zed-fork-update-worker/internal/gh"
	"zed-fork-update-worker/internal/worker"
)

type fileConfig struct {
	GitHub struct {
		Owner     string `yaml:"owner"`
		Repo      string `yaml:"repo"`
		TokenFile string `yaml:"token_file"`
	} `yaml:"github"`
	Store struct {
		Root string `yaml:"root"`
	} `yaml:"store"`
	Server struct {
		BaseURL string `yaml:"base_url"`
	} `yaml:"server"`
}

// ghAdapter narrows the concrete gh.Client (which returns go-github types)
// into worker.GHClient (which speaks only the worker's reduced Release shape).
// This keeps internal/worker free of any go-github dependency, so tests can
// substitute a tiny in-memory fake.
type ghAdapter struct {
	c *gh.Client
}

func (a *ghAdapter) ListReleases(ctx context.Context) ([]worker.Release, error) {
	rels, err := a.c.ListReleases(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]worker.Release, 0, len(rels))
	for _, r := range rels {
		assets := make([]worker.Asset, 0, len(r.Assets))
		for _, a := range r.Assets {
			assets = append(assets, worker.Asset{
				ID:   a.GetID(),
				Name: a.GetName(),
			})
		}
		out = append(out, worker.Release{
			TagName: r.GetTagName(),
			Body:    r.GetBody(),
			Assets:  assets,
		})
	}
	return out, nil
}

func (a *ghAdapter) DownloadAsset(ctx context.Context, id int64, w io.Writer) error {
	return a.c.DownloadAsset(ctx, id, w)
}

func main() {
	configPath := flag.String("config", "/etc/zed-fork-update-worker/config.yaml", "config file path")
	flag.Parse()

	data, err := os.ReadFile(*configPath)
	if err != nil {
		log.Fatalf("read config: %v", err)
	}
	var c fileConfig
	if err := yaml.Unmarshal(data, &c); err != nil {
		log.Fatalf("parse config: %v", err)
	}
	if c.GitHub.Owner == "" || c.GitHub.Repo == "" || c.GitHub.TokenFile == "" {
		log.Fatalf("config: github.{owner,repo,token_file} must all be set")
	}
	if c.Store.Root == "" {
		log.Fatalf("config: store.root must be set")
	}
	if c.Server.BaseURL == "" {
		log.Fatalf("config: server.base_url must be set")
	}

	ghc, err := gh.NewClient(c.GitHub.Owner, c.GitHub.Repo, c.GitHub.TokenFile)
	if err != nil {
		log.Fatalf("gh client: %v", err)
	}

	cfg := worker.Config{
		Owner:     c.GitHub.Owner,
		Repo:      c.GitHub.Repo,
		StoreRoot: c.Store.Root,
		BaseURL:   c.Server.BaseURL,
	}

	if err := worker.Run(context.Background(), cfg, &ghAdapter{c: ghc}); err != nil {
		log.Fatalf("worker run: %v", err)
	}
	log.Printf("worker run complete")
}
