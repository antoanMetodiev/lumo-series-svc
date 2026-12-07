package series

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/google/uuid"

	"lumo-series-svc/internal/models"
	"lumo-series-svc/internal/semantic"
)

var (
	ErrCommentNotFound = errors.New("comment not found")
	ErrCommentNotOwned = errors.New("comment does not belong to requester")
	ErrSeriesNotFound  = errors.New("series not found")
	ErrEpisodeNotFound = errors.New("episode not found")
)

type Service struct {
	repo *Repository
	gen  *GenerateService
	sem  *semantic.Service // search by description; nil = off
}

// WithSemantic turns on the "about" filter (internal/semantic).
func (s *Service) WithSemantic(sem *semantic.Service) *Service {
	s.sem = sem
	return s
}

// aboutCandidates: SemanticLimit closest titles to a description, best first;
// nil when there's no description (no filter).
func (s *Service) aboutCandidates(ctx context.Context, about string) ([]string, error) {
	if about == "" {
		return nil, nil
	}
	ids, err := s.sem.Search(ctx, about, SemanticLimit)
	if ids == nil && err == nil {
		ids = []string{}
	}
	return ids, err
}

// SemanticLimit: how many of the closest titles a description search keeps
// (then genre/year/... filter those, in that order).
const SemanticLimit = 300

// aboutRatingBucket: a description search shows its closest titles in groups
// of this many, each group best rated first (owner, 2026-12-07: people most
// likely want the well-known titles). A group is about one page, so page 1
// is the 30 closest, best rated on top; relevance still decides the groups.
const aboutRatingBucket = "30"

func NewService(repo *Repository, gen *GenerateService) *Service {
	return &Service{repo: repo, gen: gen}
}

// GetSeriesByTmdbID mirrors SeriesService.getSeriesByTmdbId — used by both
// /getSeriesByTmdbId/{tmdbId} and /get-series-details?id=. Returns (nil,
// nil) when nothing matches, same as the Java native query returning a null
// Series that Jackson serializes as a bare `null` body with HTTP 200 — this
// is NOT a 404 in the original, so it isn't one here either.
func (s *Service) GetSeriesByTmdbID(ctx context.Context, tmdbID string) (*models.Series, error) {
	series, err := s.repo.FindByTmdbID(ctx, tmdbID)
	if err != nil {
		return nil, err
	}
	if series == nil {
		return nil, nil
	}

	cast, err := s.repo.LoadCastList(ctx, series.ID)
	if err != nil {
		return nil, err
	}
	episodes, err := s.repo.LoadAllEpisodes(ctx, series.ID)
	if err != nil {
		return nil, err
	}
	images, err := s.repo.LoadImagesList(ctx, series.ID)
	if err != nil {
		return nil, err
	}
	comments, err := s.repo.LoadSeriesComments(ctx, series.ID)
	if err != nil {
		return nil, err
	}

	series.CastList = cast
	series.AllEpisodes = episodes
	series.ImagesList = images
	series.SeriesComments = comments
	return series, nil
}

func (s *Service) GetEveryThirtySeries(ctx context.Context, page, size int) ([]models.CinemaRecordResponse, error) {
	return s.repo.GetThirtySeriesRawData(ctx, size, page*size)
}

// GetRecentEpisodesForSubtitleRecheck backs GET
// /get-recent-episodes-for-subtitle-recheck: episodes that aired in the last
// `months` months, up to and including today.
func (s *Service) GetRecentEpisodesForSubtitleRecheck(ctx context.Context, months int, now time.Time) ([]models.EpisodeSubtitleCandidate, error) {
	until := now.UTC().Format("2006-01-02")
	since := now.UTC().AddDate(0, -months, 0).Format("2006-01-02")
	return s.repo.FindRecentEpisodesForSubtitleRecheck(ctx, since, until)
}

// GetEpisodesForSubtitleBackfill backs GET /get-episodes-for-subtitle-backfill.
func (s *Service) GetEpisodesForSubtitleBackfill(ctx context.Context, after string, seriesLimit int, provider string, checkedBy []string) ([]models.EpisodeSubtitleCandidate, error) {
	return s.repo.FindEpisodesForSubtitleBackfill(ctx, after, seriesLimit, provider, checkedBy)
}

// GetNewestEpisodesForSubtitleFallback backs GET /get-newest-episodes-for-subtitle-fallback.
func (s *Service) GetNewestEpisodesForSubtitleFallback(ctx context.Context, provider string, checkedBy []string, recheckSince, beforeDate, beforeID string, beforeSeason, beforeEpisode, limit int) ([]models.NewestEpisodeCandidate, error) {
	return s.repo.FindNewestEpisodesForSubtitleFallback(ctx, provider, checkedBy, recheckSince, beforeDate, beforeID, beforeSeason, beforeEpisode, limit)
}

// SubtitleProviders are the names POST /mark-subtitle-checked accepts.
var SubtitleProviders = map[string]bool{
	"ZenoPlay":     true,
	"FilmiZip":     true,
	"VsichkiFilmi": true,
	// cloud-subtitles-generators: native Bulgarian subtitles from
	// OpenSubtitles/Subdl, for titles all of the above came back empty on.
	"BgFallback": true,
	// cloud-series-subtitles-generators: Claude Haiku translation of English
	// subtitles, for episodes none of the above had Bulgarian for.
	"HaikuMT": true,
}

// MarkEpisodesSubtitleChecked backs POST /mark-subtitle-checked.
func (s *Service) MarkEpisodesSubtitleChecked(ctx context.Context, tmdbID, provider string, seasons, episodes []int32) (int64, error) {
	return s.repo.MarkEpisodesSubtitleChecked(ctx, tmdbID, provider, seasons, episodes)
}

// GetEpisodesWithoutSubtitles backs GET /get50episodesWithoutSubtitles.
func (s *Service) GetEpisodesWithoutSubtitles(ctx context.Context) ([]models.EpisodeSubtitleCandidate, error) {
	return s.repo.FindEpisodesWithoutSubtitles(ctx)
}

// AddSubtitles backs POST /add-subtitles: saves the players-checked flag onto
// the episode matching tmdbID+season+episodeNumber. (The VIDM player URL the
// scraper used to send isn't stored any more — nothing read it.)
func (s *Service) AddSubtitles(ctx context.Context, tmdbID, season, episodeNumber string, playersChecked bool) error {
	found, err := s.repo.UpdateSubtitlesByEpisode(ctx, tmdbID, season, episodeNumber, playersChecked)
	if err != nil {
		return err
	}
	if !found {
		return ErrEpisodeNotFound
	}
	return nil
}

func (s *Service) GetAllSeriesCount(ctx context.Context) (int64, error) {
	return s.repo.Count(ctx)
}

func (s *Service) GetSeriesByTitle(ctx context.Context, title string) ([]models.CinemaRecordResponse, error) {
	return s.repo.FindByTitleOrSearchTag(ctx, title)
}

func (s *Service) GetSearchedSeriesCount(ctx context.Context, title string) (int64, error) {
	return s.repo.FindSeriesCountByTitle(ctx, title)
}

func (s *Service) FindSeriesCountByGenre(ctx context.Context, genre string) (int64, error) {
	return s.repo.FindSeriesCountByGenre(ctx, genre)
}

func (s *Service) GetNextTwentySeriesByGenre(ctx context.Context, genre string, page, size int) ([]models.CinemaRecordResponse, error) {
	return s.repo.FindByGenreNextTwentySeries(ctx, genre, size, page*size)
}

func (s *Service) GetDiscoverSeries(ctx context.Context, genre, year, actorName, network, sort *string, bgAudio bool, page, size int, about string) ([]models.CinemaRecordResponse, error) {
	ids, err := s.aboutCandidates(ctx, about)
	if err != nil {
		return nil, err
	}
	return s.repo.DiscoverSeries(ctx, genre, year, actorName, network, sort, bgAudio, size, page*size, ids)
}

// GetSeriesYears backs GET /get-series-years.
func (s *Service) GetSeriesYears(ctx context.Context) ([]string, error) {
	return s.repo.SeriesYears(ctx)
}

func (s *Service) GetDiscoverSeriesCount(ctx context.Context, genre, year, actorName, network *string, bgAudio bool, about string) (int64, error) {
	ids, err := s.aboutCandidates(ctx, about)
	if err != nil {
		return 0, err
	}
	return s.repo.DiscoverSeriesCount(ctx, genre, year, actorName, network, bgAudio, ids)
}

func (s *Service) SearchSeriesMatchingResults(ctx context.Context, title string, limit, offset int) ([]models.CinemaRecordResponse, error) {
	return s.repo.SearchSeriesMatchingResults(ctx, title, limit, offset)
}

func (s *Service) GetActorLatestSeries(ctx context.Context, imdbID string) ([]models.ActorLatestSeries, error) {
	return s.repo.GetActorLatestSeries(ctx, imdbID)
}

// GetNext10Comments mirrors SeriesService.getNext10Comments: `order` is
// 1-based, converted to an offset the same way the Java code did.
func (s *Service) GetNext10Comments(ctx context.Context, order int, seriesID uuid.UUID) ([]models.SeriesComment, error) {
	offset := (order - 1) * 10
	return s.repo.GetNext10Comments(ctx, offset, seriesID)
}

// PostComment mirrors SeriesService.postComment — a single INSERT (Java's
// version only looked transactional because it re-saved the whole Series
// aggregate to cascade one child row).
func (s *Service) PostComment(ctx context.Context, authorUsername, authorFullName, authorImgURL,
	commentText, createdAt, authorID, seriesID string) error {

	id, err := uuid.Parse(seriesID)
	if err != nil {
		return ErrSeriesNotFound
	}

	series, err := s.repo.FindByID(ctx, id)
	if err != nil {
		return err
	}
	if series == nil {
		return ErrSeriesNotFound
	}

	imgURL := &authorImgURL
	comment := &models.SeriesComment{
		CommentText:    commentText,
		AuthorUsername: authorUsername,
		AuthorFullName: authorFullName,
		AuthorImgURL:   imgURL,
		AuthorID:       authorID,
		CreatedAt:      createdAt,
	}
	return s.repo.InsertComment(ctx, id, comment)
}

// DeleteSeriesComment mirrors SeriesService.deleteSeriesComment, including
// its ownership check and its "reactions first, FK" ordering.
func (s *Service) DeleteSeriesComment(ctx context.Context, commentID, seriesID, requesterID string) error {
	cID, err := uuid.Parse(commentID)
	if err != nil {
		return ErrCommentNotFound
	}
	sID, err := uuid.Parse(seriesID)
	if err != nil {
		return ErrSeriesNotFound
	}

	owner, err := s.repo.getCommentOwner(ctx, cID)
	if err != nil {
		return err
	}
	// Mirrors Java's series.getSeriesComments().stream().filter(...).findFirst()
	// — a comment id that doesn't belong to this particular series is
	// treated as "not found", same as one that doesn't exist at all.
	if owner == nil || owner.SeriesID != sID {
		return ErrCommentNotFound
	}
	if owner.AuthorID != requesterID {
		return ErrCommentNotOwned
	}

	return s.repo.DeleteComment(ctx, cID)
}

// UpdateSeriesComment mirrors SeriesService.updateSeriesComment.
func (s *Service) UpdateSeriesComment(ctx context.Context, commentID, seriesID, commentText, requesterID string) error {
	cID, err := uuid.Parse(commentID)
	if err != nil {
		return ErrCommentNotFound
	}
	sID, err := uuid.Parse(seriesID)
	if err != nil {
		return ErrSeriesNotFound
	}

	owner, err := s.repo.getCommentOwner(ctx, cID)
	if err != nil {
		return err
	}
	if owner == nil || owner.SeriesID != sID {
		return ErrCommentNotFound
	}
	if owner.AuthorID != requesterID {
		return ErrCommentNotOwned
	}

	return s.repo.UpdateCommentText(ctx, cID, commentText)
}

// ReactToComment mirrors SeriesService.reactToComment's toggle logic: same
// button again -> un-react, the other button -> switch, neither yet -> new row.
func (s *Service) ReactToComment(ctx context.Context, commentID, reactionType, userID, username, fullName, imgURL string) error {
	cID, err := uuid.Parse(commentID)
	if err != nil {
		return ErrCommentNotFound
	}

	requested := models.ReactionType(strings.ToUpper(reactionType))
	if requested != models.ReactionLike && requested != models.ReactionDislike {
		return errors.New("invalid reaction type: " + reactionType)
	}

	owner, err := s.repo.getCommentOwner(ctx, cID)
	if err != nil {
		return err
	}
	if owner == nil {
		return ErrCommentNotFound
	}

	existing, err := s.repo.FindReactionByCommentAndUser(ctx, cID, userID)
	if err != nil {
		return err
	}

	if existing != nil {
		if existing.ReactionType == requested {
			return s.repo.DeleteReaction(ctx, existing.ID)
		}
		return s.repo.UpdateReactionType(ctx, existing.ID, requested)
	}

	imgURLPtr := &imgURL
	reaction := &models.CommentReaction{
		CommentID:    cID,
		UserID:       userID,
		Username:     username,
		FullName:     fullName,
		ImgURL:       imgURLPtr,
		ReactionType: requested,
		CreatedAt:    time.Now().UTC().Format(time.RFC3339Nano),
	}
	return s.repo.InsertReaction(ctx, reaction)
}

// GetReactionsForComments mirrors SeriesService.getReactionsForComments.
func (s *Service) GetReactionsForComments(ctx context.Context, commentIDs []uuid.UUID) (map[string]models.CommentReactionsResponse, error) {
	result := make(map[string]models.CommentReactionsResponse, len(commentIDs))
	for _, id := range commentIDs {
		result[id.String()] = models.NewCommentReactionsResponse()
	}

	reactions, err := s.repo.FindReactionsByCommentIDs(ctx, commentIDs)
	if err != nil {
		return nil, err
	}

	for _, reaction := range reactions {
		key := reaction.CommentID.String()
		bucket, ok := result[key]
		if !ok {
			continue
		}
		reactor := models.ReactorDto{
			UserID:    reaction.UserID,
			Username:  reaction.Username,
			FullName:  reaction.FullName,
			ImgURL:    reaction.ImgURL,
			CreatedAt: reaction.CreatedAt,
		}
		if reaction.ReactionType == models.ReactionLike {
			bucket.Likes = append(bucket.Likes, reactor)
		} else {
			bucket.Dislikes = append(bucket.Dislikes, reactor)
		}
		result[key] = bucket
	}

	return result, nil
}
