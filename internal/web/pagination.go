package web

import (
	"net/url"
	"strconv"
)

func queryPageURL(path string, base url.Values, number int) string {
	values := url.Values{}
	for key, list := range base {
		for _, item := range list {
			if item != "" {
				values.Add(key, item)
			}
		}
	}
	if number > 1 {
		values.Set("page", strconv.Itoa(number))
	} else {
		values.Set("page", "1")
	}
	return path + "?" + values.Encode()
}

func pageLinks(path, query string, current, total int) []pageLink {
	values := url.Values{}
	if query != "" {
		values.Set("q", query)
	}
	return pageLinksWithQuery(path, values, current, total)
}

func pageLinksWithQuery(path string, base url.Values, current, total int) []pageLink {
	if total <= 1 {
		return nil
	}
	pages := []int{1}
	for number := max(2, current-2); number <= min(total-1, current+2); number++ {
		pages = append(pages, number)
	}
	if total > 1 {
		pages = append(pages, total)
	}
	var result []pageLink
	previous := 0
	for _, number := range pages {
		if previous > 0 && number-previous > 1 {
			result = append(result, pageLink{Label: "…", Gap: true})
		}
		result = append(result, pageLink{Label: strconv.Itoa(number), URL: queryPageURL(path, base, number), Current: number == current})
		previous = number
	}
	return result
}
