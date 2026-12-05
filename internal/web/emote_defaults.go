package web

var originalEmoteIDs = map[string]string{
	"🙂": "smile", "😄": "laugh", "🙏": "thanks", "❤️": "heart",
	"(๑•̀ㅂ•́)و✧": "happy", "(｡･ω･)ﾉﾞ": "wave", "٩(ˊᗜˋ*)و": "cheer",
	"✦": "star", "⋆｡°✩": "sparkle",
}

func defaultEmotes() []emoteCatalogGroup {
	return []emoteCatalogGroup{
		textEmoteGroup("unicode", "系統預設", "system", [][2]string{
			{"微笑", "🙂"}, {"開心", "😄"}, {"大笑", "😂"}, {"笑翻", "🤣"}, {"可愛", "😊"}, {"喜歡", "😍"},
			{"眨眼", "😉"}, {"愛心眼", "🥰"}, {"害羞", "☺️"}, {"思考", "🤔"}, {"驚訝", "😮"}, {"尷尬", "😅"},
			{"難過", "😢"}, {"哭哭", "😭"}, {"委屈", "🥺"}, {"生氣", "😠"}, {"疲倦", "😴"}, {"無言", "😶"},
			{"招手", "👋"}, {"讚", "👍"}, {"同意", "👌"}, {"擊掌", "🙌"}, {"鼓掌", "👏"}, {"感謝", "🙏"},
			{"握手", "🤝"}, {"加油", "💪"}, {"抱抱", "🫂"}, {"喜歡", "❤️"}, {"破碎的心", "💔"}, {"閃亮", "✨"},
			{"慶祝", "🎉"}, {"禮物", "🎁"}, {"完成", "✅"}, {"疑問", "❓"}, {"火焰", "🔥"}, {"咖啡", "☕"},
			{"貓咪", "🐱"}, {"小狗", "🐶"}, {"花朵", "🌸"}, {"月亮", "🌙"}, {"彩虹", "🌈"}, {"筆記", "📝"},
		}),
		textEmoteGroup("kaomoji", "顏文字", "kaomoji", [][2]string{
			{"開心", "(๑•̀ㅂ•́)و✧"}, {"招手", "(｡･ω･)ﾉﾞ"}, {"加油", "٩(ˊᗜˋ*)و"}, {"微笑", "(◕‿◕)"},
			{"讚美", "(ﾉ◕ヮ◕)ﾉ*:･ﾟ✧"}, {"抱抱", "(つ≧▽≦)つ"}, {"謝謝", "(人´∀｀)"}, {"鞠躬", "m(_ _)m"},
			{"困惑", "(・・?)"}, {"思考", "(￣～￣)"}, {"發呆", "(・_・;)"}, {"驚訝", "(⊙_⊙)"},
			{"害羞", "(⁄ ⁄•⁄ω⁄•⁄ ⁄)"}, {"難過", "(╥﹏╥)"}, {"不開心", "(｡•́︿•̀｡)"}, {"睡覺", "(－ω－) zzZ"},
			{"好呀", "(｀・ω・´)ゞ"}, {"揮手道別", "( ´ ▽ ` )ﾉ"}, {"攤手", "¯\\_(ツ)_/¯"}, {"翻桌", "(╯°□°)╯︵ ┻━┻"},
		}),
		textEmoteGroup("hoshiki", "Hoshiki 預設", "hoshiki", [][2]string{
			{"星星", "✦"}, {"閃耀", "⋆｡°✩"}, {"星塵", "⟡ ⋆ ˚"}, {"星軌", "✧₊⁺⋆"},
			{"月光", "☾⋆⁺₊"}, {"夜空", "✦ ⋆ ˚☽"}, {"陽光", "☀︎"}, {"雲朵", "☁︎"},
			{"四葉草", "☘︎"}, {"小花", "❀"}, {"緞帶", "୨୧"}, {"心意", "♡₊˚"},
		}),
	}
}

func textEmoteGroup(id, label, source string, entries [][2]string) emoteCatalogGroup {
	group := emoteCatalogGroup{ID: id, Label: label, Source: source, Items: make([]emoteCatalogItem, 0, len(entries))}
	for _, item := range entries {
		id := originalEmoteIDs[item[1]]
		if id == "" {
			id = item[1]
		}
		group.Items = append(group.Items, emoteCatalogItem{ID: id, Label: item[0], Text: item[1]})
	}
	return group
}
