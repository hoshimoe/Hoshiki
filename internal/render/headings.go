package render

import (
	"bytes"
	"net/url"
	"strconv"
	"strings"
	"unicode"

	"golang.org/x/net/html"
	"golang.org/x/net/html/atom"
)

func headingLinks(source string) string {
	nodes, err := html.ParseFragment(strings.NewReader(source), &html.Node{Type: html.ElementNode, Data: "div", DataAtom: atom.Div})
	if err != nil {
		return source
	}
	claimed := map[string]bool{
		"main": true, "journal": true, "friends": true, "comments": true,
		"comment-list": true, "comment-form": true, "comment-body": true, "reply-status": true,
		"editor": true, "revisions": true, "cover-preview": true, "media-library": true,
		"admin-app": true, "admin-gate": true, "hk-main": true, "logout": true,
		"save-status": true, "preview-content": true, "role-manager": true, "moderation": true,
	}
	used := make(map[string]bool, len(claimed))
	for id := range claimed {
		used[id] = true
	}
	var collect func(*html.Node)
	collect = func(node *html.Node) {
		for _, attribute := range node.Attr {
			if attribute.Key == "id" {
				used[attribute.Val] = true
			}
		}
		for child := node.FirstChild; child != nil; child = child.NextSibling {
			collect(child)
		}
	}
	for _, node := range nodes {
		collect(node)
	}
	codeBudget, codeBlocks := 128<<10, 0
	var visit func(*html.Node)
	visit = func(node *html.Node) {
		if node.DataAtom == atom.Img {
			src := ""
			hasReferrer := false
			for _, attribute := range node.Attr {
				if attribute.Key == "src" {
					src = strings.TrimSpace(strings.ToLower(attribute.Val))
				} else if attribute.Key == "referrerpolicy" {
					hasReferrer = true
				}
			}
			if !hasReferrer && (strings.HasPrefix(src, "http://") || strings.HasPrefix(src, "https://")) {
				node.Attr = append(node.Attr, html.Attribute{Key: "referrerpolicy", Val: "no-referrer"})
			}
		}
		if node.DataAtom == atom.Pre {
			if codeBudget > 0 && codeBlocks < 32 {
				codeBudget -= highlightCode(node, codeBudget)
				codeBlocks++
			}
			return
		}
		if node.Type == html.ElementNode && len(node.Data) == 2 && node.Data[0] == 'h' && node.Data[1] >= '1' && node.Data[1] <= '6' {
			id := ""
			idIndex := -1
			for index, attribute := range node.Attr {
				if attribute.Key == "id" {
					id = attribute.Val
					idIndex = index
				}
			}
			if id == "" || claimed[id] {
				var text strings.Builder
				var readText func(*html.Node)
				readText = func(n *html.Node) {
					if n.Type == html.TextNode {
						text.WriteString(n.Data)
					}
					for c := n.FirstChild; c != nil; c = c.NextSibling {
						readText(c)
					}
				}
				readText(node)
				var slug []rune
				for _, r := range strings.ToLower(text.String()) {
					if unicode.IsLetter(r) || unicode.IsDigit(r) || r == '_' || r == '-' {
						slug = append(slug, r)
					} else if unicode.IsSpace(r) && len(slug) > 0 && slug[len(slug)-1] != '-' {
						slug = append(slug, '-')
					}
					if len(slug) >= 100 {
						break
					}
				}
				base := strings.Trim(string(slug), "-")
				if base == "" {
					base = "section"
				}
				id = base
				for index := 2; used[id]; index++ {
					id = base + "-" + strconv.Itoa(index)
				}
				if idIndex >= 0 {
					node.Attr[idIndex].Val = id
				} else {
					node.Attr = append(node.Attr, html.Attribute{Key: "id", Val: id})
				}
				used[id] = true
			}
			claimed[id] = true
			linkHeading(node, id)
		}
		for child := node.FirstChild; child != nil; child = child.NextSibling {
			visit(child)
		}
	}
	var output bytes.Buffer
	for _, node := range nodes {
		visit(node)
		if err := html.Render(&output, node); err != nil {
			return source
		}
	}
	return output.String()
}

// Link the heading's existing contents without flattening emphasis, code or
// images. An author-provided link keeps its original destination and semantics;
// that heading receives a separate, labelled fragment link instead.
func linkHeading(heading *html.Node, id string) {
	for parent := heading.Parent; parent != nil; parent = parent.Parent {
		if parent.Type == html.ElementNode && parent.DataAtom == atom.A {
			return // A heading already inside an author link cannot contain another link.
		}
	}
	linked, labelled := false, false
	var inspect func(*html.Node)
	inspect = func(node *html.Node) {
		if node.Type == html.ElementNode && node.DataAtom == atom.A {
			linked = true
		}
		if node.Type == html.TextNode && strings.TrimSpace(node.Data) != "" {
			labelled = true
		}
		if node.DataAtom == atom.Img {
			for _, attr := range node.Attr {
				if attr.Key == "alt" && strings.TrimSpace(attr.Val) != "" {
					labelled = true
				}
			}
		}
		for child := node.FirstChild; child != nil; child = child.NextSibling {
			inspect(child)
		}
	}
	inspect(heading)
	anchor := &html.Node{Type: html.ElementNode, Data: "a", DataAtom: atom.A, Attr: []html.Attribute{
		{Key: "href", Val: (&url.URL{Fragment: id}).String()},
	}}
	if linked || !labelled {
		anchor.Attr = append(anchor.Attr, html.Attribute{Key: "class", Val: "heading-permalink"}, html.Attribute{Key: "aria-label", Val: "此段連結"})
		anchor.AppendChild(&html.Node{Type: html.TextNode, Data: "#"})
	} else {
		anchor.Attr = append(anchor.Attr, html.Attribute{Key: "class", Val: "heading-text-link"})
		for heading.FirstChild != nil {
			child := heading.FirstChild
			heading.RemoveChild(child)
			anchor.AppendChild(child)
		}
		// Keep the familiar # clickable as part of the same native link, without
		// adding a second keyboard stop or changing its accessible name.
		marker := &html.Node{Type: html.ElementNode, Data: "span", DataAtom: atom.Span, Attr: []html.Attribute{
			{Key: "class", Val: "heading-permalink"}, {Key: "aria-hidden", Val: "true"},
		}}
		marker.AppendChild(&html.Node{Type: html.TextNode, Data: "#"})
		anchor.AppendChild(marker)
	}
	heading.AppendChild(anchor)
}
