package main

import (
	"context"
	"fmt"
	"io"
	"os"

	"github.com/tidefox/gh-hyperion/internal/board"
	"github.com/tidefox/gh-hyperion/internal/ghapp"
)

// What each act asks of GitHub, as narrow as it can be. They are within what ADR 0003 gives
// the App.
var (
	readPerms    = map[string]string{"pull_requests": "read", "checks": "read", "statuses": "read", "contents": "read", "metadata": "read"}
	logPerms     = map[string]string{"actions": "read", "metadata": "read"}
	commentPerms = map[string]string{"issues": "write", "metadata": "read"}
)

// gitHub is a client for one repository, and where its token came from.
type gitHub struct {
	*ghapp.Client
	Source string // "app" or "user"
	close  func()
}

// Close revokes an installation token. A user's token is not ours to revoke.
func (g *gitHub) Close() {
	if g.close != nil {
		g.close()
	}
}

// openGitHub returns a client for owner/repo with the given permissions. Reads and issue
// lines are the App's, like every act on a repository (ADR 0003): when an App ID is
// configured (appID) it mints a token for this one repository and these permissions, and an
// App that fails is an error, not a reason to fall back. Without an App, a user's token (the board's:
// HYPERION_BOARD_TOKEN, else `gh auth token`) does the same read-only work, and says so.
func openGitHub(ctx context.Context, owner, repo string, perms map[string]string, stderr io.Writer) (*gitHub, error) {
	id, err := appID()
	if err != nil {
		return nil, err
	}
	if id != "" {
		app, err := loadApp()
		if err != nil {
			return nil, err
		}
		inst, err := app.Installation(ctx, owner, repo)
		if err != nil {
			return nil, fmt.Errorf("%w\n%s", err, app.Explain(ctx))
		}
		c, err := app.Mint(ctx, inst, repo, perms)
		if err != nil {
			return nil, err
		}
		return &gitHub{Client: c, Source: "app", close: func() { revoke(c, "github", stderr) }}, nil
	}
	tok, err := board.Token(ctx, os.Getenv, boardTokenPath(), ghToken)
	if err != nil {
		return nil, fmt.Errorf("no GitHub App (no HYPERION_APP_ID or app-id file) and no user token: %w", err)
	}
	return &gitHub{Client: ghapp.NewClient(apiBase, tok, nil), Source: "user"}, nil
}
