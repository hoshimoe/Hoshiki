package modules

import (
	"github.com/hoshimoe/hoshiki/moduleapi"
	"github.com/hoshimoe/hoshiki/modules/circle"
	"github.com/hoshimoe/hoshiki/modules/friends"
	"github.com/hoshimoe/hoshiki/modules/linkapply"
	"github.com/hoshimoe/hoshiki/modules/notices"
)

func Builtins() []Registration {
	return []Registration{
		{Manifest: Manifest{ID: "friends", Name: "友情鏈接", Version: "1.2.0", Data: friends.Definition()}, Operations: friends.Operations(), Events: &moduleapi.Access{Admin: true, Permission: "links.manage"}, Admin: friends.Administration()},
		{Manifest: Manifest{ID: linkapply.ModuleID, Name: "自助友鏈申請", Version: "1.0.0", Data: linkapply.Definition()}, Operations: linkapply.Operations(), Events: &moduleapi.Access{Admin: true, Permission: "links.manage"}, Admin: linkapply.Administration()},
		{Manifest: Manifest{ID: circle.ModuleID, Name: "朋友圈", Version: "1.0.0", Data: circle.Definition()}, Operations: circle.Operations(), Events: &moduleapi.Access{Admin: true, Permission: "links.manage"}, Admin: circle.Administration()},
		{Manifest: Manifest{ID: notices.ModuleID, Name: "通知與公告", Version: "1.0.0", Data: notices.Definition()}, Operations: notices.Operations(), Events: &moduleapi.Access{Admin: true, Permission: "settings.manage"}, Admin: notices.Administration()},
	}
}
