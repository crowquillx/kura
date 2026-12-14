package anilist_test

import (
	"context"
	"errors"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/crowquillx/kura/internal/anilist"
	"github.com/crowquillx/kura/internal/testfakes"
)

func accountClient(t *testing.T) (*anilist.Client, *testfakes.AniList, *[]time.Duration) {
	t.Helper()
	f := testfakes.NewAniList()
	t.Cleanup(f.Close)
	f.ClientID, f.ClientSecret, f.RedirectURI = "4242", "client-secret-value", "https://kura.example/api/v1/anilist/oauth/callback"
	c := anilist.New(anilist.Config{Endpoint: f.URL, AllowPrivate: true}, memCache{})
	now := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	var slept []time.Duration
	c.HTTP.Now = func() time.Time { return now }
	c.HTTP.Sleep = func(_ context.Context, d time.Duration) error {
		slept = append(slept, d)
		now = now.Add(d)
		return nil
	}
	return c, f, &slept
}

// memCache is an empty cache: the account queries do not use one.
type memCache struct{}

func (memCache) Get(context.Context, int) (anilist.Entry, bool, error) {
	return anilist.Entry{}, false, nil
}
func (memCache) Put(context.Context, anilist.Entry) error { return nil }

func TestOAuthExchange(t *testing.T) {
	c, f, _ := accountClient(t)
	ctx := context.Background()
	o := anilist.OAuth{AuthorizeURL: "https://anilist.example/api/v2/oauth/authorize", TokenURL: f.URL + "/oauth/token", ClientID: f.ClientID, ClientSecret: f.ClientSecret, RedirectURI: f.RedirectURI}

	link, err := o.AuthorizeLink("state-123")
	if err != nil {
		t.Fatal(err)
	}
	u, _ := url.Parse(link)
	q := u.Query()
	if u.Host != "anilist.example" || q.Get("client_id") != "4242" || q.Get("redirect_uri") != f.RedirectURI || q.Get("response_type") != "code" || q.Get("state") != "state-123" ||
		strings.Contains(link, f.ClientSecret) {
		t.Errorf("authorize link: %s", link)
	}
	if _, err := (anilist.OAuth{}).AuthorizeLink("x"); err == nil {
		t.Error("an authorize link without an address")
	}

	f.Codes["good-code"] = "token-abc"
	tok, err := c.Exchange(ctx, o, "good-code")
	if err != nil || tok.AccessToken != "token-abc" || tok.ExpiresAt.Sub(time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)) != 365*24*time.Hour {
		t.Fatalf("exchange: %+v %v", tok, err)
	}
	// A code is good once; the refusal names neither the code nor the
	// secret nor the address.
	_, err = c.Exchange(ctx, o, "good-code")
	if !errors.Is(err, anilist.ErrOAuth) || !strings.Contains(err.Error(), "invalid_request") {
		t.Fatalf("second use of a code: %v", err)
	}
	for _, leak := range []string{"good-code", f.ClientSecret, f.URL, "Check the code"} {
		if strings.Contains(err.Error(), leak) {
			t.Errorf("the error carries %q: %v", leak, err)
		}
	}
	wrong := o
	wrong.ClientSecret = "another"
	f.Codes["c2"] = "t2"
	if _, err := c.Exchange(ctx, wrong, "c2"); !errors.Is(err, anilist.ErrOAuth) {
		t.Errorf("a wrong client secret: %v", err)
	}
	// A client without an endpoint sends nothing.
	off := anilist.New(anilist.Config{}, memCache{})
	before := f.TokenRequests
	if _, err := off.Exchange(ctx, o, "c2"); !errors.Is(err, anilist.ErrDisabled) || f.TokenRequests != before {
		t.Errorf("a disabled client: %v", err)
	}
}

func TestAccountQueries(t *testing.T) {
	c, f, slept := accountClient(t)
	ctx := context.Background()
	f.Accounts["token-abc"] = testfakes.AniListAccount{ID: 77, Name: "viewer"}
	a := testfakes.AniListMedia(20, "Naruto", "NARUTO", [3]int{2002, 10, 3}, "FINISHED")
	b := testfakes.AniListMedia(21, "", "One Piece", [3]int{1999, 10, 20}, "RELEASING")
	f.Lists[77] = []map[string]any{
		testfakes.AniListList("Watching", "CURRENT", false, testfakes.AniListEntry(a, "CURRENT", 12)),
		testfakes.AniListList("Planning", "PLANNING", false, testfakes.AniListEntry(b, "PLANNING", 0)),
		testfakes.AniListList("Favourites", "", true, testfakes.AniListEntry(a, "CURRENT", 12)),
	}

	v, err := c.Viewer(ctx, "token-abc")
	if err != nil || v.ID != 77 || v.Name != "viewer" {
		t.Fatalf("viewer: %+v %v", v, err)
	}
	if _, err := c.Viewer(ctx, "revoked"); !errors.Is(err, anilist.ErrUnauthorized) {
		t.Errorf("a refused token: %v", err)
	}
	if _, err := c.Viewer(ctx, ""); !errors.Is(err, anilist.ErrUnauthorized) || f.Authenticated != 1 {
		t.Errorf("no token: %v", err)
	}

	lists, err := c.Lists(ctx, "token-abc", 77)
	if err != nil || len(lists) != 3 {
		t.Fatalf("lists: %v %v", lists, err)
	}
	if lists[0].Name != "Watching" || lists[0].Status != "CURRENT" || lists[0].Custom || len(lists[0].Entries) != 1 || lists[0].Entries[0].MediaID != 20 ||
		lists[0].Entries[0].Progress != 12 || lists[0].Entries[0].Media.Title.English != "Naruto" || lists[0].Entries[0].Media.IDMal != 1000020 ||
		!lists[2].Custom || lists[1].Entries[0].Media.Status != "RELEASING" || lists[1].Entries[0].Media.StartDate.String() != "1999-10-20" {
		t.Errorf("lists: %+v", lists)
	}
	// Chunks are read until the last, and joined.
	f.ChunkSize = 1
	before := f.Authenticated
	if lists, err = c.Lists(ctx, "token-abc", 77); err != nil || len(lists) != 3 || f.Authenticated-before != 3 {
		t.Errorf("chunked lists: %d lists, %d requests, %v", len(lists), f.Authenticated-before, err)
	}

	// The outbound mutation works against the fake; the application never
	// calls it.
	if err := c.SaveProgress(ctx, "token-abc", 20, 13); err != nil || len(f.Saved) != 1 || f.Saved[0] != [2]int{20, 13} {
		t.Errorf("save progress: %v %v", err, f.Saved)
	}
	if err := c.SaveProgress(ctx, "token-abc", 0, 1); err == nil || len(f.Saved) != 1 {
		t.Error("a progress without a media ID was sent")
	}

	// The account queries share the anonymous ones' limit: the 21st
	// request of a minute waits.
	*slept = nil
	for i := 0; i < anilist.DefaultPerMinute+2; i++ {
		if _, err := c.Viewer(ctx, "token-abc"); err != nil {
			t.Fatal(err)
		}
	}
	var longest time.Duration
	for _, d := range *slept {
		longest = max(longest, d)
	}
	if longest < 20*time.Second {
		t.Errorf("no wait for the per-minute limit: %v", *slept)
	}
}
