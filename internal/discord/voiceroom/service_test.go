package voiceroom

import (
	"testing"

	"github.com/bwmarrin/discordgo"
)

func TestOverwrites(t *testing.T) {
	s := &Service{}
	guildID, ownerID, botID := "g1", "u1", "bot1"

	byID := func(list []*discordgo.PermissionOverwrite) map[string]*discordgo.PermissionOverwrite {
		out := make(map[string]*discordgo.PermissionOverwrite, len(list))
		for _, o := range list {
			out[o.ID] = o
		}
		return out
	}

	open := byID(s.overwrites(guildID, ownerID, botID, false, false))
	if open[guildID].Deny != 0 {
		t.Fatalf("@everyone deny = %b, want 0", open[guildID].Deny)
	}
	if open[guildID].Allow&discordgo.PermissionViewChannel == 0 ||
		open[guildID].Allow&discordgo.PermissionVoiceConnect == 0 {
		t.Fatalf("@everyone allow = %b, want ViewChannel|Connect", open[guildID].Allow)
	}

	locked := byID(s.overwrites(guildID, ownerID, botID, true, false))
	if locked[guildID].Deny&discordgo.PermissionVoiceConnect == 0 {
		t.Fatal("locked room does not deny Connect to @everyone")
	}
	if locked[guildID].Allow&discordgo.PermissionVoiceConnect != 0 {
		t.Fatal("locked room still allows Connect to @everyone")
	}
	if locked[ownerID].Deny != 0 {
		t.Fatal("locked room denies the owner")
	}

	hidden := byID(s.overwrites(guildID, ownerID, botID, false, true))
	if hidden[guildID].Deny&discordgo.PermissionViewChannel == 0 {
		t.Fatal("hidden room does not deny ViewChannel to @everyone")
	}
	if hidden[ownerID].Allow&discordgo.PermissionViewChannel == 0 {
		t.Fatal("hidden room denies the owner the view")
	}
	if hidden[botID].Allow&discordgo.PermissionManageChannels == 0 {
		t.Fatal("bot cannot manage the room")
	}
	if hidden[botID].Allow&discordgo.PermissionSendMessages == 0 {
		t.Fatal("bot cannot post the panel")
	}
}

func TestPanelComponents(t *testing.T) {
	row, ok := panelComponents(Room{})[0].(discordgo.ActionsRow)
	if !ok {
		t.Fatal("panel is not an actions row")
	}
	if len(row.Components) != 5 {
		t.Fatalf("panel has %d buttons, want 5", len(row.Components))
	}
	want := []string{"voicemaster:lock", "voicemaster:hide", "voicemaster:rename", "voicemaster:limit", "voicemaster:delete"}
	for i, id := range want {
		button, ok := row.Components[i].(discordgo.Button)
		if !ok {
			t.Fatalf("component %d is not a button", i)
		}
		if button.CustomID != id {
			t.Fatalf("component %d custom id = %q, want %q", i, button.CustomID, id)
		}
	}

	locked, _ := panelComponents(Room{Locked: true})[0].(discordgo.ActionsRow)
	if got := locked.Components[0].(discordgo.Button).Label; got != "🔓 Unlock" {
		t.Fatalf("locked label = %q", got)
	}
}

func TestModalValue(t *testing.T) {
	i := &discordgo.InteractionCreate{Interaction: &discordgo.Interaction{
		Type: discordgo.InteractionModalSubmit,
		Data: discordgo.ModalSubmitInteractionData{
			CustomID: "voicemaster:rename",
			Components: []discordgo.MessageComponent{
				&discordgo.ActionsRow{Components: []discordgo.MessageComponent{
					&discordgo.TextInput{CustomID: "rename", Value: "My room"},
				}},
			},
		},
	}}
	if got := modalValue(i, "rename"); got != "My room" {
		t.Fatalf("modalValue = %q, want %q", got, "My room")
	}
	if got := modalValue(i, "limit"); got != "" {
		t.Fatalf("modalValue(missing) = %q, want empty", got)
	}
}

func TestTruncate(t *testing.T) {
	if got := truncate("abcdef", 3); got != "abc" {
		t.Fatalf("truncate = %q", got)
	}
	if got := truncate("🔊 room", 100); got != "🔊 room" {
		t.Fatalf("truncate short = %q", got)
	}
}

func TestOwnedRoom(t *testing.T) {
	const guildID, triggerID = "g1", "trigger"
	everyone := []*discordgo.PermissionOverwrite{{ID: guildID, Type: discordgo.PermissionOverwriteTypeRole}}

	if !ownedRoom(&discordgo.Channel{ID: "room1", PermissionOverwrites: everyone}, guildID, triggerID) {
		t.Fatal("room carrying the @everyone overwrite was not recognized")
	}
	if ownedRoom(&discordgo.Channel{ID: triggerID, PermissionOverwrites: everyone}, guildID, triggerID) {
		t.Fatal("trigger channel must never be swept")
	}
	if ownedRoom(&discordgo.Channel{ID: "manual"}, guildID, triggerID) {
		t.Fatal("channel without an @everyone overwrite must be left alone")
	}
}
