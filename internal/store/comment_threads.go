package store

import "sort"

// OrderCommentThreads sorts only root comments by the selected direction.
// Every thread keeps its root first, followed by all replies in chronological
// order, including replies across different branches.
func OrderCommentThreads(items []Comment, order string) []Comment {
	byID := make(map[string]Comment, len(items))
	for _, item := range items {
		if _, exists := byID[item.ID]; !exists {
			byID[item.ID] = item
		}
	}
	type ranked struct {
		item  Comment
		depth int
	}
	groups := make(map[string][]ranked)
	roots := make(map[string]Comment)
	for _, item := range byID {
		ancestor := item
		path := []string{}
		seen := map[string]int{}
		depth := 0
		for {
			if start, cycle := seen[ancestor.ID]; cycle {
				rootID := ancestor.ID
				for _, id := range path[start:] {
					if id < rootID {
						rootID = id
					}
				}
				ancestor, depth = byID[rootID], 0
				break
			}
			seen[ancestor.ID] = len(path)
			path = append(path, ancestor.ID)
			parent, exists := byID[ancestor.ParentID]
			if ancestor.ParentID == "" || !exists {
				break
			}
			ancestor = parent
			depth++
		}
		roots[ancestor.ID] = ancestor
		groups[ancestor.ID] = append(groups[ancestor.ID], ranked{item, depth})
	}
	chronological := func(a, b Comment) bool {
		if a.CreatedAt.Equal(b.CreatedAt) {
			return a.ID < b.ID
		}
		return a.CreatedAt.Before(b.CreatedAt)
	}
	orderedRoots := make([]Comment, 0, len(roots))
	for _, root := range roots {
		orderedRoots = append(orderedRoots, root)
	}
	sort.Slice(orderedRoots, func(i, j int) bool {
		if order == "newest" {
			return chronological(orderedRoots[j], orderedRoots[i])
		}
		return chronological(orderedRoots[i], orderedRoots[j])
	})
	result := make([]Comment, 0, len(byID))
	for _, root := range orderedRoots {
		root.ThreadDepth = 0
		result = append(result, root)
		replies := groups[root.ID]
		sort.Slice(replies, func(i, j int) bool {
			a, b := replies[i], replies[j]
			if a.item.CreatedAt.Equal(b.item.CreatedAt) && a.depth != b.depth {
				return a.depth < b.depth
			}
			return chronological(a.item, b.item)
		})
		for _, reply := range replies {
			if reply.item.ID != root.ID {
				reply.item.ThreadDepth = reply.depth
				result = append(result, reply.item)
			}
		}
	}
	return result
}
