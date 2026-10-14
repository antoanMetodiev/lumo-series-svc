package trending

import (
	"log"
	"net/http"

	"lumo-series-svc/internal/i18n"
)

type Handlers struct {
	svc *Service
	tr  *i18n.Translator
}

func NewHandlers(svc *Service) *Handlers {
	return &Handlers{svc: svc}
}

// WithTranslator turns on ?lang=bg|el|es for GET /get-trending-series.
func (h *Handlers) WithTranslator(tr *i18n.Translator) *Handlers {
	h.tr = tr
	return h
}

// Register mirrors movies-svc's trending routes, path for path, with
// "movies" swapped for "series".
func (h *Handlers) Register(mux *http.ServeMux) {
	mux.HandleFunc("DELETE /remove-trending-series", h.removeTrendingSeries)
	mux.HandleFunc("GET /get-trending-series", h.getTrendingSeries)
	mux.HandleFunc("POST /find-new-trending-series", h.findNewTrendingSeries)
}

func (h *Handlers) removeTrendingSeries(w http.ResponseWriter, r *http.Request) {
	if err := h.svc.RemoveTrendingSeries(r.Context()); err != nil {
		log.Printf("removeTrendingSeries: %v", err)
		w.WriteHeader(http.StatusInternalServerError)
		return
	}
	w.WriteHeader(http.StatusOK)
}

func (h *Handlers) getTrendingSeries(w http.ResponseWriter, r *http.Request) {
	list, err := h.svc.GetTrendingSeries(r.Context())
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	h.tr.WriteJSON(w, r, list)
}

func (h *Handlers) findNewTrendingSeries(w http.ResponseWriter, r *http.Request) {
	if err := h.svc.GenerateTrendingSeries(r.Context()); err != nil {
		log.Printf("generateTrendingSeries: %v", err)
		w.WriteHeader(http.StatusInternalServerError)
		return
	}
	w.WriteHeader(http.StatusOK)
}
