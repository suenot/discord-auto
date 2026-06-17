// Package parser implements the w_popularity Discord adapter.
//
// Strategy: Discord REST API v10 (https://discord.com/developers/docs/reference).
//
//   - GET /invites/<code>?with_counts=true  → approximate_member_count,
//     approximate_presence_count, guild info.
//
// The invite endpoint works for any public invite; the bot token is used for
// authentication to get higher rate limits and guaranteed access.
//
// Anonymous quota: ~5 req/20s per IP.
// Authenticated (Config.Token): 25 req/1s per bot (global bucket).
package parser

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	shared "github.com/suenot/socials-auto"
)

const defaultBaseURL = "https://discord.com/api/v10"
const defaultUserAgent = "w_popularity/1.0 (+https://github.com/suenot/w-popularity)"

// Config controls runtime behaviour.
type Config struct {
	// Token is a Discord bot token in the form "Bot <token>" or just the raw
	// token (the parser will prefix "Bot " automatically if missing).
	Token string

	HTTPClient  *http.Client
	HTTPTimeout time.Duration
	UserAgent   string
	BaseURL     string // overrides https://discord.com/api/v10 (test hook)
}

func New(cfg Config) *DiscordParser {
	if cfg.HTTPTimeout == 0 {
		cfg.HTTPTimeout = 15 * time.Second
	}
	if cfg.HTTPClient == nil {
		cfg.HTTPClient = &http.Client{Timeout: cfg.HTTPTimeout}
	}
	if cfg.UserAgent == "" {
		cfg.UserAgent = defaultUserAgent
	}
	if cfg.BaseURL == "" {
		cfg.BaseURL = defaultBaseURL
	}
	cfg.BaseURL = strings.TrimRight(cfg.BaseURL, "/")
	return &DiscordParser{cfg: cfg}
}

type DiscordParser struct{ cfg Config }

func (p *DiscordParser) Platform() shared.Platform { return shared.PlatformDiscord }

// --- API response shapes ---

type inviteResp struct {
	Code                  string    `json:"code"`
	Type                  int       `json:"type"`
	ExpiresAt             *string   `json:"expires_at"`
	MaxAge                int       `json:"max_age"`
	MaxUses               int       `json:"max_uses"`
	Temporary             bool      `json:"temporary"`
	Unique                bool      `json:"unique"`
	ApproximateMemberCount   int64  `json:"approximate_member_count"`
	ApproximatePresenceCount int64  `json:"approximate_presence_count"`
	Guild *struct {
		ID          string   `json:"id"`
		Name        string   `json:"name"`
		Icon        string   `json:"icon"`
		Splash      string   `json:"splash"`
		Banner      string   `json:"banner"`
		Description string   `json:"description"`
		Features    []string `json:"features"`
		NSFWLevel   int      `json:"nsfw_level"`
		VanityURLCode string `json:"vanity_url_code"`
	} `json:"guild"`
	Channel *struct {
		ID   string `json:"id"`
		Name string `json:"name"`
		Type int    `json:"type"`
	} `json:"channel"`
	Inviter *struct {
		ID            string `json:"id"`
		Username      string `json:"username"`
		GlobalName    string `json:"global_name"`
		Avatar        string `json:"avatar"`
		Discriminator string `json:"discriminator"`
		PublicFlags   int    `json:"public_flags"`
	} `json:"inviter"`
}

// --- FetchChannel ---

// FetchChannel returns one snapshot for a Discord server via its invite code.
// The handle should be the invite code (e.g. "abc123" or the full URL
// "https://discord.gg/abc123").
func (p *DiscordParser) FetchChannel(ctx context.Context, handle string) (shared.ChannelSnapshot, error) {
	code := normalizeHandle(handle)

	var inv inviteResp
	apiURL := fmt.Sprintf("%s/invites/%s?with_counts=true", p.cfg.BaseURL, code)
	if err := p.getJSON(ctx, apiURL, &inv); err != nil {
		return shared.ChannelSnapshot{}, err
	}

	raw := map[string]interface{}{
		"invite_code":       inv.Code,
		"invite_type":       inv.Type,
		"expires_at":        inv.ExpiresAt,
		"max_age":           inv.MaxAge,
		"max_uses":          inv.MaxUses,
		"temporary":         inv.Temporary,
		"unique":            inv.Unique,
	}
	if inv.Guild != nil {
		raw["guild_id"] = inv.Guild.ID
		raw["guild_name"] = inv.Guild.Name
		raw["guild_description"] = inv.Guild.Description
		raw["guild_features"] = inv.Guild.Features
		raw["guild_nsfw_level"] = inv.Guild.NSFWLevel
		raw["guild_vanity_url_code"] = inv.Guild.VanityURLCode
		if inv.Guild.Icon != "" {
			raw["guild_icon_url"] = fmt.Sprintf("https://cdn.discordapp.com/icons/%s/%s.png", inv.Guild.ID, inv.Guild.Icon)
		}
	}
	if inv.Channel != nil {
		raw["channel_name"] = inv.Channel.Name
	}
	if inv.Inviter != nil {
		raw["inviter_username"] = inv.Inviter.Username
	}

	return shared.ChannelSnapshot{
		Platform:   shared.PlatformDiscord,
		Handle:     handle,
		URL:        "https://discord.gg/" + inv.Code,
		FetchedAt:  time.Now().UTC(),
		Followers:  inv.ApproximateMemberCount,
		PostsCount: inv.ApproximatePresenceCount,
		TotalLikes: 0,
		TotalViews: 0,
		Raw:        raw,
	}, nil
}

// --- FetchRecentPosts ---

// Discord does not expose a public "recent posts" stream through the invite
// API, and fetching messages requires guild + channel permissions. Return
// ErrNotImplemented so the scheduler skips the post-fetch step gracefully.
func (p *DiscordParser) FetchRecentPosts(ctx context.Context, handle string, since time.Time) ([]shared.PostSnapshot, error) {
	return nil, shared.ErrNotImplemented
}

// --- helpers ---

func normalizeHandle(h string) string {
	h = strings.TrimSpace(h)
	h = strings.TrimPrefix(h, "https://discord.gg/")
	h = strings.TrimPrefix(h, "http://discord.gg/")
	h = strings.TrimPrefix(h, "discord.gg/")
	h = strings.TrimPrefix(h, "discord.com/invite/")
	h = strings.TrimPrefix(h, "https://discord.com/invite/")
	h = strings.TrimPrefix(h, "http://discord.com/invite/")
	return strings.TrimRight(h, "/")
}

func (p *DiscordParser) authHeader() string {
	tok := strings.TrimSpace(p.cfg.Token)
	if tok == "" {
		return ""
	}
	if !strings.HasPrefix(tok, "Bot ") && !strings.HasPrefix(tok, "Bearer ") {
		return "Bot " + tok
	}
	return tok
}

func (p *DiscordParser) getJSON(ctx context.Context, u string, dst interface{}) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return fmt.Errorf("discord: %w: %v", shared.ErrTransient, err)
	}
	req.Header.Set("User-Agent", p.cfg.UserAgent)
	if h := p.authHeader(); h != "" {
		req.Header.Set("Authorization", h)
	}

	resp, err := p.cfg.HTTPClient.Do(req)
	if err != nil {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return fmt.Errorf("discord: %w", ctxErr)
		}
		return fmt.Errorf("discord: %w: %v", shared.ErrTransient, err)
	}
	defer resp.Body.Close()

	switch {
	case resp.StatusCode == http.StatusNotFound:
		return fmt.Errorf("discord: %w (invite not found, http %d)", shared.ErrNotFound, resp.StatusCode)
	case resp.StatusCode == http.StatusForbidden:
		return fmt.Errorf("discord: %w (http 403 — invite may be expired or bot lacks permission)", shared.ErrAuth)
	case resp.StatusCode == http.StatusTooManyRequests:
		return fmt.Errorf("discord: %w (http 429)", shared.ErrRateLimited)
	case resp.StatusCode == http.StatusUnauthorized:
		return fmt.Errorf("discord: %w (http 401 — invalid bot token)", shared.ErrAuth)
	case resp.StatusCode >= 500:
		return fmt.Errorf("discord: %w: http %d", shared.ErrTransient, resp.StatusCode)
	case resp.StatusCode >= 400:
		return fmt.Errorf("discord: %w: http %d", shared.ErrTransient, resp.StatusCode)
	}

	body, err := io.ReadAll(io.LimitReader(resp.Body, 8*1024*1024))
	if err != nil {
		return fmt.Errorf("discord: %w: %v", shared.ErrTransient, err)
	}
	if err := json.Unmarshal(body, dst); err != nil {
		return fmt.Errorf("discord: %w: invalid JSON: %v", shared.ErrTransient, err)
	}
	return nil
}

// Compile-time interface assertion.
var _ shared.Parser = (*DiscordParser)(nil)
var _ = errors.Is
