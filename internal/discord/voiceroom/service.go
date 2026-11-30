// Package voiceroom implements VoiceMaster-style temporary voice channels: a
// user joining the configured trigger channel gets a private room that is
// deleted again once it empties.
package voiceroom

import (
	"fmt"
	"strconv"
	"strings"
	"sync"

	"github.com/ArmaRizki/ArmekBot/internal/config"
	"github.com/ArmaRizki/ArmekBot/internal/discord/perm"
	"github.com/ArmaRizki/ArmekBot/internal/storage"
	"github.com/bwmarrin/discordgo"
	"github.com/rs/zerolog"
)

const panelColor = 0x5865F2

// Service creates and manages temporary rooms for every guild.
type Service struct {
	cfg   *config.Config
	store *storage.Storage
	log   zerolog.Logger
	rooms *Registry

	// mu serialises room creation and deletion so two voice events for the same
	// user cannot create two rooms.
	mu sync.Mutex

	sweepOnce sync.Once
}

// NewService returns a Service backed by the guild settings in store.
func NewService(cfg *config.Config, store *storage.Storage, log zerolog.Logger) *Service {
	return &Service{
		cfg:   cfg,
		store: store,
		log:   log,
		rooms: NewRegistry(),
	}
}

// Registry exposes the in-memory room table (used by tests).
func (s *Service) Registry() *Registry { return s.rooms }

// Setup validates the trigger and category channels and stores them for the guild.
func (s *Service) Setup(dg *discordgo.Session, guildID, triggerID, categoryID string) error {
	if guildID == "" || triggerID == "" {
		return fmt.Errorf("a trigger voice channel is required")
	}
	trigger, err := dg.Channel(triggerID)
	if err != nil {
		return fmt.Errorf("look up trigger channel: %w", err)
	}
	if trigger.Type != discordgo.ChannelTypeGuildVoice {
		return fmt.Errorf("the trigger must be a voice channel")
	}
	if categoryID != "" {
		category, err := dg.Channel(categoryID)
		if err != nil {
			return fmt.Errorf("look up category: %w", err)
		}
		if category.Type != discordgo.ChannelTypeGuildCategory {
			return fmt.Errorf("the parent must be a category channel")
		}
	}
	return s.store.SetVoiceMasterSettings(guildID, storage.VoiceMasterSettings{
		TriggerChannelID: triggerID,
		CategoryID:       categoryID,
	})
}

// OnVoiceStateUpdate creates a room when someone joins the trigger channel and
// deletes a room once its last member leaves.
func (s *Service) OnVoiceStateUpdate(dg *discordgo.Session, e *discordgo.VoiceStateUpdate) {
	if e == nil || e.VoiceState == nil || e.GuildID == "" || e.UserID == "" {
		return
	}
	if e.Member != nil && e.Member.User != nil && e.Member.User.Bot {
		return
	}

	settings, err := s.store.VoiceMasterSettings(e.GuildID)
	if err != nil {
		s.log.Error().Err(err).Str("guild_id", e.GuildID).Msg("voicemaster_settings_failed")
		return
	}
	if settings == nil {
		return
	}

	if e.ChannelID == settings.TriggerChannelID {
		s.createRoom(dg, e, settings)
		return
	}
	if e.BeforeUpdate != nil && e.BeforeUpdate.ChannelID != "" {
		s.deleteIfEmpty(dg, e.GuildID, e.BeforeUpdate.ChannelID)
	}
}

// OnChannelDelete drops a room whose channel was deleted by hand.
func (s *Service) OnChannelDelete(_ *discordgo.Session, e *discordgo.ChannelDelete) {
	if e == nil || e.Channel == nil {
		return
	}
	s.rooms.Remove(e.ID)
}

// SweepOrphans deletes leftover rooms from a previous process. It runs once per
// process: on a reconnect the voice state may be incomplete, and deleting a room
// that still has members would be worse than leaving one behind.
func (s *Service) SweepOrphans(dg *discordgo.Session, guildIDs []string) {
	s.sweepOnce.Do(func() {
		for _, guildID := range guildIDs {
			s.sweepGuild(dg, guildID)
		}
	})
}

func (s *Service) sweepGuild(dg *discordgo.Session, guildID string) {
	settings, err := s.store.VoiceMasterSettings(guildID)
	if err != nil || settings == nil || settings.CategoryID == "" {
		return
	}
	channels, err := dg.GuildChannels(guildID)
	if err != nil {
		s.log.Warn().Err(err).Str("guild_id", guildID).Msg("voicemaster_sweep_channels_failed")
		return
	}
	for _, ch := range channels {
		if ch.Type != discordgo.ChannelTypeGuildVoice || ch.ParentID != settings.CategoryID {
			continue
		}
		if !ownedRoom(ch, guildID, settings.TriggerChannelID) || !channelEmpty(dg, guildID, ch.ID) {
			continue
		}
		s.rooms.Remove(ch.ID)
		if _, err := dg.ChannelDelete(ch.ID); err != nil {
			s.log.Warn().Err(err).Str("channel_id", ch.ID).Msg("voicemaster_sweep_delete_failed")
		}
	}
}

func (s *Service) createRoom(dg *discordgo.Session, e *discordgo.VoiceStateUpdate, settings *storage.VoiceMasterSettings) {
	ch := s.createChannel(dg, e, settings)
	if ch == nil {
		return
	}

	// The panel is sent outside the lock: it is a REST round-trip and nothing
	// else depends on it.
	room, _ := s.rooms.Get(ch.ID)
	msg, err := dg.ChannelMessageSendComplex(ch.ID, &discordgo.MessageSend{
		Embeds:     []*discordgo.MessageEmbed{panelEmbed(room)},
		Components: panelComponents(room),
	})
	if err != nil {
		s.log.Warn().Err(err).Str("channel_id", ch.ID).Msg("voicemaster_panel_failed")
		return
	}
	s.rooms.Update(ch.ID, func(r *Room) { r.PanelMessageID = msg.ID })
}

// createChannel creates the room and moves its owner in. It returns nil when no
// room was created.
func (s *Service) createChannel(dg *discordgo.Session, e *discordgo.VoiceStateUpdate, settings *storage.VoiceMasterSettings) *discordgo.Channel {
	s.mu.Lock()
	defer s.mu.Unlock()

	// Someone who already owns a room is moved back into it instead of getting a
	// second one. If the channel no longer exists (deleted while the bot was
	// offline) the stale entry is dropped and a fresh room is created below.
	if room, ok := s.roomByOwner(e.GuildID, e.UserID); ok {
		if _, err := dg.Channel(room.ChannelID); err != nil {
			s.rooms.Remove(room.ChannelID)
		} else {
			if err := dg.GuildMemberMove(e.GuildID, e.UserID, &room.ChannelID); err != nil {
				s.log.Warn().Err(err).Str("channel_id", room.ChannelID).Msg("voicemaster_rejoin_failed")
			}
			return nil
		}
	}

	// A queued event may arrive after the user was already moved.
	if vs, err := dg.State.VoiceState(e.GuildID, e.UserID); err != nil || vs == nil || vs.ChannelID != settings.TriggerChannelID {
		return nil
	}

	botID := ""
	if dg.State.User != nil {
		botID = dg.State.User.ID
	}

	name := truncate(displayName(e.Member, e.UserID), 100)
	ch, err := dg.GuildChannelCreateComplex(e.GuildID, discordgo.GuildChannelCreateData{
		Name:                 name,
		Type:                 discordgo.ChannelTypeGuildVoice,
		ParentID:             settings.CategoryID,
		PermissionOverwrites: s.overwrites(e.GuildID, e.UserID, botID, false, false),
	})
	if err != nil {
		s.log.Error().Err(err).Str("guild_id", e.GuildID).Msg("voicemaster_create_failed")
		return nil
	}

	s.rooms.Add(Room{
		ChannelID: ch.ID,
		GuildID:   e.GuildID,
		OwnerID:   e.UserID,
		Name:      ch.Name,
	})

	if err := dg.GuildMemberMove(e.GuildID, e.UserID, &ch.ID); err != nil {
		s.log.Error().Err(err).Str("channel_id", ch.ID).Msg("voicemaster_move_failed")
		s.rooms.Remove(ch.ID)
		if _, delErr := dg.ChannelDelete(ch.ID); delErr != nil {
			s.log.Warn().Err(delErr).Str("channel_id", ch.ID).Msg("voicemaster_cleanup_failed")
		}
		return nil
	}
	return ch
}

func (s *Service) deleteIfEmpty(dg *discordgo.Session, guildID, channelID string) {
	if _, ok := s.rooms.Get(channelID); !ok {
		return
	}
	s.deleteRoom(dg, guildID, channelID, true)
}

// deleteRoom drops the registry entry and the channel. requireEmpty re-checks
// that nobody joined after the leave event that triggered the cleanup.
func (s *Service) deleteRoom(dg *discordgo.Session, guildID, channelID string, requireEmpty bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if requireEmpty && !channelEmpty(dg, guildID, channelID) {
		return
	}
	s.rooms.Remove(channelID)
	if _, err := dg.ChannelDelete(channelID); err != nil {
		s.log.Warn().Err(err).Str("channel_id", channelID).Msg("voicemaster_delete_failed")
	}
}

func (s *Service) roomByOwner(guildID, userID string) (Room, bool) {
	for _, room := range s.rooms.ByGuild(guildID) {
		if room.OwnerID == userID {
			return room, true
		}
	}
	return Room{}, false
}

// HandleComponent runs a panel button.
func (s *Service) HandleComponent(dg *discordgo.Session, i *discordgo.InteractionCreate) error {
	room, ok := s.rooms.Get(i.ChannelID)
	if !ok {
		return respondEphemeral(dg, i, "This is not a temporary room.")
	}
	if !s.canManage(dg, i, room) {
		return respondEphemeral(dg, i, "Only the room owner can use these controls.")
	}

	switch strings.TrimPrefix(i.MessageComponentData().CustomID, "voicemaster:") {
	case "lock":
		return s.setLocked(dg, i, room, !room.Locked)
	case "hide":
		return s.setHidden(dg, i, room, !room.Hidden)
	case "rename":
		return s.openModal(dg, i, room, "rename", "Rename room", "Room name", room.Name, 100)
	case "limit":
		return s.openModal(dg, i, room, "limit", "User limit", "Maximum members (0 for no limit)", strconv.Itoa(room.UserLimit), 2)
	case "delete":
		if err := respondEphemeral(dg, i, "Deleting this room…"); err != nil {
			return err
		}
		// Explicit delete removes the room even while the owner is still inside.
		s.deleteRoom(dg, room.GuildID, room.ChannelID, false)
		return nil
	default:
		return respondEphemeral(dg, i, "Unknown room action.")
	}
}

// HandleModal applies a rename or user-limit submission.
func (s *Service) HandleModal(dg *discordgo.Session, i *discordgo.InteractionCreate) error {
	room, ok := s.rooms.Get(i.ChannelID)
	if !ok {
		return respondEphemeral(dg, i, "This is not a temporary room.")
	}
	if !s.canManage(dg, i, room) {
		return respondEphemeral(dg, i, "Only the room owner can use these controls.")
	}

	action := strings.TrimPrefix(i.ModalSubmitData().CustomID, "voicemaster:")
	switch action {
	case "rename":
		name := strings.TrimSpace(modalValue(i, "rename"))
		if name == "" {
			return respondEphemeral(dg, i, "The name cannot be empty.")
		}
		full := truncate(name, 100)
		if _, err := dg.ChannelEditComplex(room.ChannelID, &discordgo.ChannelEdit{Name: full}); err != nil {
			return respondEphemeral(dg, i, "Could not rename the room: "+err.Error())
		}
		room.Name = full
		s.rooms.Update(room.ChannelID, func(r *Room) { r.Name = full })
		return respondEphemeral(dg, i, "Room renamed.")
	case "limit":
		limit, err := strconv.Atoi(strings.TrimSpace(modalValue(i, "limit")))
		if err != nil || limit < 0 || limit > 99 {
			return respondEphemeral(dg, i, "Enter a number between 0 and 99.")
		}
		if err := setUserLimit(dg, room.ChannelID, limit); err != nil {
			return respondEphemeral(dg, i, "Could not set the limit: "+err.Error())
		}
		room.UserLimit = limit
		s.rooms.Update(room.ChannelID, func(r *Room) { r.UserLimit = limit })
		s.editPanel(dg, room)
		return respondEphemeral(dg, i, "User limit updated.")
	default:
		return respondEphemeral(dg, i, "Unknown room action.")
	}
}

func (s *Service) setLocked(dg *discordgo.Session, i *discordgo.InteractionCreate, room Room, locked bool) error {
	room.Locked = locked
	if err := s.applyOverwrites(dg, room); err != nil {
		return respondEphemeral(dg, i, "Could not update the room: "+err.Error())
	}
	s.rooms.Update(room.ChannelID, func(r *Room) { r.Locked = locked })
	return s.updatePanel(dg, i, room)
}

func (s *Service) setHidden(dg *discordgo.Session, i *discordgo.InteractionCreate, room Room, hidden bool) error {
	room.Hidden = hidden
	if err := s.applyOverwrites(dg, room); err != nil {
		return respondEphemeral(dg, i, "Could not update the room: "+err.Error())
	}
	s.rooms.Update(room.ChannelID, func(r *Room) { r.Hidden = hidden })
	return s.updatePanel(dg, i, room)
}

func (s *Service) applyOverwrites(dg *discordgo.Session, room Room) error {
	botID := ""
	if dg.State.User != nil {
		botID = dg.State.User.ID
	}
	_, err := dg.ChannelEditComplex(room.ChannelID, &discordgo.ChannelEdit{
		PermissionOverwrites: s.overwrites(room.GuildID, room.OwnerID, botID, room.Locked, room.Hidden),
	})
	return err
}

func (s *Service) openModal(dg *discordgo.Session, i *discordgo.InteractionCreate, room Room, action, title, label, value string, maxLength int) error {
	return dg.InteractionRespond(i.Interaction, &discordgo.InteractionResponse{
		Type: discordgo.InteractionResponseModal,
		Data: &discordgo.InteractionResponseData{
			CustomID: "voicemaster:" + action,
			Title:    title,
			Components: []discordgo.MessageComponent{
				discordgo.ActionsRow{Components: []discordgo.MessageComponent{
					discordgo.TextInput{
						CustomID:  action,
						Label:     label,
						Style:     discordgo.TextInputShort,
						Value:     value,
						Required:  true,
						MaxLength: maxLength,
					},
				}},
			},
		},
	})
}

func (s *Service) updatePanel(dg *discordgo.Session, i *discordgo.InteractionCreate, room Room) error {
	return dg.InteractionRespond(i.Interaction, &discordgo.InteractionResponse{
		Type: discordgo.InteractionResponseUpdateMessage,
		Data: &discordgo.InteractionResponseData{
			Embeds:     []*discordgo.MessageEmbed{panelEmbed(room)},
			Components: panelComponents(room),
		},
	})
}

// editPanel refreshes the panel after a modal, where no message is attached to
// the interaction, so it has to be edited by ID.
func (s *Service) editPanel(dg *discordgo.Session, room Room) {
	if room.PanelMessageID == "" {
		return
	}
	embeds := []*discordgo.MessageEmbed{panelEmbed(room)}
	components := panelComponents(room)
	if _, err := dg.ChannelMessageEditComplex(&discordgo.MessageEdit{
		ID:         room.PanelMessageID,
		Channel:    room.ChannelID,
		Embeds:     &embeds,
		Components: &components,
	}); err != nil {
		s.log.Warn().Err(err).Str("channel_id", room.ChannelID).Msg("voicemaster_panel_edit_failed")
	}
}

func (s *Service) canManage(dg *discordgo.Session, i *discordgo.InteractionCreate, room Room) bool {
	if i.Member == nil {
		return false
	}
	if i.Member.User != nil && i.Member.User.ID == room.OwnerID {
		return true
	}
	return perm.IsAdministrator(dg, i.Member, s.cfg)
}

func (s *Service) overwrites(guildID, ownerID, botID string, locked, hidden bool) []*discordgo.PermissionOverwrite {
	everyone := &discordgo.PermissionOverwrite{
		ID:    guildID,
		Type:  discordgo.PermissionOverwriteTypeRole,
		Allow: discordgo.PermissionViewChannel | discordgo.PermissionVoiceConnect,
	}
	if locked {
		everyone.Allow &^= discordgo.PermissionVoiceConnect
		everyone.Deny |= discordgo.PermissionVoiceConnect
	}
	if hidden {
		everyone.Allow &^= discordgo.PermissionViewChannel
		everyone.Deny |= discordgo.PermissionViewChannel
	}

	manager := int64(discordgo.PermissionViewChannel |
		discordgo.PermissionVoiceConnect |
		discordgo.PermissionVoiceSpeak |
		discordgo.PermissionManageChannels |
		discordgo.PermissionVoiceMoveMembers)

	// The bot posts and edits the panel in the room's text chat, so it needs the
	// message permissions even when the category denies them to @everyone.
	botPerms := manager |
		discordgo.PermissionSendMessages |
		discordgo.PermissionEmbedLinks |
		discordgo.PermissionReadMessageHistory

	out := []*discordgo.PermissionOverwrite{everyone}
	if ownerID != "" {
		out = append(out, &discordgo.PermissionOverwrite{
			ID: ownerID, Type: discordgo.PermissionOverwriteTypeMember, Allow: manager,
		})
	}
	if botID != "" {
		out = append(out, &discordgo.PermissionOverwrite{
			ID: botID, Type: discordgo.PermissionOverwriteTypeMember, Allow: botPerms,
		})
	}
	return out
}

func panelEmbed(room Room) *discordgo.MessageEmbed {
	locked := "No"
	if room.Locked {
		locked = "Yes"
	}
	hidden := "No"
	if room.Hidden {
		hidden = "Yes"
	}
	limit := "Unlimited"
	if room.UserLimit > 0 {
		limit = strconv.Itoa(room.UserLimit)
	}
	return &discordgo.MessageEmbed{
		Title:       "Your voice room",
		Description: "Use the buttons below to manage this room. It is deleted when everyone leaves.",
		Color:       panelColor,
		Fields: []*discordgo.MessageEmbedField{
			{Name: "Owner", Value: "<@" + room.OwnerID + ">", Inline: true},
			{Name: "Locked", Value: locked, Inline: true},
			{Name: "Hidden", Value: hidden, Inline: true},
			{Name: "User limit", Value: limit, Inline: true},
		},
	}
}

func panelComponents(room Room) []discordgo.MessageComponent {
	lockLabel, hideLabel := "🔒 Lock", "🙈 Hide"
	if room.Locked {
		lockLabel = "🔓 Unlock"
	}
	if room.Hidden {
		hideLabel = "👁 Show"
	}
	return []discordgo.MessageComponent{
		discordgo.ActionsRow{Components: []discordgo.MessageComponent{
			discordgo.Button{Label: lockLabel, Style: discordgo.SecondaryButton, CustomID: "voicemaster:lock"},
			discordgo.Button{Label: hideLabel, Style: discordgo.SecondaryButton, CustomID: "voicemaster:hide"},
			discordgo.Button{Label: "✏️ Rename", Style: discordgo.SecondaryButton, CustomID: "voicemaster:rename"},
			discordgo.Button{Label: "👥 Limit", Style: discordgo.SecondaryButton, CustomID: "voicemaster:limit"},
			discordgo.Button{Label: "🗑 Delete", Style: discordgo.DangerButton, CustomID: "voicemaster:delete"},
		}},
	}
}

// setUserLimit edits the limit, or clears it with a raw PATCH because
// ChannelEdit.UserLimit is omitempty and 0 would be dropped from the payload.
func setUserLimit(dg *discordgo.Session, channelID string, limit int) error {
	if limit > 0 {
		_, err := dg.ChannelEditComplex(channelID, &discordgo.ChannelEdit{UserLimit: limit})
		return err
	}
	_, err := dg.RequestWithBucketID("PATCH", discordgo.EndpointChannel(channelID),
		struct {
			UserLimit int `json:"user_limit"`
		}{0}, discordgo.EndpointChannel(channelID))
	return err
}

func channelEmpty(dg *discordgo.Session, guildID, channelID string) bool {
	guild, err := dg.State.Guild(guildID)
	if err != nil || guild == nil {
		return false
	}
	for _, vs := range guild.VoiceStates {
		if vs != nil && vs.ChannelID == channelID {
			return false
		}
	}
	return true
}

func modalValue(i *discordgo.InteractionCreate, customID string) string {
	for _, row := range i.ModalSubmitData().Components {
		var components []discordgo.MessageComponent
		switch r := row.(type) {
		case *discordgo.ActionsRow:
			components = r.Components
		case discordgo.ActionsRow:
			components = r.Components
		}
		for _, c := range components {
			switch ti := c.(type) {
			case *discordgo.TextInput:
				if ti.CustomID == customID {
					return ti.Value
				}
			case discordgo.TextInput:
				if ti.CustomID == customID {
					return ti.Value
				}
			}
		}
	}
	return ""
}

// ownedRoom reports whether ch is a room this service created. Rooms are not
// persisted, so the sweep recognises them by the @everyone overwrite that
// createRoom always adds; channels made by hand inherit the category instead.
func ownedRoom(ch *discordgo.Channel, guildID, triggerID string) bool {
	if ch == nil || ch.ID == triggerID {
		return false
	}
	for _, ow := range ch.PermissionOverwrites {
		if ow != nil && ow.ID == guildID && ow.Type == discordgo.PermissionOverwriteTypeRole {
			return true
		}
	}
	return false
}

func displayName(member *discordgo.Member, userID string) string {
	if member != nil {
		if name := member.DisplayName(); name != "" {
			return name
		}
		if member.User != nil && member.User.Username != "" {
			return member.User.Username
		}
	}
	if userID != "" {
		return userID
	}
	return "voice room"
}

func truncate(s string, max int) string {
	r := []rune(s)
	if len(r) <= max {
		return s
	}
	return string(r[:max])
}

func respondEphemeral(dg *discordgo.Session, i *discordgo.InteractionCreate, msg string) error {
	err := dg.InteractionRespond(i.Interaction, &discordgo.InteractionResponse{
		Type: discordgo.InteractionResponseChannelMessageWithSource,
		Data: &discordgo.InteractionResponseData{
			Content: msg,
			Flags:   discordgo.MessageFlagsEphemeral,
		},
	})
	if err == nil {
		return nil
	}
	if _, ferr := dg.FollowupMessageCreate(i.Interaction, true, &discordgo.WebhookParams{
		Content: msg,
		Flags:   discordgo.MessageFlagsEphemeral,
	}); ferr != nil {
		return err
	}
	return nil
}
