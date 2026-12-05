package web

import (
	"bytes"
	"context"
	"html/template"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/hoshimoe/hoshiki/internal/render"
	"github.com/hoshimoe/hoshiki/modules/notices"
	"golang.org/x/net/html"
)

func (s *Server) applySiteNotices(ctx context.Context, reqPath string, p *page) error {
	if s.noticesRepo == nil {
		return nil
	}
	if p.View == "admin" || p.View == "notification" || strings.HasPrefix(reqPath, "/admin") || strings.HasPrefix(reqPath, "/login") || strings.HasPrefix(reqPath, "/auth/") || strings.HasPrefix(reqPath, "/notifications/") {
		return nil
	}
	items, err := s.noticesRepo.ActiveNotices(ctx, time.Now().UTC())
	if err != nil {
		return err
	}
	if len(items) == 0 {
		return nil
	}
	isHome := p.View == "home" || reqPath == "/"
	currentNormalized := normalizeNoticePath(reqPath)
	for _, item := range items {
		if !item.MatchesPath(reqPath, isHome) {
			continue
		}
		rendered := render.NoticeHTML(item.Body)
		if rendered != "" {
			rendered, err = s.contentEmotes(ctx, rendered)
			if err != nil {
				return err
			}
			rendered = decorateNoticeLinks(rendered, s.cfg.PublicURL, p.ExternalNewTab)
		}
		// Prevent a blocking fullscreen notice from trapping visitors on the
		// very same-site page linked inside the notice itself.
		if item.Kind == notices.KindFullscreen && currentNormalized != "/" {
			linked := extractNoticeInternalPaths(rendered, item.ActionURL, s.cfg.PublicURL)
			if slices.Contains(linked, currentNormalized) {
				continue
			}
		}
		view := siteNoticeView{
			ID:             item.ID,
			AckVersion:     item.AckVersion,
			Kind:           item.Kind,
			Tone:           item.Tone,
			Title:          item.Title,
			HTML:           rendered,
			ActionLabel:    item.ActionLabel,
			ActionURL:      item.ActionURL,
			ActionExternal: isExternalNoticeURL(item.ActionURL, s.cfg.PublicURL),
			ConfirmLabel:   item.ConfirmLabel,
			Dismissible:    item.Dismissible,
		}
		switch item.Kind {
		case notices.KindBanner:
			p.BannerNotices = append(p.BannerNotices, view)
		case notices.KindHero:
			p.HeroNotices = append(p.HeroNotices, view)
		case notices.KindFullscreen:
			p.FullscreenNotices = append(p.FullscreenNotices, view)
		}
	}
	return nil
}

func normalizeNoticePath(raw string) string {
	if raw == "" {
		return "/"
	}
	if raw != "/" {
		raw = strings.TrimRight(raw, "/")
	}
	if raw == "" {
		return "/"
	}
	return raw
}

func isExternalNoticeURL(target, origin string) bool {
	if target == "" || strings.HasPrefix(target, "/") {
		return false
	}
	base, err := url.Parse(origin)
	if err != nil {
		return false
	}
	dest, err := base.Parse(target)
	if err != nil || (dest.Scheme != "http" && dest.Scheme != "https") {
		return false
	}
	return !(dest.Scheme == base.Scheme && strings.EqualFold(dest.Host, base.Host))
}

// decorateNoticeLinks ensures external links always carry rel="noopener noreferrer",
// and adds target="_blank" when openNewTab is true.
func decorateNoticeLinks(body template.HTML, origin string, openNewTab bool) template.HTML {
	if openNewTab {
		return externalLinks(body, origin)
	}
	if !strings.Contains(string(body), "<a ") {
		return body
	}
	base, err := url.Parse(origin)
	if err != nil {
		return body
	}
	tokens := html.NewTokenizer(strings.NewReader(string(body)))
	var result bytes.Buffer
	for kind := tokens.Next(); kind != html.ErrorToken; kind = tokens.Next() {
		if kind != html.StartTagToken {
			result.Write(tokens.Raw())
			continue
		}
		token := tokens.Token()
		if token.Data != "a" {
			result.Write(tokens.Raw())
			continue
		}
		var dest *url.URL
		var rel []string
		for _, attr := range token.Attr {
			if attr.Key == "href" {
				dest, _ = base.Parse(attr.Val)
			}
			if attr.Key == "rel" {
				rel = strings.Fields(attr.Val)
			}
		}
		if dest == nil || (dest.Scheme != "http" && dest.Scheme != "https") || (dest.Scheme == base.Scheme && strings.EqualFold(dest.Host, base.Host)) {
			result.Write(tokens.Raw())
			continue
		}
		for _, protection := range []string{"noopener", "noreferrer"} {
			if !slices.Contains(rel, protection) {
				rel = append(rel, protection)
			}
		}
		token.Attr = slices.DeleteFunc(token.Attr, func(attr html.Attribute) bool {
			return attr.Key == "rel"
		})
		token.Attr = append(token.Attr, html.Attribute{Key: "rel", Val: strings.Join(rel, " ")})
		result.WriteString(token.String())
	}
	return template.HTML(result.String())
}

func extractNoticeInternalPaths(body template.HTML, actionURL, origin string) []string {
	base, err := url.Parse(origin)
	if err != nil {
		base = &url.URL{}
	}
	out := []string{}
	add := func(href string) {
		if href == "" {
			return
		}
		dest, err := base.Parse(href)
		if err != nil {
			return
		}
		if dest.Host != "" && base.Host != "" && !strings.EqualFold(dest.Host, base.Host) {
			return
		}
		if dest.Scheme != "" && dest.Scheme != "http" && dest.Scheme != "https" {
			return
		}
		p := normalizeNoticePath(dest.Path)
		if p != "/" && !slices.Contains(out, p) {
			out = append(out, p)
		}
	}
	add(actionURL)
	if strings.Contains(string(body), "<a ") {
		tokens := html.NewTokenizer(strings.NewReader(string(body)))
		for kind := tokens.Next(); kind != html.ErrorToken; kind = tokens.Next() {
			if kind != html.StartTagToken {
				continue
			}
			token := tokens.Token()
			if token.Data != "a" {
				continue
			}
			for _, attr := range token.Attr {
				if attr.Key == "href" {
					add(attr.Val)
					break
				}
			}
		}
	}
	return out
}
