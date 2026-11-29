package voiceroom

import "testing"

func TestRegistryCopyOnRead(t *testing.T) {
	r := NewRegistry()
	r.Add(Room{ChannelID: "c1", GuildID: "g1", OwnerID: "u1", Name: "🔊 A"})

	got, ok := r.Get("c1")
	if !ok {
		t.Fatal("Get(c1) = not found")
	}
	got.Name = "mutated"
	if again, _ := r.Get("c1"); again.Name != "🔊 A" {
		t.Fatalf("stored room changed through a copy: %q", again.Name)
	}

	if !r.Update("c1", func(room *Room) { room.Locked = true }) {
		t.Fatal("Update(c1) = false")
	}
	if again, _ := r.Get("c1"); !again.Locked {
		t.Fatal("Update did not persist Locked")
	}
	if r.Update("missing", func(*Room) {}) {
		t.Fatal("Update(missing) = true")
	}
}

func TestRegistryByGuildAndRemove(t *testing.T) {
	r := NewRegistry()
	r.Add(Room{ChannelID: "c1", GuildID: "g1"})
	r.Add(Room{ChannelID: "c2", GuildID: "g1"})
	r.Add(Room{ChannelID: "c3", GuildID: "g2"})

	if rooms := r.ByGuild("g1"); len(rooms) != 2 {
		t.Fatalf("ByGuild(g1) = %d rooms, want 2", len(rooms))
	}
	r.Remove("c1")
	r.Remove("c1") // idempotent
	if rooms := r.ByGuild("g1"); len(rooms) != 1 {
		t.Fatalf("after Remove, ByGuild(g1) = %d rooms, want 1", len(rooms))
	}
}
