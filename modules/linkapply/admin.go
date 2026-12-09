package linkapply

import (
	_ "embed"

	"github.com/hoshimoe/hoshiki/adminui"
)

//go:embed admin/views.gohtml
var adminTemplates string

//go:embed admin/admin-linkapply.js
var adminScript []byte

//go:embed admin/admin-linkapply.css
var adminStyles []byte

func Administration() *adminui.Contribution {
	return &adminui.Contribution{
		Templates: adminTemplates,
		Assets: []adminui.Asset{
			{Name: "admin-linkapply.js", Data: append([]byte(nil), adminScript...)},
			{Name: "admin-linkapply.css", Data: append([]byte(nil), adminStyles...)},
		},
		Sections: []adminui.Section{{
			ID:          "linkapply",
			Label:       "友鏈申請",
			Description: "自助申請記錄、自動回鏈驗證與抓取代理",
			Order:       42,
			Views: []adminui.View{
				{ID: "applications", Label: "申請記錄", Permissions: []string{"links.manage"}, Template: "module.linkapply.applications"},
				{ID: "settings", Label: "申請與代理設定", Permissions: []string{"settings.manage"}, Template: "module.linkapply.settings"},
			},
			Scripts: []string{"admin-linkapply.js"},
			Styles:  []string{"admin-linkapply.css"},
		}},
	}
}
