package render

import (
	"net/url"
	"path"
	"regexp"
	"strings"

	htmltoken "golang.org/x/net/html"
)

var mediaPath = regexp.MustCompile(`^/media/([a-f0-9]{32})(?:/|$)`)

// Media lists the library files that readers of the rendered text see or can
// open, once each. Code samples that merely spell an address are not among
// them. host is the site's own; files at other hosts are left out. An address
// relative to the entry counts from the root, where its leading "../" leads.
func (r Renderer) Media(source, format, host string) []string {
	if !strings.Contains(source, "media/") {
		return nil // most entries; saves rendering them
	}
	var ids []string
	seen := map[string]bool{}
	tokens := htmltoken.NewTokenizer(strings.NewReader(string(r.HTML(source, format))))
	for {
		kind := tokens.Next()
		if kind == htmltoken.ErrorToken {
			return ids
		}
		if kind != htmltoken.StartTagToken && kind != htmltoken.SelfClosingTagToken {
			continue
		}
		for _, attribute := range tokens.Token().Attr {
			if attribute.Key != "src" && attribute.Key != "href" {
				continue
			}
			u, err := url.Parse(attribute.Val)
			if err != nil || u.Host != "" && !strings.EqualFold(u.Host, host) {
				continue
			}
			if match := mediaPath.FindStringSubmatch(path.Clean("/" + u.Path)); match != nil && !seen[match[1]] {
				seen[match[1]] = true
				ids = append(ids, match[1])
			}
		}
	}
}
