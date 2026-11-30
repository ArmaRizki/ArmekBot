package voicemaster

import (
	"fmt"

	"github.com/ArmaRizki/ArmekBot/internal/discord/cmdadapter"
	"github.com/ArmaRizki/ArmekBot/internal/discord/perm"
	"github.com/ArmaRizki/ArmekBot/internal/discord/reply"
	"github.com/ArmaRizki/ArmekBot/internal/discord/voiceroom"
	"github.com/bwmarrin/discordgo"
)

// VoiceMaster sets up the trigger channel that spawns temporary voice rooms.
type VoiceMaster struct {
	Rooms *voiceroom.Service
}

func (c *VoiceMaster) Name() string        { return "voicemaster" }
func (c *VoiceMaster) Description() string { return "Set up temporary voice rooms" }
func (c *VoiceMaster) Group() string       { return "music" }
func (c *VoiceMaster) Category() string    { return "🎵 Music" }

// UserPermissions stays empty: the panel buttons must stay usable by every room
// owner, so the setup check happens in Run instead of the shared middleware.
func (c *VoiceMaster) UserPermissions() []int64 { return nil }

func (c *VoiceMaster) SlashDefinition() *discordgo.ApplicationCommand {
	manageChannels := int64(discordgo.PermissionManageChannels)
	return &discordgo.ApplicationCommand{
		Name:                     c.Name(),
		Description:              c.Description(),
		DefaultMemberPermissions: &manageChannels,
		Options: []*discordgo.ApplicationCommandOption{
			{
				Type:        discordgo.ApplicationCommandOptionSubCommand,
				Name:        "setup",
				Description: "Create the channel that spawns temporary voice rooms",
				Options: []*discordgo.ApplicationCommandOption{
					{
						Type:        discordgo.ApplicationCommandOptionChannel,
						Name:        "trigger",
						Description: "Voice channel users join to create their own room",
						Required:    true,
						ChannelTypes: []discordgo.ChannelType{
							discordgo.ChannelTypeGuildVoice,
						},
					},
					{
						Type:        discordgo.ApplicationCommandOptionChannel,
						Name:        "category",
						Description: "Category the temporary rooms are created in",
						ChannelTypes: []discordgo.ChannelType{
							discordgo.ChannelTypeGuildCategory,
						},
					},
				},
			},
		},
	}
}

func (c *VoiceMaster) Run(ctx interface{}) error {
	slashCtx, ok := ctx.(*cmdadapter.SlashInteractionContext)
	if !ok {
		return nil
	}
	s, e := slashCtx.Session, slashCtx.Event

	if e.Member == nil || !perm.CanManageChannels(s, e.Member, slashCtx.Config) {
		return reply.RespondEphemeral(s, e, "You need the Manage Channels or Administrator permission to set this up.")
	}

	options := e.ApplicationCommandData().Options
	if len(options) == 0 || options[0].Name != "setup" {
		return reply.RespondEphemeral(s, e, "Use /voicemaster setup.")
	}

	var triggerID, categoryID string
	for _, opt := range options[0].Options {
		value, _ := opt.Value.(string)
		switch opt.Name {
		case "trigger":
			triggerID = value
		case "category":
			categoryID = value
		}
	}

	if err := c.Rooms.Setup(s, e.GuildID, triggerID, categoryID); err != nil {
		return reply.RespondEphemeral(s, e, fmt.Sprintf("Setup failed: %v", err))
	}

	msg := fmt.Sprintf("Voice rooms are ready: join <#%s> to get your own room.", triggerID)
	if categoryID != "" {
		msg += fmt.Sprintf(" Rooms are created under <#%s>.", categoryID)
	}
	return reply.RespondEphemeral(s, e, msg)
}

func (c *VoiceMaster) Component(ctx *cmdadapter.ComponentInteractionContext) error {
	return c.Rooms.HandleComponent(ctx.Session, ctx.Event)
}

func (c *VoiceMaster) Modal(ctx *cmdadapter.ModalSubmitContext) error {
	return c.Rooms.HandleModal(ctx.Session, ctx.Event)
}
