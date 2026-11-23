package discordgo

import "testing"

// A close code that invalidates the voice session must end the connection: the
// reconnect loop redials with the same token and can never recover from it.
func TestVoiceCloseEndsSession(t *testing.T) {
	cases := map[int]bool{
		4006: true,  // session no longer valid
		4009: true,  // session timed out
		4014: true,  // disconnected
		4017: true,  // DAVE required
		4021: true,  // rate limited
		4022: true,  // call terminated
		1000: false, // normal closure
		1006: false, // abnormal, retry
		4015: false, // voice server crashed, retry
	}
	for code, want := range cases {
		if got := voiceCloseEndsSession(code); got != want {
			t.Errorf("voiceCloseEndsSession(%d) = %v, want %v", code, got, want)
		}
	}
}

func TestVoiceCloseReasonCoversSessionCodes(t *testing.T) {
	for _, code := range []int{4006, 4009} {
		if got := voiceCloseReason(code); got == "" || got == "unknown" {
			t.Errorf("voiceCloseReason(%d) = %q, want an explanation", code, got)
		}
	}
}
