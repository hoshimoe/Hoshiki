package web

import (
	"encoding/json"
	"errors"
	"net/http"
	"time"

	"github.com/hoshimoe/hoshiki/internal/render"
	"github.com/hoshimoe/hoshiki/internal/store"
)

func (s *Server) attachment(w http.ResponseWriter, r *http.Request) {
	m, err := s.db.MediaByLegacyID(r.Context(), r.PathValue("id"))
	if err != nil {
		s.failure(w, r, err)
		return
	}
	r.SetPathValue("id", m.ID)
	r.SetPathValue("name", m.Name)
	s.media(w, r)
}

func (s *Server) notices(r *http.Request) ([]notice, error) {
	raw, err := s.db.LegacyNotice(r.Context())
	if errors.Is(err, store.ErrNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var data struct {
		Items []struct {
			Title   string `json:"title"`
			Content string `json:"content"`
			Visible int    `json:"visible"`
			Start   int64  `json:"start_time"`
			End     int64  `json:"end_time"`
		} `json:"items"`
	}
	if err = json.Unmarshal([]byte(raw), &data); err != nil {
		return nil, err
	}
	var result []notice
	now := time.Now().Unix()
	for _, item := range data.Items {
		if item.Visible != 0 && (item.Start == 0 || item.Start <= now) && (item.End == 0 || item.End > now) {
			result = append(result, notice{Title: item.Title, HTML: render.HTML(item.Content, "html")})
		}
	}
	return result, nil
}
