package series

import (
	"context"
	"net/http"

	"github.com/jackc/pgx/v5"
)

// User comments for the site owner's users dashboard (my-app
// /admin/users/{id}; "/admin" is protected):
//
//	GET /admin/user-comments?clerkId= → {comments: [...], reactions: [...]}
//
// Same file in lumo-movies-svc and lumo-series-svc except for the table
// names just below.
const (
	ucCommentsTable  = "series_comments"
	ucReactionsTable = "series_comment_reactions"
	ucParentTable    = "series"
	ucParentFK       = "series_id"
)

type UserComment struct {
	ID        string   `json:"id"`
	Text      string   `json:"text"`
	CreatedAt string   `json:"createdAt"`
	Rating    *float64 `json:"rating"`
	Title     string   `json:"title"`
	TmdbID    string   `json:"tmdbId"`
	Likes     int      `json:"likes"`
	Dislikes  int      `json:"dislikes"`
}

type UserReaction struct {
	Type      string `json:"type"`
	CreatedAt string `json:"createdAt"`
	Comment   string `json:"comment"`
	Author    string `json:"author"`
	Title     string `json:"title"`
	TmdbID    string `json:"tmdbId"`
}

func (t *Takedown) UserComments(ctx context.Context, clerkID string) ([]UserComment, []UserReaction, error) {
	rows, err := t.pool.Query(ctx, `
		SELECT c.id::text, c.comment_text, c.created_at, c.rating, coalesce(p.title,''), coalesce(p.tmdb_id::text,''),
		       (SELECT count(*) FROM `+ucReactionsTable+` r WHERE r.comment_id = c.id AND r.reaction_type = 'LIKE'),
		       (SELECT count(*) FROM `+ucReactionsTable+` r WHERE r.comment_id = c.id AND r.reaction_type = 'DISLIKE')
		FROM `+ucCommentsTable+` c LEFT JOIN `+ucParentTable+` p ON p.id = c.`+ucParentFK+`
		WHERE c.author_id = $1 ORDER BY c.created_at DESC`, clerkID)
	if err != nil {
		return nil, nil, err
	}
	comments, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (UserComment, error) {
		var c UserComment
		err := r.Scan(&c.ID, &c.Text, &c.CreatedAt, &c.Rating, &c.Title, &c.TmdbID, &c.Likes, &c.Dislikes)
		return c, err
	})
	if err != nil {
		return nil, nil, err
	}

	rows, err = t.pool.Query(ctx, `
		SELECT r.reaction_type, r.created_at, coalesce(c.comment_text,''), coalesce(nullif(c.author_full_name,''), c.author_username, ''),
		       coalesce(p.title,''), coalesce(p.tmdb_id::text,'')
		FROM `+ucReactionsTable+` r
		LEFT JOIN `+ucCommentsTable+` c ON c.id = r.comment_id
		LEFT JOIN `+ucParentTable+` p ON p.id = c.`+ucParentFK+`
		WHERE r.user_id = $1 ORDER BY r.created_at DESC`, clerkID)
	if err != nil {
		return nil, nil, err
	}
	reactions, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (UserReaction, error) {
		var x UserReaction
		err := r.Scan(&x.Type, &x.CreatedAt, &x.Comment, &x.Author, &x.Title, &x.TmdbID)
		return x, err
	})
	return comments, reactions, err
}

func (t *Takedown) userComments(w http.ResponseWriter, r *http.Request) {
	clerkID := r.URL.Query().Get("clerkId")
	if clerkID == "" {
		http.Error(w, "clerkId is required", http.StatusBadRequest)
		return
	}
	comments, reactions, err := t.UserComments(r.Context(), clerkID)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	writeJSON(w, map[string]any{"comments": comments, "reactions": reactions})
}
