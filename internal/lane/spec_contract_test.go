package lane

import (
	"errors"
	"reflect"
	"strings"
	"testing"

	"github.com/tidefox/gh-hyperion/internal/board"
)

func TestParseAndSetSpecReadyFields(t *testing.T) {
	for name, tc := range map[string]struct {
		inner string
		want  Spec
		err   string
	}{
		"routine class and acceptance": {
			inner: "class = \"routine\"\nacceptance = [\"prints CSV\", \"exits 0\"]\npaths = [\"internal/export\"]\ndone_when = \"go test ./internal/export\"",
			want: Spec{
				Class:      ClassRoutine,
				Acceptance: []string{"prints CSV", "exits 0"},
				Paths:      []string{"internal/export"},
				DoneWhen:   "go test ./internal/export",
			},
		},
		"architecture class": {
			inner: "class = \"architecture\"\nacceptance = [\"ADR explains the boundary\"]",
			want: Spec{
				Class:      ClassArchitecture,
				Acceptance: []string{"ADR explains the boundary"},
			},
		},
		"bad class": {
			inner: `class = "major"`,
			err:   `class "major" must be one of routine, architecture`,
		},
		"case sensitive class": {
			inner: `class = "Routine"`,
			err:   `class "Routine" must be one of routine, architecture`,
		},
		"empty acceptance entry": {
			inner: `acceptance = ["ok", "   "]`,
			err:   "acceptance[1]: is empty",
		},
		"acceptance entry too long": {
			inner: `acceptance = ["` + strings.Repeat("a", maxDoneWhen+1) + `"]`,
			err:   "acceptance[0]: is",
		},
		"too many acceptance entries": {
			inner: `acceptance = [` + strings.TrimSuffix(strings.Repeat(`"x",`, maxAcceptance+1), ",") + `]`,
			err:   "acceptance has",
		},
	} {
		t.Run(name, func(t *testing.T) {
			got, found, err := ParseSpec(block(tc.inner))
			if tc.err != "" {
				if err == nil || !strings.Contains(err.Error(), tc.err) {
					t.Fatalf("ParseSpec err = %v, want %q", err, tc.err)
				}
				return
			}
			if err != nil || !found || !reflect.DeepEqual(got, tc.want) {
				t.Fatalf("ParseSpec = (%+v, %v, %v), want (%+v, true, nil)", got, found, err, tc.want)
			}
			written, err := SetSpec("Intro.\n", got)
			if err != nil {
				t.Fatalf("SetSpec: %v", err)
			}
			back, found, err := ParseSpec(written)
			if err != nil || !found || !reflect.DeepEqual(back, got) {
				t.Fatalf("round-trip = (%+v, %v, %v), want %+v", back, found, err, got)
			}
		})
	}
}

func TestCheckReadyContract(t *testing.T) {
	full := Spec{
		Class:      ClassRoutine,
		Acceptance: []string{"prints CSV"},
		Paths:      []string{"internal/export"},
		DoneWhen:   "go test ./internal/export",
	}
	if err := CheckReadyContract(full, "S"); err != nil {
		t.Fatalf("routine full contract failed: %v", err)
	}
	arch := full
	arch.Class = ClassArchitecture
	if err := CheckReadyContract(arch, "M"); err != nil {
		t.Fatalf("architecture full contract failed: %v", err)
	}

	for name, tc := range map[string]struct {
		spec Spec
		size string
		want []string
	}{
		"missing acceptance": {
			spec: Spec{Class: ClassRoutine, Paths: []string{"a"}, DoneWhen: "check"},
			size: "S",
			want: []string{"acceptance"},
		},
		"whitespace acceptance": {
			spec: Spec{Class: ClassRoutine, Acceptance: []string{"  "}, Paths: []string{"a"}, DoneWhen: "check"},
			size: "S",
			want: []string{"acceptance"},
		},
		"missing paths": {
			spec: Spec{Class: ClassRoutine, Acceptance: []string{"ok"}, DoneWhen: "check"},
			size: "S",
			want: []string{"paths"},
		},
		"missing done_when": {
			spec: Spec{Class: ClassRoutine, Acceptance: []string{"ok"}, Paths: []string{"a"}},
			size: "S",
			want: []string{"done_when"},
		},
		"whitespace done_when": {
			spec: Spec{Class: ClassRoutine, Acceptance: []string{"ok"}, Paths: []string{"a"}, DoneWhen: " \t\n "},
			size: "S",
			want: []string{"done_when"},
		},
		"missing size": {
			spec: full,
			size: "",
			want: []string{"size"},
		},
		"whitespace size": {
			spec: full,
			size: "  ",
			want: []string{"size"},
		},
		"missing class": {
			spec: Spec{Acceptance: []string{"ok"}, Paths: []string{"a"}, DoneWhen: "check"},
			size: "S",
			want: []string{"class"},
		},
		"invalid class": {
			spec: Spec{Class: "other", Acceptance: []string{"ok"}, Paths: []string{"a"}, DoneWhen: "check"},
			size: "S",
			want: []string{"class"},
		},
		"missing all": {
			spec: Spec{},
			size: "",
			want: []string{"acceptance", "paths", "done_when", "size", "class"},
		},
	} {
		t.Run(name, func(t *testing.T) {
			if got := ReadyContractMissing(tc.spec, tc.size); !reflect.DeepEqual(got, tc.want) {
				t.Errorf("ReadyContractMissing = %v, want %v", got, tc.want)
			}
			err := CheckReadyContract(tc.spec, tc.size)
			if err == nil {
				t.Fatal("expected error")
			}
			wantMsg := "Ready contract missing: " + strings.Join(tc.want, ", ")
			if err.Error() != wantMsg {
				t.Errorf("err = %q, want %q", err.Error(), wantMsg)
			}
		})
	}
}

func TestPickRequireReadyContract(t *testing.T) {
	validBody := block("class = \"routine\"\nacceptance = [\"passes\"]\npaths = [\"internal/good\"]\ndone_when = \"go test ./internal/good\"")
	good := board.Item{
		ID: "PVTI_good0001", Kind: board.KindDraft, Title: "Good item",
		Body: validBody, Status: board.Ready, Priority: "P1", Size: "S",
	}

	for field, bad := range map[string]board.Item{
		"acceptance": {
			ID: "PVTI_bad00001", Kind: board.KindDraft, Title: "No acceptance",
			Body: block("class = \"routine\"\npaths = [\"a\"]\ndone_when = \"ok\""), Status: board.Ready, Priority: "P0", Size: "S",
		},
		"paths": {
			ID: "PVTI_bad00002", Kind: board.KindDraft, Title: "No paths",
			Body: block("class = \"routine\"\nacceptance = [\"ok\"]\ndone_when = \"ok\""), Status: board.Ready, Priority: "P0", Size: "S",
		},
		"done_when": {
			ID: "PVTI_bad00003", Kind: board.KindDraft, Title: "No done_when",
			Body: block("class = \"routine\"\nacceptance = [\"ok\"]\npaths = [\"a\"]"), Status: board.Ready, Priority: "P0", Size: "S",
		},
		"size": {
			ID: "PVTI_bad00004", Kind: board.KindDraft, Title: "No size",
			Body: block("class = \"routine\"\nacceptance = [\"ok\"]\npaths = [\"a\"]\ndone_when = \"ok\""), Status: board.Ready, Priority: "P0", Size: "",
		},
		"class": {
			ID: "PVTI_bad00005", Kind: board.KindDraft, Title: "No class",
			Body: block("acceptance = [\"ok\"]\npaths = [\"a\"]\ndone_when = \"ok\""), Status: board.Ready, Priority: "P0", Size: "S",
		},
	} {
		t.Run("missing "+field, func(t *testing.T) {
			// Passes over the incomplete P0 item and picks the complete P1 item.
			p, err := Pick(PickInput{Items: []board.Item{bad, good}, MaxLanes: 1, RequireReadyContract: true})
			if err != nil || p.Item.ID != good.ID || len(p.Skipped) != 1 || !strings.Contains(p.Skipped[0].Reason, field) {
				t.Fatalf("pick with fallback = (%+v, %v), want %s with skip naming %q", p, err, good.ID, field)
			}
			// Refuses when no complete item is Ready.
			_, err = Pick(PickInput{Items: []board.Item{bad}, MaxLanes: 1, RequireReadyContract: true})
			var none *NoneError
			if !errors.As(err, &none) || !strings.Contains(err.Error(), "Ready contract missing: "+field) {
				t.Fatalf("none err = %v, want missing %q", err, field)
			}
			// Refuses when named explicitly, even with Attended: true.
			_, err = Pick(PickInput{Items: []board.Item{bad, good}, MaxLanes: 1, Only: bad.ID, Attended: true, RequireReadyContract: true})
			if err == nil || !strings.Contains(err.Error(), "Ready contract missing: "+field) {
				t.Fatalf("only err = %v, want missing %q", err, field)
			}
		})
	}
}
