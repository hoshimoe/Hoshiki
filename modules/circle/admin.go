package circle

import (
	_ "embed"

	"github.com/hoshimoe/hoshiki/adminui"
)

//go:embed admin/views.gohtml
var adminTemplates string

//go:embed admin/admin-circle.js
var adminScript []byte

//go:embed admin/admin-circle.css
var adminStyles []byte

func Administration() *adminui.Contribution {
	return &adminui.Contribution{
		Templates: adminTemplates,
		Assets: []adminui.Asset{
			{Name: "admin-circle.js", Data: append([]byte(nil), adminScript...)},
			{Name: "admin-circle.css", Data: append([]byte(nil), adminStyles...)},
		},
		Sections: []adminui.Section{{
			ID:          "circle",
			Label:       "朋友圈",
			Description: "友鏈 RSS 聚合、Hoshiki Bot 協議與定時拉取",
			Order:       43,
			Views: []adminui.View{
				{ID: "sources", Label: "訂閱來源", Permissions: []string{"links.manage"}, Template: "module.circle.sources"},
				{ID: "items", Label: "聚合文章", Permissions: []string{"links.manage"}, Template: "module.circle.items"},
				{ID: "settings", Label: "抓取與代理設定", Permissions: []string{"settings.manage"}, Template: "module.circle.settings"},
			},
			Scripts: []string{"admin-circle.js"},
			Styles:  []string{"admin-circle.css"},
		}},
	}
}
