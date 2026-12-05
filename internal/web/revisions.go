package web

import (
	"context"
	"net/http"

	"github.com/hoshimoe/hoshiki/internal/store"
)

type revisionHistory struct {
	Items    []store.RevisionSummary `json:"items"`
	Total    int                     `json:"total"`
	Page     int                     `json:"page"`
	PageSize int                     `json:"page_size"`
	Complete bool                    `json:"complete"`
}

func (s *Server) revisionHistory(ctx context.Context, entryID string, page, limit int) (revisionHistory, error) {
	page = max(1, min(page, 1000000))
	limit = max(1, min(limit, 100))
	out := revisionHistory{Page: page, PageSize: limit, Complete: true}
	if repo, ok := s.db.(store.RevisionRepository); ok {
		var err error
		out.Items, out.Total, err = repo.ListRevisions(ctx, entryID, page, limit)
		return out, err
	}
	// Older providers expose only a bounded history. Keep it usable while
	// making its unknown completeness explicit to callers and the editor.
	items, err := s.db.Revisions(ctx, entryID)
	if err != nil {
		return out, err
	}
	out.Total, out.Complete = len(items), false
	out.Items = []store.RevisionSummary{}
	start := min((page-1)*limit, len(items))
	for _, item := range items[start:min(start+limit, len(items))] {
		out.Items = append(out.Items, store.RevisionSummary{ID: item.ID, EntryID: item.EntryID, Title: item.Title, AuthorID: item.AuthorID, CreatedAt: item.CreatedAt})
	}
	return out, nil
}

func (s *Server) entryRevisions(w http.ResponseWriter, r *http.Request) {
	if s.entryIdentity(w, r, false) == nil {
		return
	}
	if revisionID := r.PathValue("revision"); revisionID != "" {
		item, err := s.entryRevision(r.Context(), r.PathValue("id"), revisionID)
		if err != nil {
			s.failure(w, r, err)
			return
		}
		jsonResponse(w, http.StatusOK, item)
		return
	}
	history, err := s.revisionHistory(r.Context(), r.PathValue("id"), pageNumber(r), adminPageSize(r, 20))
	if err != nil {
		s.failure(w, r, err)
		return
	}
	jsonResponse(w, http.StatusOK, history)
}

func (s *Server) entryRevision(ctx context.Context, entryID, revisionID string) (store.Revision, error) {
	if repo, ok := s.db.(store.RevisionRepository); ok {
		return repo.Revision(ctx, entryID, revisionID)
	}
	items, err := s.db.Revisions(ctx, entryID)
	if err != nil {
		return store.Revision{}, err
	}
	for _, item := range items {
		if item.ID == revisionID {
			return item, nil
		}
	}
	return store.Revision{}, store.ErrNotFound
}
