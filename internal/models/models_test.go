package models

import (
	"encoding/json"
	"testing"
)

// --- NewCommentReactionsResponse ---

// TestNewCommentReactionsResponse_EmptySlicesNotNil matters for wire
// compatibility: an un-initialized (nil) slice marshals to JSON `null`,
// while Java's equivalent always emits `[]` for "no reactions yet". A caller
// (my-app) that does `.map()` over `likes`/`dislikes` would break on `null`.
func TestNewCommentReactionsResponse_EmptySlicesNotNil(t *testing.T) {
	r := NewCommentReactionsResponse()

	if r.Likes == nil {
		t.Error("Likes = nil, want non-nil empty slice")
	}
	if r.Dislikes == nil {
		t.Error("Dislikes = nil, want non-nil empty slice")
	}
	if len(r.Likes) != 0 || len(r.Dislikes) != 0 {
		t.Errorf("expected both slices empty, got Likes=%v Dislikes=%v", r.Likes, r.Dislikes)
	}
}

func TestNewCommentReactionsResponse_MarshalsToEmptyArraysNotNull(t *testing.T) {
	b, err := json.Marshal(NewCommentReactionsResponse())
	if err != nil {
		t.Fatalf("json.Marshal() error = %v", err)
	}

	got := string(b)
	want := `{"likes":[],"dislikes":[]}`
	if got != want {
		t.Errorf("json = %s, want %s (must be empty arrays, not null)", got, want)
	}
}

// --- JSON tag contract: these mirror exact Jackson property names other
// services/frontends already depend on. A typo here would silently break
// wire compatibility without failing to compile.

func TestActorLatestSeries_TypeFieldSerializesAllCaps(t *testing.T) {
	// Java's `private String TYPE` survives java.beans.Introspector's
	// decapitalize() untouched (it only lowercases a leading capital when the
	// *second* character isn't also uppercase), so Jackson emits "TYPE", not
	// "type" or "Type".
	v := ActorLatestSeries{Type: "SERIES"}
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatalf("json.Marshal() error = %v", err)
	}

	var raw map[string]any
	if err := json.Unmarshal(b, &raw); err != nil {
		t.Fatalf("json.Unmarshal() error = %v", err)
	}
	if _, ok := raw["TYPE"]; !ok {
		t.Errorf("json = %s, want a \"TYPE\" key", b)
	}
	if _, ok := raw["type"]; ok {
		t.Errorf("json = %s, want no lowercase \"type\" key", b)
	}
}

func TestSeries_BackgroundImgURLUsesUnderscoreTag(t *testing.T) {
	bg := "https://example.com/bg.jpg"
	s := Series{BackgroundImgURL: &bg}
	b, err := json.Marshal(s)
	if err != nil {
		t.Fatalf("json.Marshal() error = %v", err)
	}

	var raw map[string]any
	if err := json.Unmarshal(b, &raw); err != nil {
		t.Fatalf("json.Unmarshal() error = %v", err)
	}
	if got, ok := raw["backgroundImg_URL"]; !ok || got != bg {
		t.Errorf("json = %s, want a \"backgroundImg_URL\" key with value %q", b, bg)
	}
}

func TestCommentReaction_CommentIDOmittedFromJSON(t *testing.T) {
	// json:"-" on CommentID -- it's an internal grouping key
	// (GetReactionsForComments), never meant to reach the client per-reaction.
	c := CommentReaction{Username: "alice"}
	b, err := json.Marshal(c)
	if err != nil {
		t.Fatalf("json.Marshal() error = %v", err)
	}

	var raw map[string]any
	if err := json.Unmarshal(b, &raw); err != nil {
		t.Fatalf("json.Unmarshal() error = %v", err)
	}
	if _, ok := raw["commentId"]; ok {
		t.Errorf("json = %s, want no commentId key", b)
	}
	if _, ok := raw["CommentID"]; ok {
		t.Errorf("json = %s, want no CommentID key", b)
	}
}

// TestEpisode_VideoURLsRoundTrips checks the plural VideoURLs slice (episode
// mirrors are stored per-episode, unlike movies-svc's single VideoURL) marshals
// as a plain JSON array under its own key, independent of the singular
// VideoURL field.
func TestEpisode_VideoURLsRoundTrips(t *testing.T) {
	e := Episode{VideoURL: "https://vidsrc.icu/embed/tv/1399/1/1", VideoURLs: []string{"a", "b"}}
	b, err := json.Marshal(e)
	if err != nil {
		t.Fatalf("json.Marshal() error = %v", err)
	}

	var raw map[string]any
	if err := json.Unmarshal(b, &raw); err != nil {
		t.Fatalf("json.Unmarshal() error = %v", err)
	}
	if raw["videoURL"] != e.VideoURL {
		t.Errorf("videoURL = %v, want %q", raw["videoURL"], e.VideoURL)
	}
	urls, ok := raw["videoURLs"].([]any)
	if !ok || len(urls) != 2 {
		t.Errorf("videoURLs = %v, want a 2-element array", raw["videoURLs"])
	}
}
