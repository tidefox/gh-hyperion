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
	got, err := Token(context.Background(), env(map[string]string{TokenEnv: " tok123\n"}), ghFails)
	if err != nil || got != "tok123" {
		t.Fatalf("got %q, %v", got, err)
	}
}

func TestTokenFromGh(t *testing.T) {
	gh := func(context.Context) (string, error) { return "gho_fromgh\n", nil }
	got, err := Token(context.Background(), env(nil), gh)
	if err != nil || got != "gho_fromgh" {
		t.Fatalf("got %q, %v", got, err)
	}
}

func TestTokenMissing(t *testing.T) {
	gh := func(context.Context) (string, error) { return "", errors.New("gh auth token: not logged in") }
	_, err := Token(context.Background(), env(nil), gh)
	if err == nil || !strings.Contains(err.Error(), TokenEnv) || !strings.Contains(err.Error(), "not logged in") {
		t.Fatalf("error = %v", err)
	}
	empty := func(context.Context) (string, error) { return "  \n", nil }
	if _, err := Token(context.Background(), env(nil), empty); err == nil {
		t.Fatal("an empty token was accepted")
	}
}

func TestTokenRejectsWhitespace(t *testing.T) {
	_, err := Token(context.Background(), env(map[string]string{TokenEnv: "ab cd"}), ghFails)
	if err == nil {
		t.Fatal("accepted")
	}
	if strings.Contains(err.Error(), "ab cd") {
		t.Fatalf("error shows the token: %v", err)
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
