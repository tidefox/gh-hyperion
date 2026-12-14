package board

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"unicode"
)

// TokenEnv names the environment variable that holds the board's token.
const TokenEnv = "HYPERION_BOARD_TOKEN"

// TokenFile is the name of the file in the config directory that holds the board's token.
const TokenFile = "board-token"

// Token finds the token the board is read and written with: the environment variable if it
// is set, else the token file (path; "" for none; a missing file is skipped, one that is
// there but unusable is an error, never a reason to try gh), else what `gh auth token`
// prints. The file comes before gh so a bare session needs no variable and no login: on a
// host without a gh login there is nothing for gh to print.
//
// The board lives in a Project, which a GitHub App cannot reach on a personal account
// (docs/adr/0003-agent-credentials.md), so this is a user's token: classic with the
// `project` scope, or fine-grained with Projects access. Errors never contain it.
//
// ghToken runs `gh auth token`; tests give their own.
func Token(ctx context.Context, getenv func(string) string, path string, ghToken func(context.Context) (string, error)) (string, error) {
	tok := strings.TrimSpace(getenv(TokenEnv))
	if tok == "" && path != "" {
		var found bool
		var err error
		if tok, found, err = readTokenFile(path); err != nil {
			return "", err
		}
		if found && tok == "" {
			return "", errors.New(path + " is empty")
		}
	}
	if tok == "" {
		var err error
		if tok, err = ghToken(ctx); err != nil {
			return "", errors.New("no board token: set " + TokenEnv + ", put one in the " + TokenFile + " file of the config directory, or log in with `gh auth login` (" + err.Error() + ")")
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

// readTokenFile returns the trimmed contents of the token file, and whether it exists. A
// file anyone but its owner can read is refused, as the token cache's files are; the error
// names the path, never the contents.
func readTokenFile(path string) (tok string, found bool, err error) {
	fi, err := os.Stat(path)
	if errors.Is(err, os.ErrNotExist) {
		return "", false, nil
	}
	if err != nil {
		return "", false, fmt.Errorf("reading the board token: %w", err)
	}
	if !fi.Mode().IsRegular() {
		return "", false, fmt.Errorf("%s is not a regular file", path)
	}
	if fi.Mode().Perm()&0o077 != 0 {
		return "", false, fmt.Errorf("%s can be read by others; run chmod 600 on it (or replace the token: it may have been seen)", path)
	}
	b, err := os.ReadFile(path)
	if err != nil {
		return "", false, fmt.Errorf("reading the board token: %w", err)
	}
	return strings.TrimSpace(string(b)), true, nil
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
