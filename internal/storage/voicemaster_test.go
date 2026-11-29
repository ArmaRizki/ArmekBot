package storage

import "testing"

func TestVoiceMasterSettingsRoundTrip(t *testing.T) {
	s := newTestStorage(t)

	if vm, err := s.VoiceMasterSettings("g"); err != nil || vm != nil {
		t.Fatalf("unset guild = %v, %v; want nil, nil", vm, err)
	}

	want := VoiceMasterSettings{TriggerChannelID: "c1", CategoryID: "cat1"}
	if err := s.SetVoiceMasterSettings("g", want); err != nil {
		t.Fatal(err)
	}
	got, err := s.VoiceMasterSettings("g")
	if err != nil {
		t.Fatal(err)
	}
	if got == nil || *got != want {
		t.Fatalf("settings = %+v, want %+v", got, want)
	}

	// Clearing removes the trigger, so the guild looks unconfigured again.
	if err := s.ClearVoiceMasterSettings("g"); err != nil {
		t.Fatal(err)
	}
	if vm, err := s.VoiceMasterSettings("g"); err != nil || vm != nil {
		t.Fatalf("after clear = %v, %v; want nil, nil", vm, err)
	}
}

// Setting the trigger must not wipe the guild's disabled command groups.
func TestVoiceMasterSettingsKeepOtherGuildSettings(t *testing.T) {
	s := newTestStorage(t)
	if err := s.DisableGroup("g", "music"); err != nil {
		t.Fatal(err)
	}
	if err := s.SetVoiceMasterSettings("g", VoiceMasterSettings{TriggerChannelID: "c1"}); err != nil {
		t.Fatal(err)
	}
	disabled, err := s.DisabledGroups("g")
	if err != nil {
		t.Fatal(err)
	}
	if len(disabled) != 1 || disabled[0] != "music" {
		t.Fatalf("disabled groups = %v, want [music]", disabled)
	}
}
