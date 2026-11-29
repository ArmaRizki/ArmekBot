package discord

import "testing"

func TestMatchesComponentID(t *testing.T) {
	cases := []struct {
		customID string
		command  string
		want     bool
	}{
		{"voicemaster", "voicemaster", true},
		{"voicemaster:lock", "voicemaster", true},
		{"voicemaster:rename", "voicemaster", true},
		{"voicemasterx", "voicemaster", false},
		{"voicemaster", "voice", false},
	}
	for _, c := range cases {
		if got := matchesComponentID(c.customID, c.command); got != c.want {
			t.Errorf("matchesComponentID(%q, %q) = %v, want %v", c.customID, c.command, got, c.want)
		}
	}
}
