package parser

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	shared "github.com/suenot/socials-auto"
)

const inviteJSON = `{
  "code": "abc123",
  "type": 0,
  "expires_at": null,
  "guild": {
    "id": "123456789",
    "name": "Test Server",
    "icon": "abcicon",
    "description": "A test discord server",
    "features": ["COMMUNITY", "VERIFIED"],
    "nsfw_level": 0,
    "vanity_url_code": "testserver"
  },
  "channel": {
    "id": "987654321",
    "name": "general",
    "type": 0
  },
  "approximate_member_count": 4242,
  "approximate_presence_count": 420
}`

func TestFetchChannel_HappyPath(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/invites/abc123" {
			t.Fatalf("unexpected path: %s", r.URL.Path)
		}
		q := r.URL.Query()
		if q.Get("with_counts") != "true" {
			t.Fatalf("expected with_counts=true, got %v", q.Get("with_counts"))
		}
		auth := r.Header.Get("Authorization")
		if auth != "Bot TEST_TOKEN" {
			t.Fatalf("auth header = %q", auth)
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(inviteJSON))
	}))
	defer srv.Close()

	p := New(Config{BaseURL: srv.URL, Token: "TEST_TOKEN"})
	snap, err := p.FetchChannel(context.Background(), "abc123")
	if err != nil {
		t.Fatal(err)
	}
	if snap.Platform != shared.PlatformDiscord {
		t.Fatalf("platform = %s", snap.Platform)
	}
	if snap.Handle != "abc123" {
		t.Fatalf("handle = %q", snap.Handle)
	}
	if snap.URL != "https://discord.gg/abc123" {
		t.Fatalf("url = %q", snap.URL)
	}
	if snap.Followers != 4242 {
		t.Fatalf("followers (members) = %d, want 4242", snap.Followers)
	}
	if snap.PostsCount != 420 {
		t.Fatalf("posts_count (presence) = %d, want 420", snap.PostsCount)
	}
	if got := snap.Raw["guild_name"]; got != "Test Server" {
		t.Fatalf("guild_name = %v", got)
	}
	if got := snap.Raw["guild_description"]; got != "A test discord server" {
		t.Fatalf("guild_description = %v", got)
	}
}

func TestFetchChannel_NotFound(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNotFound)
		_, _ = w.Write([]byte(`{"message": "Unknown Invite"}`))
	}))
	defer srv.Close()

	p := New(Config{BaseURL: srv.URL, Token: "TEST_TOKEN"})
	_, err := p.FetchChannel(context.Background(), "ghost")
	if !errors.Is(err, shared.ErrNotFound) {
		t.Fatalf("want ErrNotFound, got %v", err)
	}
}

func TestFetchChannel_RateLimited(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Retry-After", "5")
		w.WriteHeader(http.StatusTooManyRequests)
		_, _ = w.Write([]byte(`{"message": "You are being rate limited"}`))
	}))
	defer srv.Close()

	p := New(Config{BaseURL: srv.URL, Token: "TEST_TOKEN"})
	_, err := p.FetchChannel(context.Background(), "abc123")
	if !errors.Is(err, shared.ErrRateLimited) {
		t.Fatalf("want ErrRateLimited, got %v", err)
	}
}

func TestFetchChannel_ExpiredInvite(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusForbidden)
		_, _ = w.Write([]byte(`{"message": "Invite expired"}`))
	}))
	defer srv.Close()

	p := New(Config{BaseURL: srv.URL, Token: "TEST_TOKEN"})
	_, err := p.FetchChannel(context.Background(), "expired")
	if !errors.Is(err, shared.ErrAuth) {
		t.Fatalf("want ErrAuth for expired invite, got %v", err)
	}
}

func TestFetchRecentPosts_NotImplemented(t *testing.T) {
	p := New(Config{Token: "TEST_TOKEN"})
	_, err := p.FetchRecentPosts(context.Background(), "abc123", time.Time{})
	if !errors.Is(err, shared.ErrNotImplemented) {
		t.Fatalf("want ErrNotImplemented, got %v", err)
	}
}

func TestPlatform(t *testing.T) {
	p := New(Config{})
	if p.Platform() != shared.PlatformDiscord {
		t.Fatalf("platform = %s", p.Platform())
	}
}

// --- Handle normalization ---

func TestNormalizeHandle(t *testing.T) {
	cases := []struct {
		in   string
		want string
	}{
		{"abc123", "abc123"},
		{"https://discord.gg/abc123", "abc123"},
		{"http://discord.gg/abc123", "abc123"},
		{"discord.gg/abc123", "abc123"},
		{"discord.com/invite/abc123", "abc123"},
		{"https://discord.com/invite/abc123", "abc123"},
		{"abc123/", "abc123"},
	}
	for _, c := range cases {
		t.Run(fmt.Sprintf("handle=%q", c.in), func(t *testing.T) {
			got := normalizeHandle(c.in)
			if got != c.want {
				t.Fatalf("got %q, want %q", got, c.want)
			}
		})
	}
}

