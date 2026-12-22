package foreman

import (
	"reflect"
	"testing"
	"time"

	"github.com/tidefox/gh-hyperion/internal/board"
)

func TestSnapshotKeepsAContractWithOnlyDependencies(t *testing.T) {
	items := []board.Item{{ID: "PVTI_a", Status: board.Ready, Body: "```hyperion\ndepends_on = [\"PVTI_b\"]\n```\n"}}
	c := BuildSnapshot("acme-widgets", time.Now(), items, nil, nil).Items[0].Contract
	if want := (&SnapshotContract{DependsOn: []string{"PVTI_b"}}); !reflect.DeepEqual(c, want) {
		t.Errorf("contract = %+v, want %+v", c, want)
	}
}
