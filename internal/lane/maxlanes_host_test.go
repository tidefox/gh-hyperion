package lane

import "testing"

// The overlay's lane width sits between the environment and the project's ceiling.
func TestResolveHostMaxLanes(t *testing.T) {
	got, err := ResolveHostMaxLanes(0, false, "", 2, 4)
	if err != nil || got != (EffectiveMaxLanes{Value: 2, Ceiling: 4, Source: MaxLanesHost}) {
		t.Fatalf("overlay width: %+v, %v", got, err)
	}
	got, err = ResolveHostMaxLanes(0, false, "1", 2, 4)
	if err != nil || got != (EffectiveMaxLanes{Value: 1, Ceiling: 4, Source: MaxLanesEnvSrc}) {
		t.Fatalf("env beats overlay: %+v, %v", got, err)
	}
	got, err = ResolveHostMaxLanes(3, true, "1", 2, 4)
	if err != nil || got != (EffectiveMaxLanes{Value: 3, Ceiling: 4, Source: MaxLanesFlag}) {
		t.Fatalf("flag beats both: %+v, %v", got, err)
	}
	got, err = ResolveHostMaxLanes(0, false, "", 0, 4)
	if err != nil || got != (EffectiveMaxLanes{Value: 4, Ceiling: 4, Source: MaxLanesAdapter}) {
		t.Fatalf("no overlay width: %+v, %v", got, err)
	}
	// An overlay width over the ceiling is an error, though Load checks it first.
	if _, err := ResolveHostMaxLanes(0, false, "", 5, 4); err == nil {
		t.Fatal("overlay width above the ceiling was accepted")
	}
}
