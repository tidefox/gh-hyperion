package changes

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/tidefox/gh-hyperion/internal/board"
)

func readyBlock(lines ...string) string {
	return "Work description.\n\n```hyperion\n" + strings.Join(lines, "\n") + "\n```\n"
}

func jsonString(t *testing.T, s string) string {
	t.Helper()
	b, err := json.Marshal(s)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestPromoteRefusesMissingReadyContractFields(t *testing.T) {
	for name, tc := range map[string]struct {
		body string
		size string
		want []string
	}{
		"missing acceptance": {
			body: readyBlock(`class = "routine"`, `paths = ["internal/export"]`, `done_when = "go test ./internal/export"`),
			size: "S",
			want: []string{"acceptance"},
		},
		"missing paths": {
			body: readyBlock(`class = "routine"`, `acceptance = ["writes CSV"]`, `done_when = "go test ./internal/export"`),
			size: "S",
			want: []string{"paths"},
		},
		"missing done_when": {
			body: readyBlock(`class = "routine"`, `acceptance = ["writes CSV"]`, `paths = ["internal/export"]`),
			size: "S",
			want: []string{"done_when"},
		},
		"missing size": {
			body: readyBlock(`class = "routine"`, `acceptance = ["writes CSV"]`, `paths = ["internal/export"]`, `done_when = "go test ./internal/export"`),
			size: "",
			want: []string{"size"},
		},
		"missing class": {
			body: readyBlock(`acceptance = ["writes CSV"]`, `paths = ["internal/export"]`, `done_when = "go test ./internal/export"`),
			size: "S",
			want: []string{"class"},
		},
		"no block and no size": {
			body: "Just plain text.",
			size: "",
			want: []string{"acceptance", "paths", "done_when", "size", "class"},
		},
	} {
		t.Run(name, func(t *testing.T) {
			f := start()
			f.items[0].Body = tc.body
			f.items[0].Size = tc.size
			p, err := build(t, f, `{"changes": [{"op": "promote", "item": "PVTI_exportXX", "said": "ready to go"}]}`)
			if err == nil {
				t.Fatalf("expected refusal, got plan:\n%s", strings.Join(p.Diff(), "\n"))
			}
			wantMsg := "Ready contract missing: " + strings.Join(tc.want, ", ")
			if !strings.Contains(err.Error(), wantMsg) {
				t.Errorf("err = %v, want %q", err, wantMsg)
			}
		})
	}
}

func TestPromoteReadyContractAcrossChangeSetActs(t *testing.T) {
	fullBody := readyBlock(
		`class = "routine"`,
		`acceptance = ["export writes one row per widget"]`,
		`paths = ["internal/export"]`,
		`done_when = "go test ./internal/export"`,
	)
	archBody := readyBlock(
		`class = "architecture"`,
		`acceptance = ["ADR specifies the new boundary"]`,
		`paths = ["docs/adr"]`,
		`done_when = "go test ./..."`,
	)

	t.Run("edit then promote satisfies contract", func(t *testing.T) {
		f := start()
		f.items[1].Body = ""
		f.items[1].Size = ""
		p, err := build(t, f, `{"changes": [
			{"op": "edit", "item": "PVTI_cacheYYY", "size": "S", "body": `+jsonString(t, fullBody)+`},
			{"op": "promote", "item": "PVTI_cacheYYY", "said": "go"}
		]}`)
		if err != nil {
			t.Fatalf("unexpected refusal: %v", err)
		}
		p.Apply(context.Background(), f, false)
		if f.items[1].Status != board.Ready || f.items[1].Size != "S" {
			t.Errorf("item = %+v", f.items[1])
		}
	})

	t.Run("promote then edit satisfies contract", func(t *testing.T) {
		f := start()
		f.items[1].Body = ""
		f.items[1].Size = ""
		_, err := build(t, f, `{"changes": [
			{"op": "promote", "item": "PVTI_cacheYYY", "said": "go"},
			{"op": "edit", "item": "PVTI_cacheYYY", "size": "M", "body": `+jsonString(t, archBody)+`}
		]}`)
		if err != nil {
			t.Fatalf("unexpected refusal: %v", err)
		}
	})

	t.Run("promote then edit removing block is refused", func(t *testing.T) {
		f := start()
		f.items[0].Body = fullBody
		f.items[0].Size = "S"
		refused(t, f, `{"changes": [
			{"op": "promote", "item": "PVTI_exportXX", "said": "go"},
			{"op": "edit", "item": "PVTI_exportXX", "body": "Text.\n\n`+"```hyperion\\n```"+`"}
		]}`, "Ready contract missing: acceptance, paths, done_when, class")
	})

	t.Run("edit without hyperion block preserves existing contract", func(t *testing.T) {
		f := start()
		f.items[0].Body = fullBody
		f.items[0].Size = "S"
		p, err := build(t, f, `{"changes": [
			{"op": "edit", "item": "PVTI_exportXX", "body": "Updated prose only."},
			{"op": "promote", "item": "PVTI_exportXX", "said": "go"}
		]}`)
		if err != nil {
			t.Fatalf("unexpected refusal: %v", err)
		}
		p.Apply(context.Background(), f, false)
		if f.items[0].Status != board.Ready {
			t.Errorf("status = %s, want Ready", f.items[0].Status)
		}
	})

	t.Run("add and promote new item", func(t *testing.T) {
		f := start()
		// Missing size and class: refused.
		incomplete := readyBlock(`acceptance = ["ok"]`, `paths = ["internal/x"]`, `done_when = "go test ./..."`)
		refused(t, f, `{"changes": [
			{"op": "add", "key": "x", "title": "New slice", "body": `+jsonString(t, incomplete)+`},
			{"op": "promote", "item": "x", "said": "ship it"}
		]}`, "Ready contract missing: size, class")

		// All five fields present: accepted.
		p, err := build(t, f, `{"changes": [
			{"op": "add", "key": "x", "title": "New slice", "size": "S", "body": `+jsonString(t, fullBody)+`},
			{"op": "promote", "item": "x", "said": "ship it"}
		]}`)
		if err != nil {
			t.Fatalf("unexpected refusal: %v", err)
		}
		p.Apply(context.Background(), f, false)
		added := byTitle(f, "New slice")
		if added.Status != board.Ready {
			t.Errorf("added status = %s, want Ready", added.Status)
		}
	})

	t.Run("split part promoted", func(t *testing.T) {
		f := start()
		// Part missing contract fields cannot be promoted.
		refused(t, f, `{"changes": [
			{"op": "split", "item": "PVTI_exportXX", "parts": [
				{"key": "p1", "title": "Part one"},
				{"key": "p2", "title": "Part two"}
			]},
			{"op": "promote", "item": "p1", "said": "go"}
		]}`, "Ready contract missing: acceptance, paths, done_when, size, class")

		// Part with full contract can be promoted while sibling stays in Inbox.
		_, err := build(t, f, `{"changes": [
			{"op": "split", "item": "PVTI_exportXX", "parts": [
				{"key": "p1", "title": "Part one", "size": "S", "body": `+jsonString(t, fullBody)+`},
				{"key": "p2", "title": "Part two"}
			]},
			{"op": "promote", "item": "p1", "said": "go"}
		]}`)
		if err != nil {
			t.Fatalf("unexpected refusal: %v", err)
		}
	})
}
