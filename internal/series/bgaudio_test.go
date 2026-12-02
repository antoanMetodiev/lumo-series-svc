package series

import (
	"os"
	"testing"

	"lumo-series-svc/internal/tmdb"
)

func TestNormalizeTitleSeries(t *testing.T) {
	if got := normalizeTitle("La que se avecina!"); got != "la que se avecina" {
		t.Errorf("got %q", got)
	}
}

// Real TMDB lookups — run with TMDB_API_KEY set.
func TestFindSeriesTmdbIDLive(t *testing.T) {
	key := os.Getenv("TMDB_API_KEY")
	if key == "" {
		t.Skip("TMDB_API_KEY not set")
	}
	g := &GenerateService{tmdb: tmdb.New("https://api.themoviedb.org", key)}
	for _, c := range []struct{ name, imdb, title, year string }{
		{"La que se avecina", "", "La que se avecina", ""},
		{"Новите съседи (bg)", "", "Новите съседи", ""},
		{"Мамник by imdb", "tt35683797", "", ""},
	} {
		id := g.findTmdbIDByImdb(c.imdb)
		if c.imdb == "" {
			id = g.findTmdbIDByTitle(c.title, c.year)
		}
		t.Logf("%s → %q", c.name, id)
		if id == "" {
			t.Errorf("%s: no match", c.name)
		}
	}
}
