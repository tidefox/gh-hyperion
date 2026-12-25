package main

import (
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tidefox/gh-hyperion/internal/board"
	"github.com/tidefox/gh-hyperion/internal/board/boardtest"
	"github.com/tidefox/gh-hyperion/internal/gittest"
	"github.com/tidefox/gh-hyperion/internal/home"
	"github.com/tidefox/gh-hyperion/internal/hook"
)

// TestMain clears inherited GIT_* variables (so tests running git never touch the caller's
// repository), unsets the runner's socket (so no test asks the runner of the lane it runs in)
// and points XDG_CONFIG_HOME at an empty directory (so no test reads the App ID
// or key of the host it runs on). A test that wants a config file sets its own.
func TestMain(m *testing.M) {
	// A run of the whole package is split over processes; each comes back here with -test.run.
	if code, ran := runSharded(); ran {
		os.Exit(code)
	}
	gittest.ClearEnv()
	os.Unsetenv(hook.SocketEnv)
	dir, err := os.MkdirTemp("", "hyp-config-")
	if err != nil {
		panic(err)
	}
	os.Setenv("XDG_CONFIG_HOME", dir)
	// No test reads or writes the host's trust. A test's own hyp process keeps its parent's.
	if os.Getenv("HYP_TEST_HELPER") == "" && os.Getenv("HYP_TEST_FOREMAN") == "" {
		os.Setenv(home.Env, filepath.Join(dir, "home"))
	}
	code := m.Run()
	os.RemoveAll(dir)
	if err := leftInSourceTree(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		code = 1
	}
	os.Exit(code)
}

// appIDConfig makes a config directory, sets XDG_CONFIG_HOME to it and returns the path the
// App ID file would have. A non-empty content writes the file.
func appIDConfig(t *testing.T, content string) string {
	t.Helper()
	cfg := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", cfg)
	path := filepath.Join(cfg, "hyperion", "app-id")
	if content != "" {
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return path
}

func TestAppIDEnvWinsOverFile(t *testing.T) {
	appIDConfig(t, "222\n")
	t.Setenv("HYPERION_APP_ID", "111")
	id, err := appID()
	if err != nil || id != "111" {
		t.Fatalf("appID() = %q, %v; want 111", id, err)
	}
}

func TestAppIDFileWhenEnvUnset(t *testing.T) {
	appIDConfig(t, " 123456 \n")
	t.Setenv("HYPERION_APP_ID", "")
	id, err := appID()
	if err != nil || id != "123456" {
		t.Fatalf("appID() = %q, %v; want 123456", id, err)
	}
}

func TestAppIDMissingFileIsNoApp(t *testing.T) {
	appIDConfig(t, "")
	t.Setenv("HYPERION_APP_ID", "")
	id, err := appID()
	if err != nil || id != "" {
		t.Fatalf("appID() = %q, %v; want no App", id, err)
	}
}

func TestAppIDBadFileIsAnError(t *testing.T) {
	for _, content := range []string{"abc\n", "12 34\n", "-5\n", "0\n", "12abc", "  \n"} {
		path := appIDConfig(t, content)
		t.Setenv("HYPERION_APP_ID", "")
		id, err := appID()
		if err == nil || !strings.Contains(err.Error(), path) {
			t.Errorf("content %q: appID() = %q, %v; want an error naming %s", content, id, err, path)
		}
	}
}

func TestAppIDUnreadableFileIsAnError(t *testing.T) {
	path := appIDConfig(t, "")
	if err := os.MkdirAll(path, 0o700); err != nil { // a directory where the file should be
		t.Fatal(err)
	}
	t.Setenv("HYPERION_APP_ID", "")
	if _, err := appID(); err == nil || !strings.Contains(err.Error(), path) {
		t.Fatalf("appID() error = %v; want one naming %s", err, path)
	}
}

func TestAppIDDefaultsToHomeConfig(t *testing.T) {
	home := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", "")
	t.Setenv("HOME", home)
	t.Setenv("HYPERION_APP_ID", "")
	if err := os.MkdirAll(filepath.Join(home, ".config", "hyperion"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(home, ".config", "hyperion", "app-id"), []byte("42\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if id, err := appID(); err != nil || id != "42" {
		t.Fatalf("appID() = %q, %v; want 42", id, err)
	}
}

// The App-vs-board-token choice sees the file: with the ID only in the file, openGitHub
// goes for the App (and fails on the missing key) instead of using the board token.
func TestOpenGitHubChoosesAppFromFile(t *testing.T) {
	path := appIDConfig(t, "123456\n")
	t.Setenv("HYPERION_APP_ID", "")
	t.Setenv("HYPERION_APP_KEY", "")
	t.Setenv(board.TokenEnv, boardtest.Token)
	_, err := openGitHub(context.Background(), "acme", "widgets", nil, io.Discard)
	if err == nil || !strings.Contains(err.Error(), "app.pem") {
		t.Fatalf("openGitHub error = %v; want the App's missing key (config file %s)", err, path)
	}
}

func TestClaimAppSlugSeesFile(t *testing.T) {
	appIDConfig(t, "123456\n")
	t.Setenv("HYPERION_APP_ID", "")
	t.Setenv("HYPERION_APP_KEY", "")
	if _, err := claimAppSlug(context.Background(), "acme", "widgets"); err == nil || !strings.Contains(err.Error(), "app.pem") {
		t.Fatalf("claimAppSlug error = %v; want the App's missing key", err)
	}
	appIDConfig(t, "")
	if slug, err := claimAppSlug(context.Background(), "acme", "widgets"); err != nil || slug != "" {
		t.Fatalf("claimAppSlug without an App = %q, %v", slug, err)
	}
}

func TestOpenGitHubBadFileIsAnError(t *testing.T) {
	path := appIDConfig(t, "not-a-number\n")
	t.Setenv("HYPERION_APP_ID", "")
	t.Setenv(board.TokenEnv, boardtest.Token)
	_, err := openGitHub(context.Background(), "acme", "widgets", nil, io.Discard)
	if err == nil || !strings.Contains(err.Error(), path) {
		t.Fatalf("openGitHub error = %v; want one naming %s", err, path)
	}
}
