package web

import (
	"html/template"
	"strings"

	"github.com/hoshimoe/hoshiki/internal/theme"
)

type pageTemplateOption struct {
	ID           string `json:"id"`
	Name         string `json:"name"`
	Description  string `json:"description,omitempty"`
	CategoryMode string `json:"category_mode,omitempty"`
	Kind         string `json:"kind,omitempty"`
	BuiltIn      bool   `json:"builtin,omitempty"`
}

var builtInPageTemplates = []pageTemplateOption{
	{
		ID:           "builtin-home",
		Name:         "首頁",
		Description:  "顯示首頁主視覺、搜尋與已發佈文章列表，可選單一分類篩選。",
		CategoryMode: "optional",
		Kind:         "home",
		BuiltIn:      true,
	},
	{
		ID:           "builtin-archive",
		Name:         "歸檔",
		Description:  "按時間或標題彙整已發佈文章，可選單一分類篩選。",
		CategoryMode: "optional",
		Kind:         "archive",
		BuiltIn:      true,
	},
	{
		ID:          "builtin-friends",
		Name:        "友鏈",
		Description: "在目前頁面呈現友人帳卡片、排序篩選與分頁，不需綁定 /links。",
		Kind:        "friends",
		BuiltIn:     true,
	},
	{
		ID:          "builtin-about",
		Name:        "關於",
		Description: "自我介紹與站點說明頁版面。",
		Kind:        "about",
		BuiltIn:     true,
	},
	{
		ID:           "builtin-section",
		Name:         "分類／板塊",
		Description:  "以指定分類呈現已發佈文章列表、搜尋與分頁，發佈前必須選擇一個分類。",
		CategoryMode: "required",
		Kind:         "section",
		BuiltIn:      true,
	},
	{
		ID:          "wide",
		Name:        "寬版",
		Description: "加寬閱讀區域的獨立頁面版面。",
		BuiltIn:     true,
	},
	{
		ID:          "landing",
		Name:        "封面頁",
		Description: "搭配摘要與封面圖的展示頁版面。",
		BuiltIn:     true,
	},
}

func pageTemplateOptions(selected theme.Theme, friendsEnabled bool) []pageTemplateOption {
	if !supportsPageTemplates(selected.Metadata()) {
		return []pageTemplateOption{}
	}
	options := make([]pageTemplateOption, 0, len(builtInPageTemplates))
	for _, option := range builtInPageTemplates {
		if option.ID == "builtin-friends" && !friendsEnabled {
			continue
		}
		options = append(options, option)
	}
	for _, layout := range selected.Metadata().PageTemplates {
		if strings.HasPrefix(layout.ID, "builtin-") {
			continue
		}
		options = append(options, pageTemplateOption{
			ID:   layout.ID,
			Name: layout.Name,
		})
	}
	return options
}

func supportsPageTemplates(metadata theme.Metadata) bool {
	switch metadata.ID {
	case "celestia", "lumen", "paper", "midnight", "forum":
		return true
	}
	return metadata.PageTemplates != nil
}

func renderPageTemplate(selected theme.Theme, entry *entryView) (template.HTML, error) {
	if entry == nil {
		return "", nil
	}
	return renderManagedPageTemplate(selected, &page{Entry: entry})
}
