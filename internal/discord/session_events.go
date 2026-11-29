package discord

import (
	"github.com/ArmaRizki/ArmekBot/internal/discord/watchdog"
	"github.com/bwmarrin/discordgo"
)

func (b *Bot) wireSessionHandlers(dg *discordgo.Session, tracker *watchdog.Tracker) {
	b.configureIntents(dg)
	dg.AddHandler(func(s *discordgo.Session, e *discordgo.Event) {
		_ = s
		_ = e
		tracker.MarkWSNow()
	})
	dg.AddHandler(func(s *discordgo.Session, r *discordgo.Ready) {
		tracker.MarkReadyNow()
		b.onReady(s, r)
	})
	// A resumed session emits Resumed, never Ready, so without this handler the
	// bot would stay outside voice after any gateway reconnect.
	dg.AddHandler(func(s *discordgo.Session, r *discordgo.Resumed) {
		_ = s
		_ = r
		if b.voice != nil {
			b.voice.RejoinStayConnectedTargets()
		}
	})
	dg.AddHandler(func(s *discordgo.Session, e *discordgo.VoiceStateUpdate) {
		if b.voicerooms != nil {
			b.voicerooms.OnVoiceStateUpdate(s, e)
		}
	})
	dg.AddHandler(func(s *discordgo.Session, e *discordgo.ChannelDelete) {
		if b.voicerooms != nil {
			b.voicerooms.OnChannelDelete(s, e)
		}
	})
	dg.AddHandler(b.onGuildCreate)
	dg.AddHandler(b.onGuildDelete)
	dg.AddHandler(b.onInteractionCreate)
}
