package lane

import (
	"reflect"
	"testing"
)

func TestCycle(t *testing.T) {
	for name, tc := range map[string]struct {
		deps map[string][]string
		want []string
	}{
		"none":          {map[string][]string{"a": {"b"}, "b": {"c"}}, nil},
		"diamond":       {map[string][]string{"a": {"b", "c"}, "b": {"d"}, "c": {"d"}}, nil},
		"self":          {map[string][]string{"a": {"a"}}, []string{"a", "a"}},
		"two":           {map[string][]string{"a": {"b"}, "b": {"a"}}, []string{"a", "b", "a"}},
		"behind a tail": {map[string][]string{"x": {"a"}, "a": {"b"}, "b": {"c"}, "c": {"b"}}, []string{"b", "c", "b"}},
	} {
		if got := Cycle(tc.deps); !reflect.DeepEqual(got, tc.want) {
			t.Errorf("%s: Cycle = %v, want %v", name, got, tc.want)
		}
	}
}
