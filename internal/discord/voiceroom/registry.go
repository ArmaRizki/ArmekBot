package voiceroom

import "sync"

// Room is one temporary voice channel created for a user.
type Room struct {
	ChannelID string
	GuildID   string
	OwnerID   string
	Name      string
	// Locked denies Connect to @everyone; Hidden also denies ViewChannel.
	Locked bool
	Hidden bool
	// UserLimit is 0 for no limit; PanelMessageID is the room's control panel.
	UserLimit      int
	PanelMessageID string
}

// Registry tracks the temporary rooms of every guild. It is memory only: after a
// restart the sweep in Service.SweepOrphans deletes whatever is left behind.
//
// Reads return copies: voice-state handlers run on their own goroutine, so a
// shared pointer would be a data race against a button press editing the room.
type Registry struct {
	mu    sync.Mutex
	rooms map[string]Room // keyed by channel id
}

// NewRegistry returns an empty registry.
func NewRegistry() *Registry {
	return &Registry{rooms: make(map[string]Room)}
}

// Add records a room. A room without a channel id is ignored.
func (r *Registry) Add(room Room) {
	if room.ChannelID == "" {
		return
	}
	r.mu.Lock()
	r.rooms[room.ChannelID] = room
	r.mu.Unlock()
}

// Get returns a copy of the room for a channel.
func (r *Registry) Get(channelID string) (Room, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	room, ok := r.rooms[channelID]
	return room, ok
}

// Update applies fn to the stored room and reports false when the channel is not
// a registered room.
func (r *Registry) Update(channelID string, fn func(*Room)) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	room, ok := r.rooms[channelID]
	if !ok {
		return false
	}
	fn(&room)
	r.rooms[channelID] = room
	return true
}

// Remove drops a room (idempotent).
func (r *Registry) Remove(channelID string) {
	r.mu.Lock()
	delete(r.rooms, channelID)
	r.mu.Unlock()
}

// ByGuild lists copies of the guild's rooms.
func (r *Registry) ByGuild(guildID string) []Room {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := make([]Room, 0, len(r.rooms))
	for _, room := range r.rooms {
		if room.GuildID == guildID {
			out = append(out, room)
		}
	}
	return out
}
