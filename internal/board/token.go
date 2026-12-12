package board

import (
	"bytes"
	"context"
	"errors"
	"os/exec"
	"strings"
	"unicode"
)

// TokenEnv names the environment variable that holds the board's token.
const TokenEnv = "HYPERION_BOARD_TOKEN"

// Token finds the token the board is read and written with: the environment variable if it
// is set, else what `gh auth token` prints. The board lives in a Project, which a GitHub App
// cannot reach on a personal account (docs/adr/0003-agent-credentials.md), so this is a
// user's token: classic with the `project` scope, or fine-grained with Projects access.
// Errors never contain it.
//
// ghToken runs `gh auth token`; tests give their own.
func Token(ctx context.Context, getenv func(string) string, ghToken func(context.Context) (string, error)) (string, error) {
	tok := strings.TrimSpace(getenv(TokenEnv))
	if tok == "" {
		var err error
		if tok, err = ghToken(ctx); err != nil {
			return "", errors.New("no board token: set " + TokenEnv + ", or log in with `gh auth login` (" + err.Error() + ")")
		}
		tok = strings.TrimSpace(tok)
	}
	if tok == "" {
		return "", errors.New("no board token: " + TokenEnv + " and `gh auth token` are both empty")
	}
	if strings.IndexFunc(tok, func(r rune) bool { return unicode.IsSpace(r) || unicode.IsControl(r) }) >= 0 {
		return "", errors.New("board token has whitespace or control characters in it")
	}
	return tok, nil
}

// GhAuthToken runs `gh auth token`. The error is gh's own message, which is not the token.
func GhAuthToken(ctx context.Context) (string, error) {
	cmd := exec.CommandContext(ctx, "gh", "auth", "token")
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	if err := cmd.Run(); err != nil {
		if msg := strings.TrimSpace(stderr.String()); msg != "" {
			return "", errors.New("gh auth token: " + msg)
		}
		return "", err
	}
	return stdout.String(), nil
}
