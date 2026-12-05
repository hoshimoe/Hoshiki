package render

import (
	"strings"
	"testing"
)

func TestNoticeHTMLRendersMarkdownBareCJKAndHTMLLinksSafely(t *testing.T) {
	tests := []struct {
		name      string
		source    string
		wantLinks []string
		wantText  []string
		forbid    []string
	}{
		{
			name:      "markdown relative and external links",
			source:    "請閱讀[隱私說明](/privacy)或造訪[狀態頁](https://status.example.test/live)。",
			wantLinks: []string{`href="/privacy"`, `href="https://status.example.test/live"`},
			wantText:  []string{"隱私說明", "狀態頁"},
		},
		{
			name:      "bare url adjacent to CJK text and punctuation",
			source:    "系統維護詳見https://example.test/status，更多說明：https://example.test/help?a=1&b=2（暫停五分鐘）。",
			wantLinks: []string{`href="https://example.test/status"`, `href="https://example.test/help?a=1&amp;b=2"`},
			wantText:  []string{"，更多說明：", "（暫停五分鐘）。"},
			forbid:    []string{`status，`, `b=2（`},
		},
		{
			name:      "bare url inside full-width parentheses",
			source:    "參考連結（https://example.test/docs/v1）請保存。",
			wantLinks: []string{`href="https://example.test/docs/v1"`},
			wantText:  []string{"參考連結（", "）請保存。"},
		},
		{
			name:      "balanced parentheses inside url preserved",
			source:    "詳見https://example.test/wiki/Go_(language)。",
			wantLinks: []string{`href="https://example.test/wiki/Go_(language)"`},
		},
		{
			name:      "explicit html anchor and angle autolink not double wrapped",
			source:    `查看 <a href="https://example.test/html">官方公告</a> 或 <https://example.test/auto>`,
			wantLinks: []string{`href="https://example.test/html"`, `href="https://example.test/auto"`},
			forbid:    []string{"&lt;https://example.test/auto&gt;"},
		},
		{
			name:     "code spans and fenced blocks stay literal",
			source:   "範例 `https://example.test/code` 與：\n\n```\nhttps://example.test/block\n```",
			wantText: []string{"<code>https://example.test/code</code>", "https://example.test/block"},
			forbid:   []string{`href="https://example.test/code"`, `href="https://example.test/block"`},
		},
		{
			name:   "javascript urls and scripts are stripped",
			source: `危險[點擊](javascript:alert(1))與<a href="javascript:alert(2)">連結</a><script>alert(3)</script>`,
			forbid: []string{"javascript:", "<script", "alert(3)"},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := string(NoticeHTML(tc.source))
			for _, want := range tc.wantLinks {
				if !strings.Contains(got, want) {
					t.Errorf("NoticeHTML(%q) = %q, missing link %q", tc.source, got, want)
				}
			}
			for _, want := range tc.wantText {
				if !strings.Contains(got, want) {
					t.Errorf("NoticeHTML(%q) = %q, missing text %q", tc.source, got, want)
				}
			}
			for _, bad := range tc.forbid {
				if strings.Contains(got, bad) {
					t.Errorf("NoticeHTML(%q) = %q, contains forbidden %q", tc.source, got, bad)
				}
			}
		})
	}
}
