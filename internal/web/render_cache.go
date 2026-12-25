package web

import (
	"container/list"
	"html/template"
	"sync"
)

type renderCacheItem struct {
	key  string
	html template.HTML
}

type renderHTMLCache struct {
	mu    sync.Mutex
	max   int
	items map[string]*list.Element
	order *list.List
}

func newRenderHTMLCache(max int) *renderHTMLCache {
	if max <= 0 {
		max = 256
	}
	return &renderHTMLCache{
		max:   max,
		items: make(map[string]*list.Element, max),
		order: list.New(),
	}
}

func (c *renderHTMLCache) get(key string) (template.HTML, bool) {
	if c == nil || key == "" {
		return "", false
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if elem, ok := c.items[key]; ok {
		c.order.MoveToFront(elem)
		return elem.Value.(*renderCacheItem).html, true
	}
	return "", false
}

func (c *renderHTMLCache) set(key string, html template.HTML) {
	if c == nil || key == "" {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if elem, ok := c.items[key]; ok {
		elem.Value.(*renderCacheItem).html = html
		c.order.MoveToFront(elem)
		return
	}
	elem := c.order.PushFront(&renderCacheItem{key: key, html: html})
	c.items[key] = elem
	for c.order.Len() > c.max {
		back := c.order.Back()
		if back == nil {
			break
		}
		c.order.Remove(back)
		delete(c.items, back.Value.(*renderCacheItem).key)
	}
}
