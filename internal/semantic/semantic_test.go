package semantic

import (
	"context"
	"errors"
	"strings"
	"testing"
)

// fakeEmbedder maps words to axes: "heist" → x, "space" → y, anything else → z.
type fakeEmbedder struct {
	calls int
	fail  bool
}

func (f *fakeEmbedder) Embed(_ context.Context, texts []string) ([][]float32, error) {
	f.calls++
	if f.fail {
		return nil, errors.New("down")
	}
	out := make([][]float32, len(texts))
	for i, t := range texts {
		t = strings.ToLower(t)
		v := []float32{0, 0, 0.1}
		if strings.Contains(t, "heist") || strings.Contains(t, "обир") {
			v[0] = 1
		}
		if strings.Contains(t, "space") || strings.Contains(t, "космос") {
			v[1] = 1
		}
		out[i] = v
	}
	return out, nil
}

func TestIndexTopRanksByCosine(t *testing.T) {
	ix := NewIndex()
	ix.Put("heist", []float32{10, 0, 1})
	ix.Put("space", []float32{0, 3, 0.3})
	ix.Put("both", []float32{1, 1, 0})
	got := ix.Top([]float32{1, 0, 0}, 2)
	if len(got) != 2 || got[0] != "heist" || got[1] != "both" {
		t.Fatalf("Top = %v, want [heist both]", got)
	}
	// Put replaces, it doesn't duplicate.
	ix.Put("heist", []float32{0, 1, 0})
	if ix.Len() != 3 || ix.Top([]float32{0, 1, 0}, 1)[0] == "both" {
		t.Fatalf("after replace: len=%d top=%v", ix.Len(), ix.Top([]float32{0, 1, 0}, 1))
	}
	// Vectors of another size (another model) are ignored.
	ix.Put("odd", []float32{1, 1})
	for _, id := range ix.Top([]float32{1, 0, 0}, 10) {
		if id == "odd" {
			t.Fatal("a vector of another dimension was ranked")
		}
	}
}

func TestNormalizeZeroVector(t *testing.T) {
	if v := normalize([]float32{0, 0}); v[0] != 0 || v[1] != 0 {
		t.Fatalf("normalize(0) = %v", v)
	}
}

func TestCleanQuery(t *testing.T) {
	if got := CleanQuery("  обир   в\nказино  "); got != "обир в казино" {
		t.Fatalf("CleanQuery = %q", got)
	}
	long := strings.Repeat("я", MaxQueryLen+50)
	if got := []rune(CleanQuery(long)); len(got) != MaxQueryLen {
		t.Fatalf("CleanQuery cap = %d runes, want %d", len(got), MaxQueryLen)
	}
}

func TestSearchCachesQueriesAndReportsOutage(t *testing.T) {
	emb := &fakeEmbedder{}
	s := NewWith(Config{TitleTable: "movies", Kind: "movie"}, nil, emb)
	s.index.Put("a", []float32{1, 0, 0.1})
	s.index.Put("b", []float32{0, 1, 0.1})

	got, err := s.Search(context.Background(), "Голям ОБИР", 5)
	if err != nil || len(got) == 0 || got[0] != "a" {
		t.Fatalf("Search = %v, %v; want a first", got, err)
	}
	if _, err := s.Search(context.Background(), "голям   обир", 5); err != nil || emb.calls != 1 {
		t.Fatalf("same query (case/spaces aside) embedded %d times, want 1", emb.calls)
	}
	if ids, err := s.Search(context.Background(), "   ", 5); ids != nil || err != nil {
		t.Fatalf("empty query = %v, %v; want nil, nil", ids, err)
	}

	emb.fail = true
	if _, err := s.Search(context.Background(), "космос", 5); !errors.Is(err, ErrUnavailable) {
		t.Fatalf("embedder down: err = %v, want ErrUnavailable", err)
	}
	var off *Service
	if _, err := off.Search(context.Background(), "x", 5); !errors.Is(err, ErrUnavailable) {
		t.Fatalf("no EMBED_URL: err = %v, want ErrUnavailable", err)
	}
	if New(Config{}, nil, "") != nil {
		t.Fatal("New without EMBED_URL must be nil (search off)")
	}
}
