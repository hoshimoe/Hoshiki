package friends

import (
	_ "embed"

	"github.com/hoshimoe/hoshiki/adminui"
)

//go:embed admin/views.gohtml
var adminTemplates string

//go:embed admin/admin-links.js
var adminScript []byte

// Administration is the same public contribution contract available to
// separately developed modules. The legacy links routes remain stable.
func Administration() *adminui.Contribution {
	return &adminui.Contribution{
		Templates: adminTemplates,
		Assets:    []adminui.Asset{{Name: "admin-links.js", Data: append([]byte(nil), adminScript...)}},
		Sections: []adminui.Section{{ID: "links", Label: "友情鏈接", Description: "友人帳鏈接與顯示方式", Order: 40,
			Views: []adminui.View{
				{ID: "list", Label: "鏈接", Permissions: []string{"links.manage"}, Template: "module.friends.list"},
				{ID: "settings", Label: "友人帳設定", Permissions: []string{"settings.manage"}, Template: "module.friends.settings"},
			}, Scripts: []string{"admin-links.js"},
		}},
	}
}
