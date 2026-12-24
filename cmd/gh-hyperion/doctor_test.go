package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// doctorHost is a host set up for Hyperion: App configured, helper and useHttpPath in the
// user's git configuration, the gh wrapper first on PATH. Each test spoils one thing.
func doctorHost(t *testing.T) (lane string, api *fakeAPI, gitconfig string, fakes *doctorFakes) {
	t.Helper()
	lane, api, _ = hostSetup(t)
	trustRepo(t, lane)
	root := t.TempDir()
	gitconfig = filepath.Join(root, "gitconfig")
	os.WriteFile(gitconfig, []byte("[credential \"https://github.com\"]\n\thelper = !hyp credential\n\tuseHttpPath = true\n"), 0o644)
	t.Setenv("GIT_CONFIG_GLOBAL", gitconfig)
	t.Setenv("GIT_CONFIG_SYSTEM", "/dev/null")
	bin := filepath.Join(root, "bin")
	os.Mkdir(bin, 0o755)
	src, err := os.ReadFile(filepath.Join("..", "..", "scripts", "gh-wrapper"))
	if err != nil {
		t.Fatal(err)
	}
	os.WriteFile(filepath.Join(bin, "gh"), src, 0o755)
	os.WriteFile(filepath.Join(bin, "hyp"), []byte("#!/bin/sh\n"), 0o755)
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	return lane, api, gitconfig, withRepoFakes(t, lane, api)
}

func doctor(t *testing.T, lane string) (code int, out string) {
	t.Helper()
	var o, e bytes.Buffer
	code = run([]string{"doctor", "-C", lane}, &o, &e)
	return code, o.String()
}

func TestDoctorPassesOnAHostThatIsSetUp(t *testing.T) {
	lane, _, _, _ := doctorHost(t)
	code, out := doctor(t, lane)
	if code != 0 || strings.Contains(out, "FAIL") || len(lines(out, "ok")) != 19 {
		t.Fatalf("code %d\n%s", code, out)
	}
}

func TestDoctorSaysWhatIsMissing(t *testing.T) {
	for name, c := range map[string]struct {
		spoil func(t *testing.T, gitconfig string)
		fails string // the rule that fails, and its fix
		fix   string
	}{
		"no App ID": {
			func(t *testing.T, _ string) { t.Setenv("HYPERION_APP_ID", "") },
			"the App's ID and key load", "the ID is on the App's settings page",
		},
		"no key": {
			func(t *testing.T, _ string) { t.Setenv("HYPERION_APP_KEY", filepath.Join(t.TempDir(), "missing.pem")) },
			"the App's ID and key load", "app.pem",
		},
		"not installed": {
			func(t *testing.T, _ string) {}, // spoiled through the API below
			"the App is installed on", "not installed anywhere",
		},
		"no helper": {
			func(t *testing.T, g string) {
				os.WriteFile(g, []byte("[credential \"https://github.com\"]\n\tuseHttpPath = true\n"), 0o644)
			},
			"hyp is the only credential helper", "credential.https://github.com.helper",
		},
		"another helper": {
			func(t *testing.T, g string) {
				os.WriteFile(g, []byte("[credential]\n\thelper = store\n[credential \"https://github.com\"]\n\thelper = !hyp credential\n\tuseHttpPath = true\n"), 0o644)
			},
			"hyp is the only credential helper", "empty entry",
		},
		"another helper, dropped by an empty entry": {
			func(t *testing.T, g string) {
				os.WriteFile(g, []byte("[credential]\n\thelper = store\n[credential \"https://github.com\"]\n\thelper =\n\thelper = !hyp credential\n\tuseHttpPath = true\n"), 0o644)
			},
			"", "",
		},
		"no useHttpPath": {
			func(t *testing.T, g string) {
				os.WriteFile(g, []byte("[credential \"https://github.com\"]\n\thelper = !hyp credential\n"), 0o644)
			},
			"useHttpPath", "credential.https://github.com.useHttpPath true",
		},
		"useHttpPath for every host": {
			func(t *testing.T, g string) {
				os.WriteFile(g, []byte("[credential]\n\tuseHttpPath = true\n[credential \"https://github.com\"]\n\thelper = !hyp credential\n"), 0o644)
			},
			"", "", // this is fine: the setting applies to github.com too
		},
		"hyp not on PATH": {
			func(t *testing.T, _ string) {
				// PATH keeps the wrapper's directory but loses hyp.
				bin := t.TempDir()
				src, _ := os.ReadFile(filepath.Join("..", "..", "scripts", "gh-wrapper"))
				os.WriteFile(filepath.Join(bin, "gh"), src, 0o755)
				t.Setenv("PATH", bin+string(os.PathListSeparator)+"/usr/bin"+string(os.PathListSeparator)+"/bin")
			},
			"hyp is on PATH", "ln -s",
		},
		"no wrapper": {
			func(t *testing.T, _ string) {
				bin := t.TempDir()
				os.WriteFile(filepath.Join(bin, "gh"), []byte("#!/bin/sh\nexit 0\n"), 0o755)
				t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
			},
			"the first gh on PATH is the Hyperion wrapper", "scripts/gh-wrapper",
		},
	} {
		t.Run(name, func(t *testing.T) {
			lane, api, gitconfig, _ := doctorHost(t)
			if name == "not installed" {
				api.inst = "404"
			}
			c.spoil(t, gitconfig)
			code, out := doctor(t, lane)
			if c.fails == "" {
				if code != 0 {
					t.Fatalf("code %d\n%s", code, out)
				}
				return
			}
			if code != 1 {
				t.Fatalf("code %d, want 1\n%s", code, out)
			}
			var failing []string
			for _, l := range strings.Split(out, "\n") {
				if strings.HasPrefix(l, "FAIL") {
					failing = append(failing, l)
				}
			}
			if len(failing) == 0 || !strings.Contains(failing[0], c.fails) {
				t.Fatalf("want %q to fail first, got %q\n%s", c.fails, failing, out)
			}
			if !strings.Contains(out, c.fix) {
				t.Fatalf("no fix naming %q\n%s", c.fix, out)
			}
		})
	}
}

func TestDoctorOutsideARepository(t *testing.T) {
	_, _, _, _ = doctorHost(t)
	code, out := doctor(t, t.TempDir())
	if code != 1 || !strings.Contains(out, "FAIL  the App is installed") {
		t.Fatalf("code %d\n%s", code, out)
	}
}

func TestDoctorShowsNoToken(t *testing.T) {
	lane, _, _, _ := doctorHost(t)
	_, out := doctor(t, lane)
	if strings.Contains(out, fakeToken) {
		t.Fatal("doctor printed a token")
	}
}

func TestIsHypHelper(t *testing.T) {
	for v, want := range map[string]bool{
		"!hyp credential":                       true,
		"!gh-hyperion credential":               true,
		"!/home/dana/.local/bin/hyp credential": true,
		"hyp credential":                        false, // git would look for git-credential-hyp
		"!hyp credential get":                   false,
		"!hyp token":                            false,
		"store":                                 false,
		"":                                      false,
		"!/usr/bin/true":                        false,
	} {
		if got := isHypHelper(v); got != want {
			t.Errorf("isHypHelper(%q) = %v, want %v", v, got, want)
		}
	}
}
