package notices

import (
	_ "embed"

	"github.com/hoshimoe/hoshiki/adminui"
)

//go:embed admin/views.gohtml
var adminTemplates string

//go:embed admin/admin-notices.js
var adminScript []byte

//go:embed admin/admin-notices.css
var adminStyles []byte

func Administration() *adminui.Contribution {
	return &adminui.Contribution{
		Templates: adminTemplates,
		Assets: []adminui.Asset{
			{Name: "admin-notices.js", Data: append([]byte(nil), adminScript...)},
			{Name: "admin-notices.css", Data: append([]byte(nil), adminStyles...)},
		},
		Sections: []adminui.Section{{
			ID:          "notices",
			Label:       "通知公告",
			Description: "橫幅、首屏與全熒幕確認公告",
			Order:       45,
			Permissions: []string{"settings.manage"},
			Views: []adminui.View{
				{ID: "list", Label: "公告列表", Permissions: []string{"settings.manage"}, Template: "module.notices.list"},
			},
			Scripts: []string{"admin-notices.js"},
			Styles:  []string{"admin-notices.css"},
		}},
	}
}
