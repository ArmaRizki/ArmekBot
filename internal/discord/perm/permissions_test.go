package perm

import (
	"testing"

	"github.com/bwmarrin/discordgo"
)

func memberWithPerms(perms int64) *discordgo.Member {
	// Interaction member payloads have no GuildID; the checks must still work.
	return &discordgo.Member{
		User:        &discordgo.User{ID: "u1"},
		Permissions: perms,
	}
}

func TestIsAdministratorUsesPayloadPermissions(t *testing.T) {
	if !IsAdministrator(nil, memberWithPerms(discordgo.PermissionAdministrator), nil) {
		t.Fatal("administrator bit in the interaction payload was not honored")
	}
	if IsAdministrator(nil, memberWithPerms(discordgo.PermissionManageChannels), nil) {
		t.Fatal("Manage Channels alone must not count as administrator")
	}
	if IsAdministrator(nil, nil, nil) {
		t.Fatal("nil member counted as administrator")
	}
}

func TestCanManageChannels(t *testing.T) {
	cases := []struct {
		name  string
		perms int64
		want  bool
	}{
		{"administrator", discordgo.PermissionAdministrator, true},
		{"manage channels", discordgo.PermissionManageChannels, true},
		{"none", discordgo.PermissionViewChannel, false},
	}
	for _, c := range cases {
		if got := CanManageChannels(nil, memberWithPerms(c.perms), nil); got != c.want {
			t.Errorf("%s: CanManageChannels = %v, want %v", c.name, got, c.want)
		}
	}
}
