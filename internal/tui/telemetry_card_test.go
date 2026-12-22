package tui

import "testing"

// A question card behind the Telemetry view is not on screen, so a letter must not answer it.
func TestALetterInTheTelemetryViewAnswersNoCard(t *testing.T) {
	m, _ := cardAsked(t, 160, 30)
	m = deliver(m, enterKey())
	if got := press(m, "b"); got.palette.step != paletteConfirm {
		t.Fatalf("the card does not have the focus:\n%s", plain(got))
	}
	m = press(m, "T")
	if !m.trends.open {
		t.Fatalf("T did not open the Telemetry view:\n%s", plain(m))
	}
	if got := press(m, "b"); got.palette.step != paletteClosed {
		t.Errorf("a letter answered a card that is not on screen:\n%s", plain(got))
	}
}
