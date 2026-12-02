package web

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/ArmaRizki/ArmekBot/internal/discord"
	"github.com/ArmaRizki/ArmekBot/internal/discord/voiceroom"
	"github.com/ArmaRizki/ArmekBot/internal/storage"
	"github.com/bwmarrin/discordgo"
	"github.com/rs/zerolog"
)

const testToken = "secret-token"

type fakeBot struct {
	status   discord.WebStatus
	channels []discord.WebChannel
	synced   []string
}

func (f *fakeBot) Session() *discordgo.Session { return nil }
func (f *fakeBot) Status() discord.WebStatus   { return f.status }
func (f *fakeBot) GuildChannels(string) ([]discord.WebChannel, error) {
	return f.channels, nil
}
func (f *fakeBot) SyncCommands(guildID string) error {
	f.synced = append(f.synced, guildID)
	return nil
}
func (f *fakeBot) VoiceRooms() *voiceroom.Service { return nil }

func newTestServer(t *testing.T) (*Server, *fakeBot, *storage.Storage) {
	t.Helper()
	store, err := storage.NewStorage(t.TempDir(), zerolog.Nop())
	if err != nil {
		t.Fatalf("storage: %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })

	bot := &fakeBot{
		status: discord.WebStatus{
			Ready: true,
			Guilds: []discord.WebGuildStatus{{
				ID: "g1", Name: "Mabar Bang",
				Rooms: []discord.WebRoom{}, RecentLog: []discord.WebCommand{},
			}},
		},
		channels: []discord.WebChannel{
			{ID: "c1", Name: "Buat Room", Type: int(discordgo.ChannelTypeGuildVoice)},
			{ID: "c2", Name: "TEMP VOICE", Type: int(discordgo.ChannelTypeGuildCategory)},
			{ID: "c3", Name: "general", Type: int(discordgo.ChannelTypeGuildText)},
		},
	}
	return New("127.0.0.1:0", testToken, bot, store, []string{"core", "music"}, zerolog.Nop()), bot, store
}

func do(t *testing.T, h http.Handler, method, path, token, body string) *httptest.ResponseRecorder {
	t.Helper()
	var r *http.Request
	if body == "" {
		r = httptest.NewRequest(method, path, nil)
	} else {
		r = httptest.NewRequest(method, path, strings.NewReader(body))
		r.Header.Set("Content-Type", "application/json")
	}
	if token != "" {
		r.Header.Set("Authorization", "Bearer "+token)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, r)
	return rec
}

func TestAuth(t *testing.T) {
	srv, _, _ := newTestServer(t)
	h := srv.handler()

	if rec := do(t, h, http.MethodGet, "/api/status", "", ""); rec.Code != http.StatusUnauthorized {
		t.Fatalf("no token: code %d, want 401", rec.Code)
	}
	if rec := do(t, h, http.MethodGet, "/api/status", "wrong", ""); rec.Code != http.StatusUnauthorized {
		t.Fatalf("wrong token: code %d, want 401", rec.Code)
	}
	if rec := do(t, h, http.MethodGet, "/api/status", testToken, ""); rec.Code != http.StatusOK {
		t.Fatalf("valid token: code %d, want 200", rec.Code)
	}
	if rec := do(t, h, http.MethodGet, "/", "", ""); rec.Code != http.StatusOK {
		t.Fatalf("index: code %d, want 200", rec.Code)
	}
}

func TestStatus(t *testing.T) {
	srv, _, _ := newTestServer(t)
	rec := do(t, srv.handler(), http.MethodGet, "/api/status", testToken, "")

	var got struct {
		Ready         bool  `json:"ready"`
		UptimeSeconds int64 `json:"uptime_seconds"`
		Guilds        []struct {
			ID   string `json:"id"`
			Name string `json:"name"`
		} `json:"guilds"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if !got.Ready || len(got.Guilds) != 1 || got.Guilds[0].Name != "Mabar Bang" {
		t.Fatalf("unexpected status: %+v", got)
	}
	if got.UptimeSeconds < 0 {
		t.Fatalf("uptime_seconds = %d", got.UptimeSeconds)
	}
}

func TestSettingsGet(t *testing.T) {
	srv, _, _ := newTestServer(t)
	rec := do(t, srv.handler(), http.MethodGet, "/api/guilds/g1/settings", testToken, "")
	if rec.Code != http.StatusOK {
		t.Fatalf("code %d: %s", rec.Code, rec.Body)
	}

	var got settingsResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if len(got.Groups) != 2 || len(got.VoiceChannels) != 1 || len(got.Categories) != 1 {
		t.Fatalf("unexpected settings: %+v", got)
	}
	if got.VoiceChannels[0].ID != "c1" || got.Categories[0].ID != "c2" {
		t.Fatalf("channels leaked the wrong types: %+v", got)
	}
}

func TestSettingsPutValidation(t *testing.T) {
	cases := []struct {
		name string
		body string
	}{
		{"unknown group", `{"disabled_groups":["nope"]}`},
		{"core disabled", `{"disabled_groups":["core"]}`},
		{"unknown field", `{"nope":true}`},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			srv, _, store := newTestServer(t)
			rec := do(t, srv.handler(), http.MethodPut, "/api/guilds/g1/settings", testToken, c.body)
			if rec.Code != http.StatusBadRequest {
				t.Fatalf("code %d, want 400: %s", rec.Code, rec.Body)
			}
			if got, _ := store.DisabledGroups("g1"); len(got) != 0 {
				t.Fatalf("rejected request changed storage: %v", got)
			}
		})
	}
}

func TestSettingsPutAppliesGroups(t *testing.T) {
	srv, bot, store := newTestServer(t)
	rec := do(t, srv.handler(), http.MethodPut, "/api/guilds/g1/settings", testToken,
		`{"disabled_groups":["music"]}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("code %d: %s", rec.Code, rec.Body)
	}

	disabled, err := store.DisabledGroups("g1")
	if err != nil {
		t.Fatalf("DisabledGroups: %v", err)
	}
	if len(disabled) != 1 || disabled[0] != "music" {
		t.Fatalf("disabled = %v, want [music]", disabled)
	}
	if !slices.Equal(bot.synced, []string{"g1"}) {
		t.Fatalf("SyncCommands calls = %v, want [g1]", bot.synced)
	}

	// Enabling again writes an empty list and still syncs.
	rec = do(t, srv.handler(), http.MethodPut, "/api/guilds/g1/settings", testToken, `{"disabled_groups":[]}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("second put code %d: %s", rec.Code, rec.Body)
	}
	if disabled, _ := store.DisabledGroups("g1"); len(disabled) != 0 {
		t.Fatalf("disabled after enable = %v", disabled)
	}
}

func TestSettingsPutClearsVoiceMaster(t *testing.T) {
	srv, _, store := newTestServer(t)
	if err := store.SetVoiceMasterSettings("g1", storage.VoiceMasterSettings{
		TriggerChannelID: "c1", CategoryID: "c2",
	}); err != nil {
		t.Fatalf("seed: %v", err)
	}

	rec := do(t, srv.handler(), http.MethodPut, "/api/guilds/g1/settings", testToken,
		`{"disabled_groups":[],"voicemaster":{"trigger":"","category":""}}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("code %d: %s", rec.Code, rec.Body)
	}
	vm, err := store.VoiceMasterSettings("g1")
	if err != nil {
		t.Fatalf("VoiceMasterSettings: %v", err)
	}
	if vm != nil {
		t.Fatalf("voicemaster not cleared: %+v", vm)
	}
}

func TestUnknownGuild(t *testing.T) {
	srv, _, _ := newTestServer(t)
	rec := do(t, srv.handler(), http.MethodGet, "/api/guilds/nope/settings", testToken, "")
	if rec.Code != http.StatusNotFound {
		t.Fatalf("code %d, want 404", rec.Code)
	}
}
