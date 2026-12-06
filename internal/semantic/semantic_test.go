package semantic

import (
	"context"
	"errors"
	"strings"
	"testing"
)

// fakeEmbedder maps words to axes: "heist"/"обир" → axis 0, "space"/"космос"
// → axis 1, always a little of axis 2; Dims long like bge-m3.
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
		v := make([]float32, Dims)
		v[2] = 0.1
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

func TestVectorLiteral(t *testing.T) {
	if got := VectorLiteral([]float32{1, -0.5, 0.25}); got != "[1,-0.5,0.25]" {
		t.Fatalf("VectorLiteral = %q", got)
	}
	if got := VectorLiteral(nil); got != "[]" {
		t.Fatalf("VectorLiteral(nil) = %q", got)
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

func TestQueryVectorIsCachedAndOutageIsReported(t *testing.T) {
	emb := &fakeEmbedder{}
	s := NewWith(Config{TitleTable: "movies", Kind: "movie"}, nil, emb)
	if _, err := s.queryVector(context.Background(), "Голям ОБИР"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.queryVector(context.Background(), "голям   обир"); err != nil || emb.calls != 1 {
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
