package web

import (
	"bytes"
	"html/template"
	"time"

	"github.com/hoshimoe/hoshiki/internal/theme"
)

var managedPageTemplates = template.Must(template.New("managed-page-templates").Funcs(template.FuncMap{
	"date": func(t time.Time) string { return t.Format("2006.01.02") },
}).Parse(commonTemplate + pageTemplatesSource))

func renderManagedPageTemplate(selected theme.Theme, p *page) (template.HTML, error) {
	if p == nil || p.Entry == nil || p.Entry.Kind != "page" || p.Entry.PageTemplate == "" || !supportsPageTemplates(selected.Metadata()) {
		return "", nil
	}
	var out bytes.Buffer
	switch p.Entry.PageTemplate {
	case "wide", "landing":
		if err := pageTemplates.ExecuteTemplate(&out, "page-template."+p.Entry.PageTemplate, p.Entry); err != nil {
			return "", err
		}
	case "builtin-home", "builtin-archive", "builtin-friends", "builtin-about", "builtin-section":
		if err := managedPageTemplates.ExecuteTemplate(&out, "page-template."+p.Entry.PageTemplate, p); err != nil {
			return "", err
		}
	default:
		bundle, ok := selected.(*theme.TemplateTheme)
		if !ok {
			return "", nil
		}
		if found, err := bundle.RenderPageTemplate(&out, p.Entry.PageTemplate, p.Entry); err != nil || !found {
			return "", err
		}
	}
	return template.HTML(out.String()), nil
}
