package web

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"runtime"
	"sort"
	"sync"
	"testing"
	"time"

	"github.com/hoshimoe/hoshiki/internal/store"
)

// This bounded integration test exercises pagination against a larger archive.
func TestConcurrentReadingArchive(t *testing.T) {
	if testing.Short() {
		t.Skip("larger archive integration test")
	}
	s, db, _ := fixture(t)
	ctx := context.Background()
	snapshot := store.Snapshot{Version: 1, Source: "synthetic-performance-v1", Checksum: "fixture-v1"}
	for i := range 1000 {
		id := store.LegacyID("perf", "entry", fmt.Sprint(i))
		snapshot.Entries = append(snapshot.Entries, store.Entry{ID: id, LegacyID: fmt.Sprint(i + 1), Kind: "post", Slug: fmt.Sprintf("post-%04d", i), Title: fmt.Sprintf("Synthetic article %d", i), Body: "# Synthetic article\n\nArchive paging and bounded concurrent reading.", Format: "markdown", Status: "published", Visibility: "public", PublishedAt: time.Date(2026, 1, 1, 0, 0, i, 0, time.UTC), CreatedAt: time.Now().UTC(), UpdatedAt: time.Now().UTC(), AllowComments: true, AllowFeed: true})
		for j := range 10 {
			snapshot.Comments = append(snapshot.Comments, store.Comment{ID: store.LegacyID("perf", "comment", fmt.Sprintf("%d-%d", i, j)), EntryID: id, AuthorName: "Synthetic reader", Body: "Synthetic test comment", Status: "published", CreatedAt: time.Now().UTC(), UpdatedAt: time.Now().UTC()})
		}
	}
	if _, err := db.ImportSnapshot(ctx, snapshot); err != nil {
		t.Fatal(err)
	}
	var mu sync.Mutex
	var samples []time.Duration
	var failures int
	round := func(count int) {
		var wg sync.WaitGroup
		for worker := range 20 {
			wg.Add(1)
			go func(worker int) {
				defer wg.Done()
				for i := range count {
					paths := []string{"/", "/archives/?page=20", "/posts/post-0500", "/feed/", "/sitemap.xml"}
					r := httptest.NewRequest(http.MethodGet, "http://localhost:26820"+paths[(worker+i)%len(paths)], nil)
					w := httptest.NewRecorder()
					start := time.Now()
					s.ServeHTTP(w, r)
					elapsed := time.Since(start)
					mu.Lock()
					samples = append(samples, elapsed)
					if w.Code != 200 {
						failures++
					}
					mu.Unlock()
				}
			}(worker)
		}
		wg.Wait()
	}
	round(1)
	sort.Slice(samples, func(i, j int) bool { return samples[i] < samples[j] })
	t.Logf("first round 20 readers p50=%v p95=%v", samples[len(samples)/2], samples[len(samples)*95/100])
	samples = nil
	round(10)
	sort.Slice(samples, func(i, j int) bool { return samples[i] < samples[j] })
	var memory runtime.MemStats
	runtime.ReadMemStats(&memory)
	t.Logf("warm archive entries=1000 comments=10000 readers=20 requests=%d p50=%v p95=%v heapMiB=%.1f failures=%d", len(samples), samples[len(samples)/2], samples[len(samples)*95/100], float64(memory.HeapAlloc)/(1<<20), failures)
	if failures != 0 {
		t.Fatalf("unexpected responses: %d", failures)
	}
}
