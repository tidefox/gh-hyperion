package board_test

import (
	"reflect"
	"testing"

	"github.com/tidefox/gh-hyperion/internal/board/boardtest"
)

func tierBoard(t *testing.T, options string) *boardtest.Server {
	t.Helper()
	field := `{"id":"PVTSSF_tier","name":"Tier","dataType":"SINGLE_SELECT","options":[` + options + `]}`
	return boardtest.New(t).OnRaw("Project", 200, projectWithTierField(field)).On("UpdateField", "setup-update-field.json")
}

func TestSetupAddsMissingTierOptions(t *testing.T) {
	for _, tc := range []struct {
		name, have string
		change     string
		want       []map[string]any
	}{
		{
			name:   "only S",
			have:   `{"id":"opt_s","name":"S","color":"RED","description":"small"}`,
			change: "Tier: added options M, L",
			want: []map[string]any{
				{"id": "opt_s", "name": "S", "color": "RED", "description": "small"},
				{"name": "M", "color": "BLUE", "description": ""},
				{"name": "L", "color": "GREEN", "description": ""},
			},
		},
		{
			// SetTier matches without regard to case, so "m" already is M. Other options stay.
			name: "other case and an extra option",
			have: `{"id":"opt_x","name":"XL","color":"PINK","description":"huge"},` +
				`{"id":"opt_m","name":"m","color":"YELLOW"},{"id":"opt_s","name":"S"}`,
			change: "Tier: added option L",
			want: []map[string]any{
				{"id": "opt_x", "name": "XL", "color": "PINK", "description": "huge"},
				{"id": "opt_m", "name": "m", "color": "YELLOW", "description": ""},
				{"id": "opt_s", "name": "S", "color": "GRAY", "description": ""},
				{"name": "L", "color": "GREEN", "description": ""},
			},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := tierBoard(t, tc.have)
			rep, err := setup(t, s)
			if err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(rep.Changes, []string{tc.change}) || len(rep.Notes) != 0 {
				t.Errorf("report = %+v", rep)
			}
			if got := s.Ops(); !reflect.DeepEqual(got, []string{"Project", "UpdateField"}) {
				t.Fatalf("ops = %v", got)
			}
			req, _ := s.Last("UpdateField")
			if req.Vars["field"] != "PVTSSF_tier" {
				t.Errorf("field = %v", req.Vars["field"])
			}
			if got := opts(t, req); !reflect.DeepEqual(got, tc.want) {
				t.Errorf("options = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestSetupLeavesACompleteTierFieldAlone(t *testing.T) {
	s := tierBoard(t, `{"id":"opt_s","name":"S"},{"id":"opt_m","name":"M"},{"id":"opt_l","name":"L"}`)
	rep, err := setup(t, s)
	if err != nil {
		t.Fatal(err)
	}
	if len(rep.Changes) != 0 || len(rep.Notes) != 0 {
		t.Errorf("report = %+v", rep)
	}
	if got := s.Ops(); !reflect.DeepEqual(got, []string{"Project"}) {
		t.Errorf("ops = %v", got)
	}
}
