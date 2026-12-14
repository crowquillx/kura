package anilist

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/crowquillx/kura/internal/netguard"
)

// The account part of the client: the OAuth authorization-code grant and
// the queries that need a token. Every request goes through the same
// per-minute gate and the same spacing as the anonymous ones, so a list
// sync and a metadata refresh share one budget.
//
// Written from AniList's published documentation as recalled; it has never
// been run against the live service (see README.md).

// DefaultAuthorizeURL and DefaultTokenURL are AniList's OAuth endpoints.
const (
	DefaultAuthorizeURL = "https://anilist.co/api/v2/oauth/authorize"
	DefaultTokenURL     = "https://anilist.co/api/v2/oauth/token"
)

// ErrUnauthorized reports that AniList refused the token: it was revoked
// or has expired. The account must be connected again.
var ErrUnauthorized = errors.New("anilist: the token was refused")

// ErrOAuth reports that the token endpoint refused the exchange.
var ErrOAuth = errors.New("anilist: the authorization was refused")

// OAuth is the client an operator registered at AniList.
type OAuth struct {
	AuthorizeURL string
	TokenURL     string
	ClientID     string
	ClientSecret string
	RedirectURI  string
}

// AuthorizeLink returns the address the operator's browser is sent to.
func (o OAuth) AuthorizeLink(state string) (string, error) {
	u, err := url.Parse(o.AuthorizeURL)
	if err != nil || u.Host == "" {
		return "", errors.New("anilist: no authorization address is configured")
	}
	q := u.Query()
	q.Set("client_id", o.ClientID)
	q.Set("redirect_uri", o.RedirectURI)
	q.Set("response_type", "code")
	q.Set("state", state)
	u.RawQuery = q.Encode()
	return u.String(), nil
}

// Token is what the token endpoint returned.
type Token struct {
	AccessToken string
	// ExpiresAt is when the token ends; AniList issues tokens for a year
	// and has no refresh grant that Kura uses.
	ExpiresAt time.Time
}

// Exchange trades an authorization code for a token. The code and the
// client secret travel in the request body only; no error holds either.
func (c *Client) Exchange(ctx context.Context, o OAuth, code string) (Token, error) {
	if !c.Enabled() || o.TokenURL == "" {
		return Token{}, ErrDisabled
	}
	if err := c.minuteGate(ctx); err != nil {
		return Token{}, err
	}
	payload, err := json.Marshal(map[string]string{"grant_type": "authorization_code", "client_id": o.ClientID, "client_secret": o.ClientSecret,
		"redirect_uri": o.RedirectURI, "code": code})
	if err != nil {
		return Token{}, err
	}
	res, err := c.HTTP.Do(ctx, func(ctx context.Context) (*http.Request, error) {
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, o.TokenURL, bytes.NewReader(payload))
		if err != nil {
			return nil, errors.New("anilist: the token address is not valid")
		}
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Accept", "application/json")
		return req, nil
	})
	if err != nil {
		return Token{}, fmt.Errorf("anilist: %w", err)
	}
	var reply struct {
		TokenType   string `json:"token_type"`
		ExpiresIn   int64  `json:"expires_in"`
		AccessToken string `json:"access_token"`
		Error       string `json:"error"`
		Hint        string `json:"hint"`
	}
	_ = json.Unmarshal(res.Body, &reply)
	if res.Status != http.StatusOK || reply.AccessToken == "" {
		// The endpoint's own error word is safe to show; its message may
		// echo what was sent and is left out.
		word := reply.Error
		if word == "" || len(word) > 60 || strings.ContainsAny(word, " \n") {
			word = "HTTP " + strconv.Itoa(res.Status)
		}
		return Token{}, fmt.Errorf("%w (%s)", ErrOAuth, word)
	}
	if reply.ExpiresIn <= 0 {
		reply.ExpiresIn = 365 * 24 * 3600
	}
	return Token{AccessToken: reply.AccessToken, ExpiresAt: c.now().Add(time.Duration(reply.ExpiresIn) * time.Second)}, nil
}

// graphql sends one authenticated query.
func (c *Client) graphql(ctx context.Context, token, q string, vars map[string]any, into any) error {
	if !c.Enabled() {
		return ErrDisabled
	}
	if token == "" {
		return ErrUnauthorized
	}
	if err := c.minuteGate(ctx); err != nil {
		return err
	}
	payload, err := json.Marshal(map[string]any{"query": q, "variables": vars})
	if err != nil {
		return err
	}
	res, err := c.HTTP.Do(ctx, func(ctx context.Context) (*http.Request, error) {
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.cfg.Endpoint, bytes.NewReader(payload))
		if err != nil {
			return nil, err
		}
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Accept", "application/json")
		req.Header.Set("Authorization", "Bearer "+token)
		return req, nil
	})
	if err != nil {
		return fmt.Errorf("anilist: %w", err)
	}
	var reply struct {
		Data   json.RawMessage `json:"data"`
		Errors []struct {
			Message string `json:"message"`
			Status  int    `json:"status"`
		} `json:"errors"`
	}
	jerr := json.Unmarshal(res.Body, &reply)
	if res.Status == http.StatusUnauthorized || (len(reply.Errors) > 0 && (reply.Errors[0].Status == http.StatusUnauthorized || strings.Contains(strings.ToLower(reply.Errors[0].Message), "invalid token"))) {
		return ErrUnauthorized
	}
	if res.Status != http.StatusOK {
		return fmt.Errorf("anilist: %w", &netguard.StatusError{Status: res.Status})
	}
	if jerr != nil {
		return fmt.Errorf("anilist: reply is not the expected JSON: %w", jerr)
	}
	if len(reply.Errors) > 0 {
		msg := reply.Errors[0].Message
		if len(msg) > 200 {
			msg = msg[:200]
		}
		return fmt.Errorf("anilist: the API answered with an error: %s", msg)
	}
	if err := json.Unmarshal(reply.Data, into); err != nil {
		return fmt.Errorf("anilist: reply is not the expected JSON: %w", err)
	}
	return nil
}

// Viewer is the account a token belongs to.
type Viewer struct {
	ID   int    `json:"id"`
	Name string `json:"name"`
}

// Viewer asks who the token belongs to.
func (c *Client) Viewer(ctx context.Context, token string) (Viewer, error) {
	var out struct {
		Viewer Viewer `json:"Viewer"`
	}
	if err := c.graphql(ctx, token, `query { Viewer { id name } }`, nil, &out); err != nil {
		return Viewer{}, err
	}
	if out.Viewer.ID <= 0 {
		return Viewer{}, errors.New("anilist: the reply names no account")
	}
	return out.Viewer, nil
}

// The statuses of a list entry.
var Statuses = []string{"CURRENT", "PLANNING", "COMPLETED", "PAUSED", "DROPPED", "REPEATING"}

// ListEntry is one anime on one of the account's lists.
type ListEntry struct {
	MediaID   int    `json:"mediaId"`
	Status    string `json:"status"`
	Progress  int    `json:"progress"`
	UpdatedAt int64  `json:"updatedAt"`
	Media     struct {
		ID    int `json:"id"`
		IDMal int `json:"idMal"`
		Title struct {
			Romaji  string `json:"romaji"`
			English string `json:"english"`
		} `json:"title"`
		Format    string    `json:"format"`
		Status    string    `json:"status"`
		Episodes  int       `json:"episodes"`
		StartDate FuzzyDate `json:"startDate"`
	} `json:"media"`
}

// List is one list of the account: a status list, or a custom list.
type List struct {
	Name    string      `json:"name"`
	Custom  bool        `json:"isCustomList"`
	Status  string      `json:"status"`
	Entries []ListEntry `json:"entries"`
}

const listQuery = `query ($userId: Int, $chunk: Int) {
  MediaListCollection(userId: $userId, type: ANIME, chunk: $chunk, perChunk: 500) {
    hasNextChunk
    lists {
      name isCustomList status
      entries {
        mediaId status progress updatedAt
        media { id idMal title { romaji english } format status episodes startDate { year month day } }
      }
    }
  }
}`

// maxListChunks bounds a list read: 40 chunks of 500 entries.
const maxListChunks = 40

// Lists reads the account's anime lists. An entry on several custom lists
// appears in each. Chunks of one list are joined by name.
func (c *Client) Lists(ctx context.Context, token string, userID int) ([]List, error) {
	var out []List
	index := map[string]int{}
	for chunk := 1; chunk <= maxListChunks; chunk++ {
		var reply struct {
			Collection struct {
				HasNext bool   `json:"hasNextChunk"`
				Lists   []List `json:"lists"`
			} `json:"MediaListCollection"`
		}
		if err := c.graphql(ctx, token, listQuery, map[string]any{"userId": userID, "chunk": chunk}, &reply); err != nil {
			return nil, err
		}
		for _, l := range reply.Collection.Lists {
			key := fmt.Sprintf("%t:%s", l.Custom, l.Name)
			if i, ok := index[key]; ok {
				out[i].Entries = append(out[i].Entries, l.Entries...)
				continue
			}
			index[key] = len(out)
			out = append(out, l)
		}
		if !reply.Collection.HasNext {
			return out, nil
		}
	}
	return out, fmt.Errorf("anilist: the lists have more than %d chunks", maxListChunks)
}

// SaveProgress sets the progress of one anime on the account's list. It
// is the outbound half of the integration; the application does not call
// it while Kura has no watch data to send.
func (c *Client) SaveProgress(ctx context.Context, token string, mediaID, progress int) error {
	if mediaID <= 0 || progress < 0 {
		return errors.New("anilist: a media ID and a progress of 0 or more are needed")
	}
	var out struct {
		Saved struct {
			ID int `json:"id"`
		} `json:"SaveMediaListEntry"`
	}
	return c.graphql(ctx, token, `mutation ($mediaId: Int, $progress: Int) { SaveMediaListEntry(mediaId: $mediaId, progress: $progress) { id progress } }`,
		map[string]any{"mediaId": mediaID, "progress": progress}, &out)
}
