package series

import (
	"context"
	"errors"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"lumo-series-svc/internal/models"
)

func scanComments(rows pgx.Rows) ([]models.SeriesComment, error) {
	var out []models.SeriesComment
	for rows.Next() {
		var c models.SeriesComment
		if err := rows.Scan(&c.ID, &c.CommentText, &c.AuthorUsername, &c.AuthorFullName,
			&c.AuthorImgURL, &c.AuthorID, &c.Rating, &c.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	if out == nil {
		out = []models.SeriesComment{}
	}
	return out, rows.Err()
}

// GetNext10Comments mirrors SeriesRepository.getNext10Comments.
func (r *Repository) GetNext10Comments(ctx context.Context, offset int, seriesID uuid.UUID) ([]models.SeriesComment, error) {
	rows, err := r.pool.Query(ctx, `
		SELECT id, comment_text, author_username, author_full_name, author_img_url, author_id, rating, created_at
		FROM series_comments
		WHERE series_id = $1
		ORDER BY created_at DESC
		LIMIT 10 OFFSET $2`, seriesID, offset)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	return scanComments(rows)
}

// InsertComment mirrors SeriesService.postComment (append to the series's
// comments + save the aggregate, which Hibernate turns into one INSERT).
func (r *Repository) InsertComment(ctx context.Context, seriesID uuid.UUID, c *models.SeriesComment) error {
	if c.ID == uuid.Nil {
		c.ID = uuid.New()
	}
	_, err := r.pool.Exec(ctx, `
		INSERT INTO series_comments (id, comment_text, author_username, author_full_name,
			author_img_url, author_id, rating, created_at, series_id)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9)`,
		c.ID, c.CommentText, c.AuthorUsername, c.AuthorFullName, c.AuthorImgURL,
		c.AuthorID, c.Rating, c.CreatedAt, seriesID)
	return err
}

// commentOwner is the minimal projection deleteSeriesComment/updateSeriesComment
// need to replicate the Java service's "does this comment belong to the
// caller, and is it really on this series" checks.
type commentOwner struct {
	SeriesID uuid.UUID
	AuthorID string
}

func (r *Repository) getCommentOwner(ctx context.Context, commentID uuid.UUID) (*commentOwner, error) {
	var out commentOwner
	err := r.pool.QueryRow(ctx, "SELECT series_id, author_id FROM series_comments WHERE id = $1", commentID).
		Scan(&out.SeriesID, &out.AuthorID)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, nil
		}
		return nil, err
	}
	return &out, nil
}

// DeleteComment mirrors SeriesService.deleteSeriesComment's two deletes
// (reactions first — FK — then the comment itself), run in a transaction.
func (r *Repository) DeleteComment(ctx context.Context, commentID uuid.UUID) error {
	tx, err := r.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)

	if _, err := tx.Exec(ctx, "DELETE FROM series_comment_reactions WHERE comment_id = $1", commentID); err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, "DELETE FROM series_comments WHERE id = $1", commentID); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

func (r *Repository) UpdateCommentText(ctx context.Context, commentID uuid.UUID, text string) error {
	_, err := r.pool.Exec(ctx, "UPDATE series_comments SET comment_text = $2 WHERE id = $1", commentID, text)
	return err
}

// --- Reactions ---

func scanReaction(row interface {
	Scan(dest ...any) error
}) (models.CommentReaction, error) {
	var c models.CommentReaction
	err := row.Scan(&c.ID, &c.CommentID, &c.UserID, &c.Username, &c.FullName, &c.ImgURL, &c.ReactionType, &c.CreatedAt)
	return c, err
}

func (r *Repository) FindReactionByCommentAndUser(ctx context.Context, commentID uuid.UUID, userID string) (*models.CommentReaction, error) {
	row := r.pool.QueryRow(ctx, `
		SELECT id, comment_id, user_id, username, full_name, img_url, reaction_type, created_at
		FROM series_comment_reactions WHERE comment_id = $1 AND user_id = $2`, commentID, userID)
	c, err := scanReaction(row)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, nil
		}
		return nil, err
	}
	return &c, nil
}

func (r *Repository) FindReactionsByCommentIDs(ctx context.Context, commentIDs []uuid.UUID) ([]models.CommentReaction, error) {
	rows, err := r.pool.Query(ctx, `
		SELECT id, comment_id, user_id, username, full_name, img_url, reaction_type, created_at
		FROM series_comment_reactions WHERE comment_id = ANY($1)`, commentIDs)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []models.CommentReaction
	for rows.Next() {
		c, err := scanReaction(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

func (r *Repository) DeleteReaction(ctx context.Context, id uuid.UUID) error {
	_, err := r.pool.Exec(ctx, "DELETE FROM series_comment_reactions WHERE id = $1", id)
	return err
}

func (r *Repository) UpdateReactionType(ctx context.Context, id uuid.UUID, reactionType models.ReactionType) error {
	_, err := r.pool.Exec(ctx, "UPDATE series_comment_reactions SET reaction_type = $2 WHERE id = $1", id, reactionType)
	return err
}

func (r *Repository) InsertReaction(ctx context.Context, c *models.CommentReaction) error {
	if c.ID == uuid.Nil {
		c.ID = uuid.New()
	}
	_, err := r.pool.Exec(ctx, `
		INSERT INTO series_comment_reactions (id, comment_id, user_id, username, full_name, img_url, reaction_type, created_at)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8)`,
		c.ID, c.CommentID, c.UserID, c.Username, c.FullName, c.ImgURL, c.ReactionType, c.CreatedAt)
	return err
}
