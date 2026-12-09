package web

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/hoshimoe/hoshiki/internal/store"
)

func TestLegacyCommentHTMLHasSafeTextFallbackAndComposerHome(t *testing.T) {
	s, db, _ := fixture(t)
	e, err := db.CreateEntry(t.Context(), "owner", store.EntryInput{Slug: "legacy-comments", Title: "Legacy comments", Body: "Article", Visibility: "public", AllowComments: true}, store.ID())
	if err != nil {
		t.Fatal(err)
	}
	e, err = db.PublishEntry(t.Context(), "owner", e.ID, e.Revision, store.ID())
	if err != nil {
		t.Fatal(err)
	}
	c, err := db.AddComment(t.Context(), "reader", store.CommentInput{EntryID: e.ID, AuthorName: "讀者", Body: "placeholder"}, store.ID())
	if err != nil {
		t.Fatal(err)
	}
	if _, err = db.DB().Exec("UPDATE comments SET body=?,legacy_id='42' WHERE id=?", "First\r\nSecond\r\n\r\n\r\n<img src=x onerror=alert(1)>", c.ID); err != nil {
		t.Fatal(err)
	}
	w := request(s, "GET", "/posts/legacy-comments", "")
	for _, marker := range []string{`class="comment-body"`, "First\nSecond\n\n&lt;img", `class="comment-avatar-initial">讀`, `data-comment-composer-home`, `data-comment-composer`, `data-parent="` + c.ID + `"`, `/assets/comments.css`} {
		if w.Code != 200 || !strings.Contains(w.Body.String(), marker) {
			t.Fatalf("missing safe comment presentation %q: %d", marker, w.Code)
		}
	}
	if strings.Contains(w.Body.String(), `<img src=x`) || strings.Contains(w.Body.String(), "gravatar.com/avatar/") {
		t.Fatal("legacy content or ineligible avatar escaped consent boundary")
	}
}

func TestFormatCommentTimeExactAndRelativeDays(t *testing.T) {
	loc, err := time.LoadLocation("Asia/Taipei")
	if err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 12, 10, 9, 30, 0, 0, loc)
	zhUI := buildUIMessages("zh-Hant", nil)
	enUI := buildUIMessages("en", nil)

	// Exact mode shows full YYYY.MM.DD HH:MM and RFC3339 datetime.
	created := time.Date(2026, 12, 7, 23, 45, 0, 0, loc)
	label, attr := formatCommentTime(created, now, loc, true, zhUI)
	if label != "2026.12.07 23:45" || attr != "2026-12-07T23:45:00+08:00" {
		t.Fatalf("exact format = (%q, %q)", label, attr)
	}

	// Non-exact mode shows days ago only and date-only datetime (no clock time!).
	cases := []struct {
		name      string
		created   time.Time
		ui        map[string]string
		wantLabel string
		wantAttr  string
	}{
		{"today-zh", time.Date(2026, 12, 10, 0, 5, 0, 0, loc), zhUI, "今天", "2026-12-10"},
		{"today-en", time.Date(2026, 12, 10, 0, 5, 0, 0, loc), enUI, "Today", "2026-12-10"},
		{"one-day-zh", time.Date(2026, 12, 9, 23, 59, 0, 0, loc), zhUI, "1 天前", "2026-12-09"},
		{"one-day-en", time.Date(2026, 12, 9, 23, 59, 0, 0, loc), enUI, "1 day ago", "2026-12-09"},
		{"three-days-zh", created, zhUI, "3 天前", "2026-12-07"},
		{"three-days-en", created, enUI, "3 days ago", "2026-12-07"},
		{"future-clamped", time.Date(2026, 12, 11, 1, 0, 0, 0, loc), zhUI, "今天", "2026-12-11"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			gotLabel, gotAttr := formatCommentTime(tc.created, now, loc, false, tc.ui)
			if gotLabel != tc.wantLabel || gotAttr != tc.wantAttr {
				t.Fatalf("got (%q, %q), want (%q, %q)", gotLabel, gotAttr, tc.wantLabel, tc.wantAttr)
			}
			if strings.Contains(gotLabel, ":") || strings.Contains(gotAttr, "T") {
				t.Fatalf("non-exact time leaked clock time: label=%q attr=%q", gotLabel, gotAttr)
			}
		})
	}
}

func TestPublicCommentRelativeDaysAndAutoLinksWithExternalHintToggle(t *testing.T) {
	s, db, _ := fixture(t)
	e, err := db.CreateEntry(t.Context(), "owner", store.EntryInput{Slug: "link-and-days", Title: "Link and Days", Body: "Article", Visibility: "public", AllowComments: true}, store.ID())
	if err != nil {
		t.Fatal(err)
	}
	e, err = db.PublishEntry(t.Context(), "owner", e.ID, e.Revision, store.ID())
	if err != nil {
		t.Fatal(err)
	}

	// Allow links in comments and post a comment containing:
	// - external https URL with CJK punctuation
	// - external Wikipedia URL with balanced parentheses
	// - same-origin internal URL
	// - www. bare URL
	// - phishing userinfo URL & javascript: pseudo-URL (must NOT be linkified!)
	allowLinks := true
	if _, err := db.SetSecurityPolicy(t.Context(), "owner", store.SecurityPolicyPatch{AllowCommentLinks: &allowLinks}, store.ID()); err != nil {
		t.Fatal(err)
	}
	bodyText := "看外部 https://example.org/hello。還有 (https://en.wikipedia.org/wiki/Go_(language))，站內 " + s.cfg.PublicURL + "/about，以及 www.hoshivel.com/docs，忽略 https://trusted.com@evil.com 與 javascript:alert(1)"
	c, err := db.AddComment(t.Context(), "reader", store.CommentInput{EntryID: e.ID, AuthorName: "訪客", Body: bodyText}, store.ID())
	if err != nil {
		t.Fatal(err)
	}
	// Backdate comment by 5 days so relative day rendering is deterministic.
	fiveDaysAgo := time.Now().UTC().AddDate(0, 0, -5).Format(time.RFC3339Nano)
	if _, err := db.DB().Exec("UPDATE comments SET created_at=?, updated_at=? WHERE id=?", fiveDaysAgo, fiveDaysAgo, c.ID); err != nil {
		t.Fatal(err)
	}

	// Enable public comment time, disable exact time, enable external link hint.
	showTime, exactTime, extHint := true, false, true
	if _, err := db.SetReadingPolicy(t.Context(), "owner", store.ReadingPolicyPatch{
		ShowCommentTime:         &showTime,
		ShowExactCommentTime:    &exactTime,
		CommentExternalLinkHint: &extHint,
	}, store.ID(), 7); err != nil {
		t.Fatal(err)
	}

	pageRes := request(s, http.MethodGet, "/posts/link-and-days", "")
	if pageRes.Code != http.StatusOK {
		t.Fatalf("GET /posts/link-and-days = %d", pageRes.Code)
	}
	html := pageRes.Body.String()
	_, commentSection, ok := strings.Cut(html, `id="comment-list"`)
	if !ok {
		t.Fatal("comment-list missing")
	}

	// Non-exact time renders relative days only and date-only datetime attribute.
	if !strings.Contains(commentSection, "天前</time>") {
		t.Fatalf("expected relative days label in comment HTML: %s", commentSection)
	}
	if strings.Contains(commentSection, `datetime="2026-`) && strings.Contains(commentSection, "T") {
		// Check specifically the comment's <time> tag does not contain a T clock component.
		if _, afterTime, found := strings.Cut(commentSection, `<time datetime="`); found {
			attrVal, _, _ := strings.Cut(afterTime, `"`)
			if strings.Contains(attrVal, "T") || strings.Contains(attrVal, ":") {
				t.Fatalf("non-exact comment <time> leaked clock time: %q", attrVal)
			}
		}
	}

	// Auto-linked URLs + external hover hint enabled.
	for _, want := range []string{
		`class="comment-link comment-link--external" href="https://example.org/hello"`,
		`data-external-hint="外部連結 · example.org（請留意連結安全）"`,
		`href="https://en.wikipedia.org/wiki/Go_%28language%29"`,
		`>https://en.wikipedia.org/wiki/Go_(language)</a>)`,
		`href="https://www.hoshivel.com/docs"`,
		`class="comment-link" href="` + s.cfg.PublicURL + `/about" rel="ugc"`,
	} {
		if !strings.Contains(commentSection, want) {
			t.Fatalf("missing expected link markup %q in:\n%s", want, commentSection)
		}
	}
	// Internal link must NOT receive external hint; phishing/javascript URLs must NOT be linked.
	if strings.Contains(commentSection, `href="`+s.cfg.PublicURL+`/about" rel="ugc" data-external-hint`) {
		t.Fatal("same-origin internal link must not receive external hover hint")
	}
	if strings.Contains(commentSection, `href="https://trusted.com@evil.com"`) || strings.Contains(commentSection, `href="javascript:`) {
		t.Fatal("unsafe or userinfo URL must never be auto-linked")
	}

	// Check JSON API matches SSR (including ?lang=en localization!).
	apiRes := request(s, http.MethodGet, "/api/v1/entries/"+e.ID+"/comments?snapshot=1&lang=en", "")
	if apiRes.Code != http.StatusOK {
		t.Fatalf("GET comments API = %d", apiRes.Code)
	}
	var payload struct {
		Items []publicComment `json:"items"`
	}
	if err := json.Unmarshal(apiRes.Body.Bytes(), &payload); err != nil || len(payload.Items) != 1 {
		t.Fatalf("decode comments API: %v %s", err, apiRes.Body.String())
	}
	item := payload.Items[0]
	if !strings.HasSuffix(item.DisplayTime, "days ago") || strings.Contains(item.DisplayDateTime, "T") {
		t.Fatalf("expected English relative days & date-only datetime, got (%q, %q)", item.DisplayTime, item.DisplayDateTime)
	}
	foundExtHint := false
	for _, part := range item.BodyParts {
		if part.Link != nil && part.Link.Host == "example.org" && part.Link.Hint == "External link · example.org" {
			foundExtHint = true
		}
	}
	if !foundExtHint {
		t.Fatalf("expected localized English external link hint in API body_parts: %+v", item.BodyParts)
	}

	// Now disable external link hover hint -> links stay clickable, data-external-hint disappears!
	extHint = false
	if _, err := db.SetReadingPolicy(t.Context(), "owner", store.ReadingPolicyPatch{CommentExternalLinkHint: &extHint}, store.ID(), 7); err != nil {
		t.Fatal(err)
	}
	noHintRes := request(s, http.MethodGet, "/posts/link-and-days", "")
	if noHintRes.Code != http.StatusOK {
		t.Fatalf("GET without hint = %d", noHintRes.Code)
	}
	_, noHintComments, _ := strings.Cut(noHintRes.Body.String(), `id="comment-list"`)
	if !strings.Contains(noHintComments, `href="https://example.org/hello"`) {
		t.Fatal("auto-link must remain clickable when hover hint is disabled")
	}
	if strings.Contains(noHintComments, `data-external-hint=`) {
		t.Fatal("external hover hint attribute must be omitted when disabled in admin settings")
	}
}
