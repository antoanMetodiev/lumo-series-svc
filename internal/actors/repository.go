// Package actors mirrors commonData.repositories.ActorRepository — same SQL,
// same shared "actors" table lumo-movies-svc also reads/writes.
package actors

import (
	"context"
	"errors"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"lumo-series-svc/internal/models"
)

// ErrNoImage: Save refused a new actor without a profile picture.
var ErrNoImage = errors.New("actor has no profile image")

type Repository struct {
	pool *pgxpool.Pool
}

func NewRepository(pool *pgxpool.Pool) *Repository {
	return &Repository{pool: pool}
}

func scanActor(row pgx.CollectableRow) (models.Actor, error) {
	var a models.Actor
	err := row.Scan(
		&a.ID, &a.ImageURL, &a.Biography, &a.FacebookUsername, &a.InstagramUsername,
		&a.TwitterUsername, &a.YoutubeChannel, &a.ImdbID, &a.Birthday, &a.KnownFor,
		&a.PlaceOfBirth, &a.Gender, &a.Popularity, &a.NameInRealLife,
	)
	return a, err
}

const actorColumns = "id, image_url, biography, facebook_username, instagram_username, " +
	"twitter_username, youtube_channel, imdb_id, birthday, known_for, place_of_birth, " +
	"gender, popularity, name_in_real_life"

// FindByIMDBID is the primary way addAllCast recognizes an already-known
// actor. TMDB swaps actors' profile pictures over time, so the old
// (name, image) lookup below missed anyone whose photo had changed since
// they were first saved and inserted them again — e.g. three rows for the
// same nm2858875. Takes the first row (lowest id, so the pick is stable)
// rather than requiring exactly one, so leftover duplicates can't turn a
// lookup error into yet another insert.
func (r *Repository) FindByIMDBID(ctx context.Context, imdbID string) (*models.Actor, error) {
	rows, err := r.pool.Query(ctx, "SELECT "+actorColumns+" FROM actors WHERE imdb_id = $1 ORDER BY id LIMIT 1", imdbID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	a, err := pgx.CollectOneRow(rows, scanActor)
	if err != nil {
		if err == pgx.ErrNoRows {
			return nil, nil
		}
		return nil, err
	}
	return &a, nil
}

// FindByNameAndImage mirrors ActorRepository.findByNameInRealLifeAndImageURL
// — now only the fallback for actors TMDB has no imdb_id for. Same
// first-row-wins rule as FindByIMDBID.
func (r *Repository) FindByNameAndImage(ctx context.Context, name string, imageURL *string) (*models.Actor, error) {
	rows, err := r.pool.Query(ctx, "SELECT "+actorColumns+" FROM actors WHERE name_in_real_life = $1 AND image_url = $2 ORDER BY id LIMIT 1", name, imageURL)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	a, err := pgx.CollectOneRow(rows, scanActor)
	if err != nil {
		if err == pgx.ErrNoRows {
			return nil, nil
		}
		return nil, err
	}
	return &a, nil
}

// FindByID mirrors JpaRepository.findById(UUID) as used by
// SeriesGenerateService.saveSeries.
func (r *Repository) FindByID(ctx context.Context, id uuid.UUID) (*models.Actor, error) {
	rows, err := r.pool.Query(ctx, "SELECT "+actorColumns+" FROM actors WHERE id = $1", id)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	a, err := pgx.CollectExactlyOneRow(rows, scanActor)
	if err != nil {
		if err == pgx.ErrNoRows {
			return nil, nil
		}
		return nil, err
	}
	return &a, nil
}

// Save inserts a new actor if a.ID is the zero UUID, otherwise upserts by id
// — mirrors JpaRepository.save() (Hibernate does an INSERT for a
// transient/new entity, UPDATE for a managed one).
func (r *Repository) Save(ctx context.Context, a *models.Actor) error {
	if a.ID == uuid.Nil {
		if !a.HasImage() {
			return ErrNoImage
		}
		a.ID = uuid.New()
		_, err := r.pool.Exec(ctx,
			`INSERT INTO actors (id, image_url, biography, facebook_username, instagram_username,
				twitter_username, youtube_channel, imdb_id, birthday, known_for, place_of_birth,
				gender, popularity, name_in_real_life)
			VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14)`,
			a.ID, a.ImageURL, a.Biography, a.FacebookUsername, a.InstagramUsername,
			a.TwitterUsername, a.YoutubeChannel, a.ImdbID, a.Birthday, a.KnownFor,
			a.PlaceOfBirth, a.Gender, a.Popularity, a.NameInRealLife,
		)
		return err
	}

	_, err := r.pool.Exec(ctx,
		`UPDATE actors SET image_url=$2, biography=$3, facebook_username=$4, instagram_username=$5,
			twitter_username=$6, youtube_channel=$7, imdb_id=$8, birthday=$9, known_for=$10,
			place_of_birth=$11, gender=$12, popularity=$13, name_in_real_life=$14
		WHERE id=$1`,
		a.ID, a.ImageURL, a.Biography, a.FacebookUsername, a.InstagramUsername,
		a.TwitterUsername, a.YoutubeChannel, a.ImdbID, a.Birthday, a.KnownFor,
		a.PlaceOfBirth, a.Gender, a.Popularity, a.NameInRealLife,
	)
	return err
}

// SuggestActors mirrors ActorRepository.suggestActors — identical SQL to
// movies-svc's version. ILIKE so the trigram index actors_name_trgm serves
// it (internal/dbindex); same matches.
func (r *Repository) SuggestActors(ctx context.Context, query string, limit int) ([]models.Actor, error) {
	rows, err := r.pool.Query(ctx, `SELECT `+actorColumns+` FROM actors
		WHERE name_in_real_life ILIKE '%' || $1 || '%'
		ORDER BY
		  CASE WHEN LOWER(name_in_real_life) LIKE LOWER($1 || '%') THEN 0 ELSE 1 END,
		  CASE WHEN popularity ~ '^[0-9]+(\.[0-9]+)?$' THEN CAST(popularity AS DOUBLE PRECISION) ELSE 0 END DESC,
		  name_in_real_life
		LIMIT $2`, query, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	return pgx.CollectRows(rows, scanActor)
}
