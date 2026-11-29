package storage

import "github.com/keshon/datastore"

// VoiceMasterSettings returns the guild's auto-room configuration, or nil when
// the guild never ran /voicemaster setup.
func (s *Storage) VoiceMasterSettings(guildID string) (*VoiceMasterSettings, error) {
	vm := s.guildSettings(guildID).VoiceMaster
	if vm == nil || vm.TriggerChannelID == "" {
		return nil, nil
	}
	out := *vm
	return &out, nil
}

// SetVoiceMasterSettings stores the guild's auto-room configuration.
func (s *Storage) SetVoiceMasterSettings(guildID string, vm VoiceMasterSettings) error {
	return s.db.Update(func(tx *datastore.Tx) error {
		col := datastore.In(tx, s.settings)
		g := guildSettingsIn(col, guildID)
		g.VoiceMaster = &vm
		return col.Put(g)
	})
}

// ClearVoiceMasterSettings removes the guild's auto-room configuration.
func (s *Storage) ClearVoiceMasterSettings(guildID string) error {
	return s.db.Update(func(tx *datastore.Tx) error {
		col := datastore.In(tx, s.settings)
		g := guildSettingsIn(col, guildID)
		if g.VoiceMaster == nil {
			return nil
		}
		g.VoiceMaster = nil
		return col.Put(g)
	})
}
