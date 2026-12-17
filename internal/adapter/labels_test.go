package adapter

import (
	"errors"
	"strings"
	"testing"
)

func TestLabelsFileDefault(t *testing.T) {
	a, err := Parse([]byte(minimal), "/work/acme-widgets/.hyperion.toml")
	if err != nil {
		t.Fatal(err)
	}
	if a.Labels.File != DefaultLabelsFile {
		t.Fatalf("Labels.File = %q, want %q", a.Labels.File, DefaultLabelsFile)
	}
	if DefaultLabelsFile != ".github/labels.yml" {
		t.Fatalf("DefaultLabelsFile = %q, want .github/labels.yml", DefaultLabelsFile)
	}
}

func TestLabelsFileCustomAndErrors(t *testing.T) {
	base := minimal + "\n[labels]\nfile = \"config/labels.yml\"\n"
	a, err := Parse([]byte(base), "/work/acme-widgets/.hyperion.toml")
	if err != nil {
		t.Fatalf("valid labels.file rejected: %v", err)
	}
	if a.Labels.File != "config/labels.yml" {
		t.Fatalf("Labels.File = %q, want config/labels.yml", a.Labels.File)
	}

	bad := []struct {
		name string
		val  string
		want string
	}{
		{"empty", `""`, "single-line"},
		{"whitespace", `"   "`, "single-line"},
		{"multiline", `"a\nb"`, "single-line"},
		{"absolute", `"/etc/labels.yml"`, "relative path"},
		{"parent traversal", `"../labels.yml"`, "relative path"},
		{"nested parent traversal", `"a/../b/labels.yml"`, "relative path"},
	}
	for _, tc := range bad {
		t.Run(tc.name, func(t *testing.T) {
			text := minimal + "\n[labels]\nfile = " + tc.val + "\n"
			_, err := Parse([]byte(text), "/work/acme-widgets/.hyperion.toml")
			var es *Errors
			if !errors.As(err, &es) {
				t.Fatalf("got %v, want *Errors", err)
			}
			found := false
			for _, p := range es.List {
				if p.Key == "labels.file" && strings.Contains(p.Msg, tc.want) {
					found = true
				}
			}
			if !found {
				t.Fatalf("no labels.file error containing %q in:\n%v", tc.want, err)
			}
		})
	}
}
