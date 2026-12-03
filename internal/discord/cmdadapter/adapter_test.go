package cmdadapter

import "testing"

type stubCommand struct{}

func (s *stubCommand) Name() string              { return "stub" }
func (s *stubCommand) Description() string       { return "stub command" }
func (s *stubCommand) Group() string             { return "core" }
func (s *stubCommand) Category() string          { return "Core" }
func (s *stubCommand) UserPermissions() []int64  { return nil }
func (s *stubCommand) Run(ctx interface{}) error { return nil }

type modalCommand struct {
	stubCommand
	calls int
}

func (m *modalCommand) Modal(*ModalSubmitContext) error {
	m.calls++
	return nil
}

func TestAdapterDelegatesModal(t *testing.T) {
	m := &modalCommand{}
	if err := (&Adapter{Cmd: m}).Modal(&ModalSubmitContext{}); err != nil {
		t.Fatalf("Modal: %v", err)
	}
	if m.calls != 1 {
		t.Fatalf("modal calls = %d, want 1", m.calls)
	}

	// A command without Modal handling must not panic or error.
	if err := (&Adapter{Cmd: &stubCommand{}}).Modal(&ModalSubmitContext{}); err != nil {
		t.Fatalf("command without Modal: %v", err)
	}
}
