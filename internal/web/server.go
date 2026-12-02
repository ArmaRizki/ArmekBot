// Package web serves the guild settings panel and the read-only status page.
//
// The panel runs inside the bot process: it reads live state directly and
// writes through the same storage/service calls the slash commands use. It is
// off unless WEB_ADDR is set, and every API call needs the WEB_TOKEN bearer.
package web

import (
	"context"
	"crypto/subtle"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/ArmaRizki/ArmekBot/internal/discord"
	"github.com/ArmaRizki/ArmekBot/internal/discord/voiceroom"
	"github.com/ArmaRizki/ArmekBot/internal/storage"
	"github.com/bwmarrin/discordgo"
	"github.com/keshon/buildinfo"
	"github.com/rs/zerolog"
)

//go:embed static/index.html
var indexHTML []byte

// Bot is the slice of the bot the panel needs.
type Bot interface {
	Session() *discordgo.Session
	Status() discord.WebStatus
	GuildChannels(guildID string) ([]discord.WebChannel, error)
	SyncCommands(guildID string) error
	VoiceRooms() *voiceroom.Service
}

// Server is the panel's HTTP server.
type Server struct {
	addr      string
	token     string
	bot       Bot
	store     *storage.Storage
	groups    []string
	log       zerolog.Logger
	startedAt time.Time
}

// New builds a panel server. groups is the list of command groups that may be
// enabled or disabled (the caller passes the command registry's groups).
func New(addr, token string, bot Bot, store *storage.Storage, groups []string, log zerolog.Logger) *Server {
	return &Server{
		addr:      addr,
		token:     token,
		bot:       bot,
		store:     store,
		groups:    groups,
		log:       log,
		startedAt: time.Now(),
	}
}

// Run serves until ctx is cancelled.
func (s *Server) Run(ctx context.Context) {
	srv := &http.Server{
		Addr:              s.addr,
		Handler:           s.handler(),
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       15 * time.Second,
		WriteTimeout:      15 * time.Second,
	}

	shutdownDone := make(chan struct{})
	go func() {
		defer close(shutdownDone)
		<-ctx.Done()
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = srv.Shutdown(shutdownCtx)
	}()

	s.log.Info().Str("addr", s.addr).Msg("web_panel_listening")
	if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
		s.log.Error().Err(err).Msg("web_panel_stopped")
	}
	<-shutdownDone
}

// handler builds the route table. Separate from Run so tests can call it.
func (s *Server) handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /{$}", s.handleIndex)
	mux.Handle("GET /api/status", s.auth(http.HandlerFunc(s.handleStatus)))
	mux.Handle("GET /api/guilds/{guildID}/settings", s.auth(http.HandlerFunc(s.handleGetSettings)))
	mux.Handle("PUT /api/guilds/{guildID}/settings", s.auth(http.HandlerFunc(s.handlePutSettings)))
	return mux
}

// auth requires the bearer token. No cookies are involved, so there is no CSRF
// surface: the browser never sends credentials on its own.
func (s *Server) auth(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		token := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
		if token == "" || subtle.ConstantTimeCompare([]byte(token), []byte(s.token)) != 1 {
			writeError(w, http.StatusUnauthorized, "missing or invalid token")
			return
		}
		next.ServeHTTP(w, r)
	})
}

func (s *Server) handleIndex(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	_, _ = w.Write(indexHTML)
}

type statusResponse struct {
	Version       string `json:"version"`
	Commit        string `json:"commit"`
	UptimeSeconds int64  `json:"uptime_seconds"`
	discord.WebStatus
}

func (s *Server) handleStatus(w http.ResponseWriter, _ *http.Request) {
	info := buildinfo.Get()
	writeJSON(w, http.StatusOK, statusResponse{
		Version:       info.Version,
		Commit:        info.Commit,
		UptimeSeconds: int64(time.Since(s.startedAt).Seconds()),
		WebStatus:     s.bot.Status(),
	})
}

type settingsRequest struct {
	DisabledGroups []string    `json:"disabled_groups"`
	VoiceMaster    *vmSettings `json:"voicemaster"`
}

type vmSettings struct {
	Trigger  string `json:"trigger"`
	Category string `json:"category"`
}

type settingsResponse struct {
	GuildID       string          `json:"guild_id"`
	GuildName     string          `json:"guild_name"`
	Groups        []groupState    `json:"groups"`
	VoiceMaster   *vmSettings     `json:"voicemaster"`
	VoiceChannels []channelOption `json:"voice_channels"`
	Categories    []channelOption `json:"categories"`
}

type groupState struct {
	Name     string `json:"name"`
	Disabled bool   `json:"disabled"`
}

type channelOption struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

func (s *Server) handleGetSettings(w http.ResponseWriter, r *http.Request) {
	resp, err := s.settings(r.PathValue("guildID"))
	if err != nil {
		writeError(w, http.StatusNotFound, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, resp)
}

func (s *Server) handlePutSettings(w http.ResponseWriter, r *http.Request) {
	guildID := r.PathValue("guildID")
	if _, ok := s.guild(guildID); !ok {
		writeError(w, http.StatusNotFound, "unknown guild")
		return
	}

	var req settingsRequest
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body: "+err.Error())
		return
	}

	// VoiceMaster first: Setup validates before writing, so a bad channel leaves
	// the group settings untouched.
	if err := s.applyVoiceMaster(guildID, req.VoiceMaster); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	changed, err := s.applyGroups(guildID, req.DisabledGroups)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if changed {
		if err := s.bot.SyncCommands(guildID); err != nil {
			s.log.Warn().Err(err).Str("guild_id", guildID).Msg("web_panel_command_sync_failed")
		}
	}

	resp, err := s.settings(guildID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, resp)
}

func (s *Server) settings(guildID string) (settingsResponse, error) {
	guild, ok := s.guild(guildID)
	if !ok {
		return settingsResponse{}, errors.New("unknown guild")
	}

	disabled, err := s.store.DisabledGroups(guildID)
	if err != nil {
		return settingsResponse{}, err
	}
	resp := settingsResponse{
		GuildID:       guildID,
		GuildName:     guild.Name,
		Groups:        make([]groupState, 0, len(s.groups)),
		VoiceChannels: []channelOption{},
		Categories:    []channelOption{},
	}
	for _, g := range s.groups {
		resp.Groups = append(resp.Groups, groupState{Name: g, Disabled: slices.Contains(disabled, g)})
	}

	vm, err := s.store.VoiceMasterSettings(guildID)
	if err != nil {
		return settingsResponse{}, err
	}
	if vm != nil {
		resp.VoiceMaster = &vmSettings{Trigger: vm.TriggerChannelID, Category: vm.CategoryID}
	}

	channels, err := s.bot.GuildChannels(guildID)
	if err != nil {
		return settingsResponse{}, err
	}
	for _, ch := range channels {
		switch discordgo.ChannelType(ch.Type) {
		case discordgo.ChannelTypeGuildVoice:
			resp.VoiceChannels = append(resp.VoiceChannels, channelOption{ID: ch.ID, Name: ch.Name})
		case discordgo.ChannelTypeGuildCategory:
			resp.Categories = append(resp.Categories, channelOption{ID: ch.ID, Name: ch.Name})
		}
	}
	sortChannels(resp.VoiceChannels)
	sortChannels(resp.Categories)
	return resp, nil
}

func (s *Server) guild(guildID string) (discord.WebGuildStatus, bool) {
	for _, g := range s.bot.Status().Guilds {
		if g.ID == guildID {
			return g, true
		}
	}
	return discord.WebGuildStatus{}, false
}

// applyGroups mirrors /settings commands enable|disable, including the rule
// that the core group stays on.
func (s *Server) applyGroups(guildID string, disabled []string) (bool, error) {
	allowed := make(map[string]bool, len(s.groups))
	for _, g := range s.groups {
		allowed[g] = true
	}
	want := make(map[string]bool, len(disabled))
	for _, g := range disabled {
		if !allowed[g] {
			return false, fmt.Errorf("unknown command group %q", g)
		}
		if g == "core" {
			return false, errors.New("the core group cannot be disabled")
		}
		want[g] = true
	}

	current, err := s.store.DisabledGroups(guildID)
	if err != nil {
		return false, err
	}
	changed := false
	for _, g := range s.groups {
		switch {
		case want[g] && !slices.Contains(current, g):
			err = s.store.DisableGroup(guildID, g)
		case !want[g] && slices.Contains(current, g):
			err = s.store.EnableGroup(guildID, g)
		default:
			continue
		}
		if err != nil {
			return changed, err
		}
		changed = true
	}
	return changed, nil
}

// applyVoiceMaster stores the trigger/category through the same validated Setup
// the slash command uses; an empty trigger clears the configuration.
func (s *Server) applyVoiceMaster(guildID string, vm *vmSettings) error {
	if vm == nil {
		return nil
	}
	trigger := strings.TrimSpace(vm.Trigger)
	if trigger == "" {
		return s.store.ClearVoiceMasterSettings(guildID)
	}
	rooms := s.bot.VoiceRooms()
	if rooms == nil {
		return errors.New("voice master is not available")
	}
	dg := s.bot.Session()
	if dg == nil {
		return discord.ErrNoSession
	}
	return rooms.Setup(dg, guildID, trigger, strings.TrimSpace(vm.Category))
}

func sortChannels(list []channelOption) {
	sort.Slice(list, func(i, j int) bool { return strings.ToLower(list[i].Name) < strings.ToLower(list[j].Name) })
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func writeError(w http.ResponseWriter, status int, msg string) {
	writeJSON(w, status, map[string]string{"error": msg})
}
