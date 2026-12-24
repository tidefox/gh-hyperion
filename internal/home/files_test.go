package home

import (
	"os"
	"path/filepath"
	"slices"
	"testing"
)

// host is a user home of its own with no environment set.
func host(t *testing.T) (user string) {
	t.Helper()
	user = t.TempDir()
	t.Setenv("HOME", user)
	for _, k := range []string{Env, "XDG_CONFIG_HOME", "XDG_STATE_HOME"} {
		t.Setenv(k, "")
	}
	return user
}

func mkdir(t *testing.T, path string) {
	t.Helper()
	if err := os.MkdirAll(path, 0o700); err != nil {
		t.Fatal(err)
	}
}

func touch(t *testing.T, path string) {
	t.Helper()
	mkdir(t, filepath.Dir(path))
	if err := os.WriteFile(path, nil, 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestConfigFile(t *testing.T) {
	user := host(t)
	old := filepath.Join(user, ".config", "hyperion", "pools.toml")
	mine := filepath.Join(user, ".hyperion", "pools.toml")
	check := func(want string) {
		t.Helper()
		if got, err := ConfigFile("pools.toml"); err != nil || got != want {
			t.Errorf("got %q, %v; want %q", got, err, want)
		}
	}
	check(old)
	mkdir(t, filepath.Dir(mine))
	check(old)
	touch(t, mine)
	check(mine)

	moved := t.TempDir()
	t.Setenv(Env, moved)
	check(old)
	touch(t, filepath.Join(moved, "pools.toml"))
	check(filepath.Join(moved, "pools.toml"))

	t.Setenv(Env, "relative")
	if got, err := ConfigFile("pools.toml"); err == nil {
		t.Errorf("a relative %s gave %q", Env, got)
	}
}

func TestStateDirIsOneOrTheOtherAsAWhole(t *testing.T) {
	for name, c := range map[string]struct {
		make []string // under the user home
		want string
	}{
		"nothing yet":            {nil, ".local/state/hyperion"},
		"old state alone":        {[]string{".local/state/hyperion"}, ".local/state/hyperion"},
		"a home with no state":   {[]string{".hyperion", ".local/state/hyperion"}, ".local/state/hyperion"},
		"a home and no old":      {[]string{".hyperion"}, ".hyperion/state"},
		"state in both":          {[]string{".hyperion/state", ".local/state/hyperion"}, ".hyperion/state"},
		"state in the home only": {[]string{".hyperion/state"}, ".hyperion/state"},
	} {
		t.Run(name, func(t *testing.T) {
			user := host(t)
			for _, d := range c.make {
				mkdir(t, filepath.Join(user, d))
			}
			if got, err := StateDir(); err != nil || got != filepath.Join(user, c.want) {
				t.Errorf("got %q, %v; want %q", got, err, c.want)
			}
		})
	}
}

func TestPrivate(t *testing.T) {
	user := host(t)
	got := This().Private()
	for _, want := range []string{"/.hyperion/**", "/.config/hyperion/**", "/.local/state/hyperion/**"} {
		if !slices.Contains(got, user+want) {
			t.Errorf("Private lacks %s: %v", want, got)
		}
	}
}

func TestPrivateFromLaneLeavesTheLaneItsOwnDirectory(t *testing.T) {
	user := host(t)
	touch(t, filepath.Join(user, ".hyperion", "notes"))
	mkdir(t, filepath.Join(user, ".hyperion", "lanes"))
	config := filepath.Join(user, ".hyperion", "lanes", "acme-widgets", "PVTI_x.claude")
	got := This().PrivateFromLane(config)
	for _, want := range []string{
		"/.hyperion/state/**", "/.hyperion/*.pem", "/.hyperion/notes",
		"/.config/hyperion/**", "/.local/state/hyperion/**",
	} {
		if !slices.Contains(got, user+want) {
			t.Errorf("lacks %s: %v", want, got)
		}
	}
	for _, not := range []string{"/.hyperion/**", "/.hyperion/lanes/**", "/.hyperion/lanes"} {
		if slices.Contains(got, user+not) {
			t.Errorf("%s covers the lane's own directory", not)
		}
	}
	// A lane claimed while its directory was under the old state directory keeps it.
	got = This().PrivateFromLane(filepath.Join(user, ".local", "state", "hyperion", "acme-widgets", "PVTI_x.claude"))
	if slices.Contains(got, user+"/.local/state/hyperion/**") || !slices.Contains(got, user+"/.config/hyperion/**") {
		t.Errorf("old lane: %v", got)
	}
}
