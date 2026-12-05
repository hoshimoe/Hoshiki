package web

import (
	"context"
	"net/http"
	"strconv"
	"strings"

	"github.com/hoshimoe/hoshiki/internal/store"
)

type commentPagination struct {
	Items                        []store.Comment
	Total, Page, PageSize, Pages int
}

// The snapshot applies entry visibility, moderation, ownership redaction and
// avatar consent before any grouping or anchor lookup. Storage row pagination
// and complete public exports retain their independent semantics.
func (s *Server) resolveCommentPage(ctx context.Context, entryID, memberID string, page, limit int, order, anchor string) (commentPagination, error) {
	all, err := s.db.PublicCommentSnapshot(ctx, entryID, memberID, order)
	if err != nil {
		return commentPagination{}, err
	}
	ordered := store.OrderCommentThreads(all, order)
	byID := make(map[string]store.Comment, len(ordered))
	for _, row := range ordered {
		byID[row.ID] = row
	}
	resolved := make(map[string]string, len(ordered))
	groups := make(map[string][]store.Comment)
	roots := []string{}
	for _, row := range ordered {
		root := commentThreadRoot(row.ID, byID, resolved)
		if _, exists := groups[root]; !exists {
			roots = append(roots, root)
		}
		groups[root] = append(groups[root], row)
	}
	result := commentPagination{Items: []store.Comment{}, Total: len(roots), Page: 1, PageSize: limit, Pages: 1}
	if limit == 0 {
		result.Items = ordered
		return result, nil
	}
	if limit < 1 || limit > 100 {
		limit = store.DefaultReadingPolicy(7).CommentPageSize
		result.PageSize = limit
	}
	if len(roots) > 0 {
		result.Pages = 1 + (len(roots)-1)/limit
	}
	page = max(1, min(page, result.Pages))
	if anchor != "" {
		rootIndex := make(map[string]int, len(roots))
		for index, root := range roots {
			rootIndex[root] = index
		}
		candidates := []string{anchor}
		if trimmed, ok := strings.CutPrefix(anchor, "comment-"); ok {
			candidates = append(candidates, trimmed)
		}
		found := false
		for _, candidate := range candidates {
			if _, exists := byID[candidate]; exists {
				page = rootIndex[resolved[candidate]]/limit + 1
				found = true
				break
			}
		}
		if !found {
			for _, row := range ordered {
				for _, candidate := range candidates {
					if row.LegacyID != "" && row.LegacyID == candidate {
						page = rootIndex[resolved[row.ID]]/limit + 1
						found = true
						break
					}
				}
				if found {
					break
				}
			}
		}
	}
	result.Page = page
	// Clamp before multiplying: this offset cannot exceed len(roots), even
	// when the requested page came from an overflowing decimal query.
	start := (page - 1) * limit
	end := start + min(limit, len(roots)-start)
	for _, root := range roots[start:end] {
		result.Items = append(result.Items, groups[root]...)
	}
	return result, nil
}

// Match OrderCommentThreads' orphan/cycle fallback instead of treating every
// depth-zero row in a malformed cycle as a separate top-level thread.
func commentThreadRoot(id string, byID map[string]store.Comment, resolved map[string]string) string {
	path := []string{}
	seen := map[string]int{}
	current, root := id, id
	for {
		if known, ok := resolved[current]; ok {
			root = known
			break
		}
		if start, cycle := seen[current]; cycle {
			root = current
			for _, item := range path[start:] {
				root = min(root, item)
			}
			break
		}
		seen[current] = len(path)
		path = append(path, current)
		row := byID[current]
		if _, exists := byID[row.ParentID]; row.ParentID == "" || !exists {
			root = current
			break
		}
		current = row.ParentID
	}
	for _, item := range path {
		resolved[item] = root
	}
	return root
}

func (s *Server) commentPage(ctx context.Context, entryID, memberID string, page, limit int, order string) ([]store.Comment, int, error) {
	result, err := s.resolveCommentPage(ctx, entryID, memberID, page, limit, order, "")
	if limit == 0 {
		return result.Items, len(result.Items), err
	}
	return result.Items, result.Total, err
}

func commentPageNumber(value string) int {
	if value == "" {
		return 1
	}
	for _, digit := range value {
		if digit < '0' || digit > '9' {
			return 1
		}
	}
	n, err := strconv.ParseUint(value, 10, 64)
	maxInt := int(^uint(0) >> 1)
	if err != nil || n > uint64(maxInt) {
		return maxInt
	}
	return max(1, int(n))
}

func commentPageURL(r *http.Request, page int, order string) string {
	values := r.URL.Query()
	values.Set("comment_page", strconv.Itoa(page))
	values.Set("order", order)
	values.Del("anchor")
	return r.URL.Path + "?" + values.Encode() + "#comments"
}
