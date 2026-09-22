package trending

import (
	"encoding/json"
	"log"
	"net/http"
)

type Handlers struct {
	svc *Service
}

func NewHandlers(svc *Service) *Handlers {
	return &Handlers{svc: svc}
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
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(list)
}

func (h *Handlers) findNewTrendingSeries(w http.ResponseWriter, r *http.Request) {
	if err := h.svc.GenerateTrendingSeries(r.Context()); err != nil {
		log.Printf("generateTrendingSeries: %v", err)
		w.WriteHeader(http.StatusInternalServerError)
		return
	}
	w.WriteHeader(http.StatusOK)
}
