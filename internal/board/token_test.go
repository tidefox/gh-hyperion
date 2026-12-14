package board

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func env(m map[string]string) func(string) string { return func(k string) string { return m[k] } }

func ghFails(context.Context) (string, error) { panic("gh must not run") }

func TestTokenFromEnvironment(t *testing.T) {
	got, err := Token(context.Background(), env(map[string]string{TokenEnv: " tok123\n"}), "", ghFails)
	if err != nil || got != "tok123" {
		t.Fatalf("got %q, %v", got, err)
	}
}

func TestTokenFromGh(t *testing.T) {
	gh := func(context.Context) (string, error) { return "gho_fromgh\n", nil }
	got, err := Token(context.Background(), env(nil), "", gh)
	if err != nil || got != "gho_fromgh" {
		t.Fatalf("got %q, %v", got, err)
	}
}

func TestTokenMissing(t *testing.T) {
	gh := func(context.Context) (string, error) { return "", errors.New("gh auth token: not logged in") }
	_, err := Token(context.Background(), env(nil), "", gh)
	if err == nil || !strings.Contains(err.Error(), TokenEnv) || !strings.Contains(err.Error(), "not logged in") {
		t.Fatalf("error = %v", err)
	}
	empty := func(context.Context) (string, error) { return "  \n", nil }
	if _, err := Token(context.Background(), env(nil), "", empty); err == nil {
		t.Fatal("an empty token was accepted")
	}
}

func TestTokenRejectsWhitespace(t *testing.T) {
	_, err := Token(context.Background(), env(map[string]string{TokenEnv: "ab cd"}), "", ghFails)
	if err == nil {
		t.Fatal("accepted")
	}
	if strings.Contains(err.Error(), "ab cd") {
		t.Fatalf("error shows the token: %v", err)
	}
}

// tokenFile writes a board token file with the given mode and returns its path.
func tokenFile(t *testing.T, content string, mode os.FileMode) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "board-token")
	if err := os.WriteFile(path, []byte(content), mode); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(path, mode); err != nil { // WriteFile is subject to the umask
		t.Fatal(err)
	}
	return path
}

func TestTokenFromFile(t *testing.T) {
	path := tokenFile(t, "ghp_fromfile\n", 0o600)
	got, err := Token(context.Background(), env(nil), path, ghFails)
	if err != nil || got != "ghp_fromfile" {
		t.Fatalf("got %q, %v", got, err)
	}
}

func TestTokenEnvironmentBeatsFile(t *testing.T) {
	path := tokenFile(t, "ghp_fromfile\n", 0o600)
	got, err := Token(context.Background(), env(map[string]string{TokenEnv: "ghp_fromenv"}), path, ghFails)
	if err != nil || got != "ghp_fromenv" {
		t.Fatalf("got %q, %v", got, err)
	}
}

func TestTokenMissingFileFallsThroughToGh(t *testing.T) {
	gh := func(context.Context) (string, error) { return "gho_fromgh", nil }
	got, err := Token(context.Background(), env(nil), filepath.Join(t.TempDir(), "board-token"), gh)
	if err != nil || got != "gho_fromgh" {
		t.Fatalf("got %q, %v", got, err)
	}
}

func TestTokenRefusesAFileOthersCanRead(t *testing.T) {
	for _, mode := range []os.FileMode{0o640, 0o604, 0o644} {
		path := tokenFile(t, "ghp_secretvalue\n", mode)
		_, err := Token(context.Background(), env(nil), path, ghFails) // gh must not be tried instead
		if err == nil || !strings.Contains(err.Error(), "chmod 600") || strings.Contains(err.Error(), "ghp_secretvalue") {
			t.Fatalf("mode %o: error = %v", mode, err)
		}
	}
}

func TestTokenRefusesAnEmptyOrSpacedFile(t *testing.T) {
	for _, content := range []string{"", " \n", "ab cd\n"} {
		path := tokenFile(t, content, 0o600)
		_, err := Token(context.Background(), env(nil), path, ghFails)
		if err == nil || strings.Contains(err.Error(), "ab cd") {
			t.Fatalf("content %q: error = %v", content, err)
		}
	}
}

// fakeGh puts a `gh` that runs script first on PATH.
func fakeGh(t *testing.T, script string) {
	t.Helper()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "gh"), []byte("#!/bin/sh\n"+script+"\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
}

func TestGhAuthToken(t *testing.T) {
	fakeGh(t, `[ "$1 $2" = "auth token" ] && echo gho_from_fake_gh`)
	got, err := GhAuthToken(context.Background())
	if err != nil || strings.TrimSpace(got) != "gho_from_fake_gh" {
		t.Fatalf("got %q, %v", got, err)
	}
}

func TestGhAuthTokenFailure(t *testing.T) {
	fakeGh(t, `echo "You are not logged into any GitHub hosts." >&2; exit 1`)
	_, err := GhAuthToken(context.Background())
	if err == nil || !strings.Contains(err.Error(), "not logged into") {
		t.Fatalf("error = %v", err)
	}
}
