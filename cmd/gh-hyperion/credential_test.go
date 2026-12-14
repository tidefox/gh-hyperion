package main

import (
	"bytes"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

// hostSetup is setup with a private cache directory and no App ID file, and tokens that
// last an hour.
func hostSetup(t *testing.T) (lane string, api *fakeAPI, cache string) {
	t.Helper()
	lane, _, api = setup(t)
	api.expiresIn = time.Hour
	rt := t.TempDir()
	t.Setenv("XDG_RUNTIME_DIR", rt)
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	return lane, api, filepath.Join(rt, "hyperion-tokens")
}

func credential(t *testing.T, op, input string) (code int, out, errb string) {
	t.Helper()
	var o, e bytes.Buffer
	code = runWith([]string{"credential", op}, strings.NewReader(input), &o, &e)
	return code, o.String(), e.String()
}

const gitAsk = "protocol=https\nhost=github.com\npath=acme/widgets.git\n\n"

func TestCredentialGetMintsOnceAndServesFromTheCache(t *testing.T) {
	_, api, cache := hostSetup(t)
	for i := 0; i < 3; i++ {
		code, out, errb := credential(t, "get", gitAsk)
		if code != 0 || errb != "" {
			t.Fatalf("get %d: code %d, stderr %q", i, code, errb)
		}
		if want := "username=x-access-token\npassword=" + fakeToken + "\n"; out != want {
			t.Fatalf("get %d: stdout %q, want %q", i, out, want)
		}
	}
	want := []map[string]any{{"contents": "write", "metadata": "read"}}
	if !reflect.DeepEqual(api.perms, want) {
		t.Fatalf("minted %v, want one token with %v", api.perms, want)
	}
	if api.revoked != 0 {
		t.Fatalf("a cached token was revoked %d times", api.revoked)
	}
	entries, err := os.ReadDir(cache)
	if err != nil || len(entries) != 1 {
		t.Fatalf("cache %v, %v", entries, err)
	}
	if fi, _ := entries[0].Info(); fi.Mode().Perm() != 0o600 {
		t.Fatalf("cache file mode %v", fi.Mode())
	}
	if di, _ := os.Stat(cache); di.Mode().Perm() != 0o700 {
		t.Fatalf("cache directory mode %v", di.Mode())
	}
}

func TestCredentialEraseMakesTheNextGetMintANewToken(t *testing.T) {
	_, api, _ := hostSetup(t)
	credential(t, "get", gitAsk)
	if code, out, errb := credential(t, "erase", gitAsk+"username=x-access-token\npassword="+fakeToken+"\n"); code != 0 || out != "" || errb != "" {
		t.Fatalf("erase: code %d, stdout %q, stderr %q", code, out, errb)
	}
	credential(t, "get", gitAsk)
	if len(api.perms) != 2 {
		t.Fatalf("minted %d tokens, want a second one after erase", len(api.perms))
	}
}

func TestCredentialNeedsTheRepositoryPath(t *testing.T) {
	_, api, cache := hostSetup(t)
	code, out, errb := credential(t, "get", "protocol=https\nhost=github.com\n\n")
	if code != 1 || out != "" {
		t.Fatalf("code %d, stdout %q", code, out)
	}
	if !strings.Contains(errb, "useHttpPath") {
		t.Fatalf("stderr %q does not say what to set", errb)
	}
	if len(api.perms) != 0 {
		t.Fatalf("minted %v with no repository to narrow to", api.perms)
	}
	if _, err := os.Stat(cache); err == nil {
		t.Fatal("wrote a cache")
	}
	// Nothing to erase is not an error.
	if code, _, errb := credential(t, "erase", "protocol=https\nhost=github.com\n\n"); code != 0 || errb != "" {
		t.Fatalf("erase with no path: code %d, stderr %q", code, errb)
	}
}

func TestCredentialIsSilentForOtherHostsAndProtocols(t *testing.T) {
	_, api, _ := hostSetup(t)
	for _, in := range []string{
		"protocol=https\nhost=gitlab.example.com\npath=acme/widgets.git\n\n",
		"protocol=https\nhost=github.com.evil.example\npath=acme/widgets.git\n\n",
		"protocol=http\nhost=github.com\npath=acme/widgets.git\n\n",
		"protocol=ssh\nhost=github.com\n\n",
		"",
	} {
		if code, out, errb := credential(t, "get", in); code != 0 || out != "" || errb != "" {
			t.Errorf("%q: code %d, stdout %q, stderr %q", in, code, out, errb)
		}
	}
	if len(api.perms) != 0 {
		t.Fatalf("minted %v for a host that is not github.com", api.perms)
	}
}

func TestCredentialStoreDoesNothing(t *testing.T) {
	_, api, cache := hostSetup(t)
	if code, out, errb := credential(t, "store", gitAsk+"username=x-access-token\npassword="+fakeToken+"\n"); code != 0 || out != "" || errb != "" {
		t.Fatalf("store: code %d, stdout %q, stderr %q", code, out, errb)
	}
	if len(api.perms) != 0 {
		t.Fatal("store minted a token")
	}
	if _, err := os.Stat(cache); err == nil {
		t.Fatal("store wrote a cache")
	}
}

func TestCredentialRefusesWhenTheAppIsNotInstalledOrNotConfigured(t *testing.T) {
	_, api, _ := hostSetup(t)
	api.inst = "404"
	code, out, errb := credential(t, "get", gitAsk)
	if code != 1 || out != "" || !strings.Contains(errb, "404") {
		t.Fatalf("not installed: code %d, stdout %q, stderr %q", code, out, errb)
	}
	if strings.Contains(errb, fakeToken) {
		t.Fatal("stderr shows a token")
	}

	t.Setenv("HYPERION_APP_ID", "")
	code, out, errb = credential(t, "get", gitAsk)
	if code != 1 || out != "" || errb == "" {
		t.Fatalf("no App: code %d, stdout %q, stderr %q", code, out, errb)
	}
}

func TestCredentialUsage(t *testing.T) {
	for _, args := range [][]string{{"credential"}, {"credential", "fill"}, {"credential", "get", "extra"}} {
		var o, e bytes.Buffer
		if code := runWith(args, strings.NewReader(""), &o, &e); code != 2 {
			t.Errorf("%v: code %d, want 2", args, code)
		}
	}
}

func TestTokenPrintsOnlyTheTokenAndCachesIt(t *testing.T) {
	lane, api, _ := hostSetup(t)
	for i := 0; i < 2; i++ {
		var out, errb bytes.Buffer
		if code := run([]string{"token", "-C", lane}, &out, &errb); code != 0 || errb.Len() != 0 {
			t.Fatalf("token: code %d, stderr %q", code, &errb)
		}
		if out.String() != fakeToken+"\n" {
			t.Fatalf("stdout %q", &out)
		}
	}
	want := []map[string]any{{
		"pull_requests": "read", "issues": "write", "contents": "read", "metadata": "read",
		"checks": "read", "statuses": "read", "actions": "read",
	}}
	if !reflect.DeepEqual(api.perms, want) {
		t.Fatalf("minted %v, want one token with %v", api.perms, want)
	}
}

func TestTokenAndHelperTokensAreSeparate(t *testing.T) {
	_, api, _ := hostSetup(t)
	credential(t, "get", gitAsk)
	var out, errb bytes.Buffer
	if code := run([]string{"token", "-R", "acme/widgets"}, &out, &errb); code != 0 {
		t.Fatalf("token -R: code %d, stderr %q", code, &errb)
	}
	if len(api.perms) != 2 {
		t.Fatalf("minted %v: the git token must not be served as the gh token", api.perms)
	}
	// No token holds contents write (a push, a merge) and pull requests write (an approval)
	// together, and the gh token holds neither write: the App cannot approve what it merges.
	for _, p := range api.perms {
		if p["contents"] == "write" && p["pull_requests"] == "write" {
			t.Fatalf("a token can approve and merge: %v", p)
		}
	}
	if p := api.perms[1]; p["contents"] != "read" || p["pull_requests"] != "read" {
		t.Fatalf("the gh token can write contents or pull requests: %v", p)
	}
}

func TestTokenRefusals(t *testing.T) {
	_, api, _ := hostSetup(t)
	for _, args := range [][]string{
		{"token", "-R", "not-a-repo"},
		{"token", "-R", "acme/.."},
		{"token", "extra"},
	} {
		var out, errb bytes.Buffer
		if code := run(args, &out, &errb); code != 2 || out.Len() != 0 {
			t.Errorf("%v: code %d, stdout %q", args, code, &out)
		}
	}
	var out, errb bytes.Buffer
	if code := run([]string{"token", "-C", t.TempDir()}, &out, &errb); code != 1 || out.Len() != 0 {
		t.Errorf("outside a repository: code %d, stdout %q", code, &out)
	}
	if len(api.perms) != 0 {
		t.Fatalf("minted %v for a refused request", api.perms)
	}
}
