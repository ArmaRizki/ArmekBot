package discord

import (
	"context"

	"github.com/ArmaRizki/ArmekBot/internal/discord/cmdadapter"
	"github.com/ArmaRizki/ArmekBot/internal/discord/reply"
	"github.com/bwmarrin/discordgo"
	"github.com/keshon/command"
)

// onInteractionCreate dispatches slash commands, context menu commands, and component interactions.
func (b *Bot) onInteractionCreate(s *discordgo.Session, i *discordgo.InteractionCreate) {
	// Interaction payloads omit guild_id on the member object, but permission
	// helpers look the guild up through it; fill it in like setGuildIds does for
	// guild events.
	if i.Member != nil && i.Member.GuildID == "" {
		i.Member.GuildID = i.GuildID
	}

	switch i.Type {
	case discordgo.InteractionApplicationCommand:
		b.onApplicationCommand(s, i)
	case discordgo.InteractionMessageComponent:
		b.onComponentInteraction(s, i)
	case discordgo.InteractionModalSubmit:
		b.onModalSubmit(s, i)
	default:
		b.log.Debug().Int("interaction_type", int(i.Type)).Msg("interaction_unhandled")
	}
}

func (b *Bot) onApplicationCommand(s *discordgo.Session, i *discordgo.InteractionCreate) {
	name := i.ApplicationCommandData().Name
	c := command.DefaultRegistry.Get(name)
	if c == nil {
		b.log.Warn().Str("command", name).Msg("command_unknown")
		return
	}

	b.mu.RLock()
	logger := b.cmdLogger
	b.mu.RUnlock()

	// Keep the interface nil when no syncer exists: a typed nil pointer would
	// panic on use instead of failing as "not configured".
	var syncer cmdadapter.CommandSyncer
	if sy := b.syncer(); sy != nil {
		syncer = sy
	}

	var inv *command.Invocation
	switch i.ApplicationCommandData().CommandType {
	case discordgo.MessageApplicationCommand:
		inv = &command.Invocation{Data: &cmdadapter.MessageApplicationCommandContext{
			Session: s, Event: i, Storage: b.storage, Target: i.Message,
			Config: b.cfg, Responder: reply.DefaultResponder, Logger: logger,
			AppLog: b.log,
		}}
	case discordgo.ChatApplicationCommand:
		inv = &command.Invocation{Data: &cmdadapter.SlashInteractionContext{
			Session: s, Event: i, Storage: b.storage,
			Config: b.cfg, Responder: reply.DefaultResponder, Logger: logger,
			AppLog: b.log,
			Syncer: syncer,
		}}
	default:
		return
	}

	b.runGuardedInteraction(s, i, "slash", name, func(cmdCtx context.Context) error {
		return c.Run(cmdCtx, inv)
	})
}

func (b *Bot) onComponentInteraction(s *discordgo.Session, i *discordgo.InteractionCreate) {
	customID := i.MessageComponentData().CustomID
	b.log.Debug().Str("custom_id", customID).Msg("component_interaction")

	matched := findCommandByCustomID(customID)
	if matched == nil {
		b.log.Warn().Str("custom_id", customID).Msg("component_no_handler")
		return
	}

	handler, ok := command.Root(matched).(cmdadapter.ComponentInteractionHandler)
	if !ok {
		b.log.Warn().Str("command", matched.Name()).Msg("component_handler_missing")
		return
	}

	b.mu.RLock()
	logger := b.cmdLogger
	b.mu.RUnlock()

	b.runGuardedInteraction(s, i, "component", matched.Name(), func(cmdCtx context.Context) error {
		_ = cmdCtx
		return handler.Component(&cmdadapter.ComponentInteractionContext{
			Session: s, Event: i, Storage: b.storage,
			Config: b.cfg, Responder: reply.DefaultResponder, Logger: logger,
			AppLog: b.log,
		})
	})
}

func (b *Bot) onModalSubmit(s *discordgo.Session, i *discordgo.InteractionCreate) {
	customID := i.ModalSubmitData().CustomID
	b.log.Debug().Str("custom_id", customID).Msg("modal_submit")

	matched := findCommandByCustomID(customID)
	if matched == nil {
		b.log.Warn().Str("custom_id", customID).Msg("modal_no_handler")
		return
	}

	handler, ok := command.Root(matched).(cmdadapter.ModalSubmitHandler)
	if !ok {
		b.log.Warn().Str("command", matched.Name()).Msg("modal_handler_missing")
		return
	}

	b.mu.RLock()
	logger := b.cmdLogger
	b.mu.RUnlock()

	b.runGuardedInteraction(s, i, "modal", matched.Name(), func(cmdCtx context.Context) error {
		_ = cmdCtx
		return handler.Modal(&cmdadapter.ModalSubmitContext{
			Session: s, Event: i, Storage: b.storage,
			Config: b.cfg, Responder: reply.DefaultResponder, Logger: logger,
			AppLog: b.log,
		})
	})
}

// findCommandByCustomID returns the command whose name prefixes the customID.
func findCommandByCustomID(customID string) command.Command {
	for _, c := range command.DefaultRegistry.GetAll() {
		if matchesComponentID(customID, c.Name()) {
			return c
		}
	}
	return nil
}

// matchesComponentID reports whether a component customID belongs to a command.
// CustomIDs follow the convention "commandName", "commandName:...", or "commandName_...".
func matchesComponentID(customID, commandName string) bool {
	if customID == commandName {
		return true
	}
	if len(customID) > len(commandName) {
		sep := customID[len(commandName)]
		return (sep == ':' || sep == '_') && customID[:len(commandName)] == commandName
	}
	return false
}
