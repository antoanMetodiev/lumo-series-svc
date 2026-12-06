// Package models mirrors the Java entities/DTOs field-for-field, including
// their exact Jackson JSON property names (which don't always match the
// idiomatic Go name — e.g. Java's all-caps "TYPE" field), so every existing
// consumer (lumo-api-gateway, the Next.js frontend) keeps working unchanged
// against this Go rewrite.
package models

import (
	"strings"
	"time"

	"github.com/google/uuid"
)

// ImageType mirrors commonData.models.enums.ImageType.
type ImageType string

const (
	ImageTypeBackdrop ImageType = "BACKDROP"
	ImageTypePoster   ImageType = "POSTER"
)

// ReactionType mirrors feather.models.ReactionType.
type ReactionType string

const (
	ReactionLike    ReactionType = "LIKE"
	ReactionDislike ReactionType = "DISLIKE"
)

// Actor mirrors commonData.models.entities.Actor — the same "actors" table
// movies-svc reads/writes. seriesParticipations/moviesParticipations are
// omitted entirely — those fields carry @JsonBackReference in Java, so
// Jackson never serializes them either.
type Actor struct {
	ID                uuid.UUID `json:"id"`
	ImageURL          *string   `json:"imageURL"`
	Biography         *string   `json:"biography"`
	FacebookUsername  *string   `json:"facebookUsername"`
	InstagramUsername *string   `json:"instagramUsername"`
	TwitterUsername   *string   `json:"twitterUsername"`
	YoutubeChannel    *string   `json:"youtubeChannel"`
	ImdbID            *string   `json:"imdbId"`
	Birthday          *string   `json:"birthday"`
	KnownFor          *string   `json:"knownFor"`
	PlaceOfBirth      *string   `json:"placeOfBirth"`
	Gender            *string   `json:"gender"`
	Popularity        *string   `json:"popularity"`
	NameInRealLife    string    `json:"nameInRealLife"`
}

// HasImage: the actor has a profile picture. The owner doesn't want actors
// without one in the catalog at all (2026-12-06): they are never saved or
// linked, and movies-svc / series-svc delete leftovers at start
// (internal/actors PurgeWithoutImage).
func (a *Actor) HasImage() bool {
	return a != nil && a.ImageURL != nil && strings.TrimSpace(*a.ImageURL) != ""
}

// Episode mirrors feather.models.Episode. `series` (back reference) is omitted.
type Episode struct {
	ID            uuid.UUID `json:"id"`
	VideoURL      string    `json:"videoURL"`
	PosterImgURL  *string   `json:"posterImgURL"`
	EpisodeTitle  *string   `json:"episodeTitle"`
	AirDate       *string   `json:"airDate"`
	Description   *string   `json:"description"`
	Runtime       *string   `json:"runtime"`
	TmdbRating    *string   `json:"tmdbRating"`
	Season        *string   `json:"season"`
	EpisodeNumber *string   `json:"episodeNumber"`
	VideoURLs     []string  `json:"videoURLs"`
}

// SeriesImage mirrors feather.models.SeriesImage. No @Version field in the
// Java entity, and `series` (back reference) is omitted.
type SeriesImage struct {
	ID        uuid.UUID `json:"id"`
	ImageType ImageType `json:"imageType"`
	ImageURL  string    `json:"imageURL"`
}

// SeriesComment mirrors feather.models.SeriesComment. No @Version field
// here either; `series` (back reference) is omitted. `rating` is
// legacy/unused by every current caller but kept for wire compatibility.
type SeriesComment struct {
	ID             uuid.UUID `json:"id"`
	CommentText    string    `json:"commentText"`
	AuthorUsername string    `json:"authorUsername"`
	AuthorFullName string    `json:"authorFullName"`
	AuthorImgURL   *string   `json:"authorImgURL"`
	AuthorID       string    `json:"authorId"`
	Rating         *float64  `json:"rating"`
	CreatedAt      string    `json:"createdAt"`
}

// CommentReaction mirrors feather.models.CommentReaction.
type CommentReaction struct {
	ID           uuid.UUID    `json:"id"`
	CommentID    uuid.UUID    `json:"-"`
	UserID       string       `json:"userId"`
	Username     string       `json:"username"`
	FullName     string       `json:"fullName"`
	ImgURL       *string      `json:"imgURL"`
	ReactionType ReactionType `json:"reactionType"`
	CreatedAt    string       `json:"createdAt"`
}

// Series mirrors feather.models.Series plus its CinemaRecord base class
// fields, flattened — Jackson serializes inherited getters the same way as
// the subclass's own, so the JSON is flat too. No @Version field (unlike
// movies-svc's Movie), and no videoURL of its own — that lives per-episode.
// Note tmdbId lives on CinemaRecord here (unique), unlike movies-svc where
// the equivalent field is on the Movie subclass.
type Series struct {
	ID uuid.UUID `json:"id"`

	// CinemaRecord (base class) fields:
	Title            string    `json:"title"`
	TmdbID           *string   `json:"tmdbId"`
	PosterImgURL     string    `json:"posterImgURL"`
	TrailerURL       *string   `json:"trailerURL"`
	SpecialText      *string   `json:"specialText"`
	SearchTag        string    `json:"searchTag"`
	Genres           string    `json:"genres"`
	Description      *string   `json:"description"`
	ReleaseDate      *string   `json:"releaseDate"`
	TmdbRating       *string   `json:"tmdbRating"`
	BackgroundImgURL *string   `json:"backgroundImg_URL"`
	CreatedAt        time.Time `json:"createdAt"`

	CastList       []Actor         `json:"castList"`
	AllEpisodes    []Episode       `json:"allEpisodes"`
	ImagesList     []SeriesImage   `json:"imagesList"`
	SeriesComments []SeriesComment `json:"seriesComments"`
	// HasBgAudio: some episodes have a Bulgarian dub (the details page's <title> says so).
	HasBgAudio bool `json:"hasBgAudio"`
}

// TrendingSeries is the series counterpart of movies-svc's TrendingMovie —
// one row per title on TMDB's trending-TV list, refreshed wholesale by
// POST /find-new-trending-series. It's a separate table from `series` (not
// a flag on it) for the same reason movies-svc keeps trending_movies apart:
// the list is a rolling TMDB snapshot, not part of the catalog, and it
// carries two fields the catalog has no use for — TrailerVideoURL (the
// YouTube watch URL the homepage hero autoplays) and LogoURL (the
// transparent title logo the hero draws instead of plain text).
//
// SeriesID is the TMDB tv id, the mirror of TrendingMovie.MovieID, and is
// what links a row back to the `series` catalog row (series.tmdb_id).
type TrendingSeries struct {
	ID uuid.UUID `json:"id"`

	Title            string    `json:"title"`
	PosterImgURL     string    `json:"posterImgURL"`
	SpecialText      *string   `json:"specialText"`
	TrailerURL       *string   `json:"trailerURL"`
	SearchTag        string    `json:"searchTag"`
	Genres           string    `json:"genres"`
	Description      *string   `json:"description"`
	ReleaseDate      *string   `json:"releaseDate"`
	TmdbRating       *string   `json:"tmdbRating"`
	BackgroundImgURL *string   `json:"backgroundImg_URL"`
	CreatedAt        time.Time `json:"createdAt"`

	SeriesID        string  `json:"seriesId"`
	TmdbID          string  `json:"tmdbId"`
	TrailerVideoURL string  `json:"trailerVideoURL"`
	LogoURL         *string `json:"logoURL"`
}

// EpisodeSubtitleCandidate is the slim shape returned by
// GET /get50episodesWithoutSubtitles — just enough for the subtitle-checking
// pipeline (lumo-series-subtitles-svc) to look an episode up on filmizip.com
// (by TmdbID/Title/Year/Season) and save the result back (via
// TmdbID+Season+EpisodeNumber, through POST /add-subtitles) without pulling
// the whole Series/Episode row. Mirrors movies-svc's SubtitleCandidate.
//
// OriginalTitle/OriginalLanguage come from title_facts (null until the
// translations sync has reached the series): a non-English series is often
// listed under its original title on the subtitle sites.
type EpisodeSubtitleCandidate struct {
	TmdbID           string  `json:"tmdbId"`
	Title            string  `json:"title"`
	Year             string  `json:"year"`
	Season           string  `json:"season"`
	EpisodeNumber    string  `json:"episodeNumber"`
	OriginalTitle    *string `json:"originalTitle"`
	OriginalLanguage *string `json:"originalLanguage"`
}

// NewestEpisodeCandidate is one row of GET /get-newest-episodes-for-subtitle-fallback
// (cloud-series-subtitles-generators): an episode plus its air date, the
// cursor of that newest-first list.
type NewestEpisodeCandidate struct {
	TmdbID           string  `json:"tmdbId"`
	Title            string  `json:"title"`
	Year             string  `json:"year"`
	Season           int     `json:"season"`
	EpisodeNumber    int     `json:"episodeNumber"`
	AirDate          string  `json:"airDate"`
	OriginalTitle    *string `json:"originalTitle"`
	OriginalLanguage *string `json:"originalLanguage"`
}

// CinemaRecordResponse mirrors commonData.models.dtos.CinemaRecordResponse —
// the slim shape used by every list/search/discover endpoint. No videoURL
// (series don't have a single one — see Episode).
type CinemaRecordResponse struct {
	ID           uuid.UUID `json:"id"`
	TmdbID       *string   `json:"tmdbId"`
	Title        string    `json:"title"`
	PosterImgURL string    `json:"posterImgURL"`
	ReleaseDate  *string   `json:"releaseDate"`
	TmdbRating   *string   `json:"tmdbRating"`
	// Genres and SpecialText (the tagline) are shown on the website's list cards.
	Genres      *string `json:"genres"`
	SpecialText *string `json:"specialText"`
	// HasBgAudio drives the "БГ аудио" badge — some episodes have a
	// Bulgarian dub (lumo-series-subtitles-svc sets it, see SetBgAudioSeries).
	HasBgAudio bool `json:"hasBgAudio"`
}

// ActorLatestSeries mirrors commonData.models.dtos.ActorLatestSeries — note
// the literal all-caps "TYPE" JSON key: Java's field is `private String
// TYPE`, and java.beans.Introspector.decapitalize() leaves an all-caps
// property name untouched, so Jackson emits "TYPE", not "type".
type ActorLatestSeries struct {
	SeriesID    string `json:"seriesId"`
	TmdbID      string `json:"tmdbId"`
	VideoURL    string `json:"videoURL"`
	PosterURL   string `json:"posterURL"`
	Title       string `json:"title"`
	TmdbRating  string `json:"tmdbRating"`
	ReleaseDate string `json:"releaseDate"`
	Type        string `json:"TYPE"`
}

// ReactorDto mirrors feather.dtos.ReactorDto.
type ReactorDto struct {
	UserID    string  `json:"userId"`
	Username  string  `json:"username"`
	FullName  string  `json:"fullName"`
	ImgURL    *string `json:"imgURL"`
	CreatedAt string  `json:"createdAt"`
}

// CommentReactionsResponse mirrors feather.dtos.CommentReactionsResponse.
type CommentReactionsResponse struct {
	Likes    []ReactorDto `json:"likes"`
	Dislikes []ReactorDto `json:"dislikes"`
}

func NewCommentReactionsResponse() CommentReactionsResponse {
	return CommentReactionsResponse{Likes: []ReactorDto{}, Dislikes: []ReactorDto{}}
}

// CheckForNewEpRequest mirrors feather.dtos.CheckForNewEpRequest.
type CheckForNewEpRequest struct {
	ID    string `json:"id"`
	Title string `json:"title"`
}
