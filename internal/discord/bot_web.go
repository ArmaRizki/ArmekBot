package discord

import (
	"slices"
	"time"

	"github.com/bwmarrin/discordgo"
)

// WebStatus is the read-only snapshot the web panel polls. It is built here
// because the live state (session, players, rooms) lives in this package.
type WebStatus struct {
	Ready     bool             `json:"ready"`
	LatencyMS int64            `json:"latency_ms"`
	Guilds    []WebGuildStatus `json:"guilds"`
}

// WebGuildStatus is one guild's slice of the status snapshot.
type WebGuildStatus struct {
	ID            string       `json:"id"`
	Name          string       `json:"name"`
	VoiceChannel  string       `json:"voice_channel,omitempty"`
	StayConnected bool         `json:"stay_connected"`
	NowPlaying    *WebTrack    `json:"now_playing,omitempty"`
	QueueLength   int          `json:"queue_length"`
	QueueNext     []string     `json:"queue_next,omitempty"`
	Rooms         []WebRoom    `json:"rooms"`
	RecentLog     []WebCommand `json:"recent_commands"`
}

// WebTrack is the currently playing track, without the fields the panel cannot show.
type WebTrack struct {
	Title           string `json:"title"`
	URL             string `json:"url"`
	Artist          string `json:"artist,omitempty"`
	Parser          string `json:"parser,omitempty"`
	DurationSeconds int    `json:"duration_seconds"`
}

// WebRoom is one temporary voice room.
type WebRoom struct {
	ID      string `json:"id"`
	Name    string `json:"name"`
	Members int    `json:"members"`
	Locked  bool   `json:"locked"`
	Hidden  bool   `json:"hidden"`
}

// WebCommand is one entry of the guild's command log.
type WebCommand struct {
	Command     string    `json:"command"`
	Username    string    `json:"username"`
	ChannelName string    `json:"channel_name"`
	At          time.Time `json:"at"`
}

// WebChannel is a guild channel the settings page can pick.
type WebChannel struct {
	ID       string `json:"id"`
	Name     string `json:"name"`
	Type     int    `json:"type"`
	ParentID string `json:"parent_id,omitempty"`
}

// Status builds the panel snapshot. It never creates a player and returns an
// empty guild list before the first session is ready.
func (b *Bot) Status() WebStatus {
	st := WebStatus{Guilds: []WebGuildStatus{}}
	s := b.session()
	if s == nil || s.State == nil {
		return st
	}
	st.Ready = s.DataReady && s.State.User != nil
	st.LatencyMS = s.HeartbeatLatency().Milliseconds()

	botID := ""
	if s.State.User != nil {
		botID = s.State.User.ID
	}

	for _, guildID := range b.guildIDList() {
		g, err := s.State.Guild(guildID)
		if err != nil || g == nil {
			continue
		}
		st.Guilds = append(st.Guilds, b.guildStatus(g, botID))
	}
	return st
}

func (b *Bot) guildStatus(g *discordgo.Guild, botID string) WebGuildStatus {
	gs := WebGuildStatus{
		ID:        g.ID,
		Name:      g.Name,
		Rooms:     []WebRoom{},
		RecentLog: []WebCommand{},
	}

	members := make(map[string]int, len(g.VoiceStates))
	for _, vs := range g.VoiceStates {
		if vs == nil {
			continue
		}
		members[vs.ChannelID]++
		if botID != "" && vs.UserID == botID {
			gs.VoiceChannel = channelDisplayName(g, vs.ChannelID)
		}
	}

	if b.voice != nil {
		gs.StayConnected = b.voice.IsStayConnected(g.ID)
		if ps, ok := b.voice.PlayerState(g.ID); ok {
			if ps.Current != nil {
				gs.NowPlaying = &WebTrack{
					Title:           ps.Current.Title,
					URL:             ps.Current.URL,
					Artist:          ps.Current.Artist,
					Parser:          ps.Current.CurrentParser,
					DurationSeconds: int(ps.Current.Duration.Seconds()),
				}
			}
			gs.QueueLength = len(ps.Queue)
			for i, t := range ps.Queue {
				if i == 5 {
					break
				}
				gs.QueueNext = append(gs.QueueNext, t.Title)
			}
		}
	}

	if b.voicerooms != nil {
		for _, r := range b.voicerooms.Registry().ByGuild(g.ID) {
			gs.Rooms = append(gs.Rooms, WebRoom{
				ID:      r.ChannelID,
				Name:    r.Name,
				Members: members[r.ChannelID],
				Locked:  r.Locked,
				Hidden:  r.Hidden,
			})
		}
	}

	if b.storage != nil {
		entries, err := b.storage.CommandHistory(g.ID)
		if err == nil {
			for i := len(entries) - 1; i >= 0 && len(gs.RecentLog) < 10; i-- {
				e := entries[i]
				gs.RecentLog = append(gs.RecentLog, WebCommand{
					Command:     e.Command,
					Username:    e.Username,
					ChannelName: e.ChannelName,
					At:          e.Datetime,
				})
			}
		}
	}

	return gs
}

func channelDisplayName(g *discordgo.Guild, channelID string) string {
	if channelID == "" {
		return ""
	}
	for _, ch := range g.Channels {
		if ch.ID == channelID {
			return ch.Name
		}
	}
	return channelID
}

// GuildChannels lists the guild's channels for the settings pickers, preferring
// cached state and falling back to the API.
func (b *Bot) GuildChannels(guildID string) ([]WebChannel, error) {
	s := b.session()
	if s == nil {
		return nil, ErrNoSession
	}
	if g, err := s.State.Guild(guildID); err == nil && g != nil && len(g.Channels) > 0 {
		return webChannels(g.Channels), nil
	}
	channels, err := s.GuildChannels(guildID)
	if err != nil {
		return nil, err
	}
	return webChannels(channels), nil
}

func webChannels(channels []*discordgo.Channel) []WebChannel {
	out := make([]WebChannel, 0, len(channels))
	for _, ch := range channels {
		if ch == nil {
			continue
		}
		out = append(out, WebChannel{ID: ch.ID, Name: ch.Name, Type: int(ch.Type), ParentID: ch.ParentID})
	}
	return out
}

// --- guild id tracking (see Bot.guildIDs) ---

func (b *Bot) setGuildIDs(ids []string) {
	b.guildMu.Lock()
	b.guildIDs = slices.Clone(ids)
	b.guildMu.Unlock()
}

func (b *Bot) addGuildID(id string) {
	if id == "" {
		return
	}
	b.guildMu.Lock()
	if !slices.Contains(b.guildIDs, id) {
		b.guildIDs = append(b.guildIDs, id)
	}
	b.guildMu.Unlock()
}

func (b *Bot) removeGuildID(id string) {
	b.guildMu.Lock()
	if i := slices.Index(b.guildIDs, id); i >= 0 {
		b.guildIDs = slices.Delete(b.guildIDs, i, i+1)
	}
	b.guildMu.Unlock()
}

func (b *Bot) guildIDList() []string {
	b.guildMu.RLock()
	defer b.guildMu.RUnlock()
	return slices.Clone(b.guildIDs)
}
