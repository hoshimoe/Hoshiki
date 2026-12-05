package render

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"unicode/utf8"
)

type ShortcodeSpec struct {
	ID    string `json:"id"`
	Label string `json:"label"`
	Style string `json:"style"`
}

type Plugin struct {
	ID         string          `json:"id"`
	Name       string          `json:"name"`
	Version    string          `json:"version"`
	APIVersion int             `json:"api_version"`
	Shortcodes []ShortcodeSpec `json:"shortcodes"`
}

// Renderer applies a fixed set of content extensions for the life of a server.
// Its zero value supports the original built-in shortcodes.
type Renderer struct {
	plugins    []Plugin
	shortcodes map[string]ShortcodeSpec
}

var pluginID = regexp.MustCompile(`^[a-z][a-z0-9-]{0,39}$`)
var pluginShortcodeID = regexp.MustCompile(`^x-[a-z][a-z0-9-]{0,39}$`)

func LoadPlugins(directory string) (Renderer, error) {
	var result Renderer
	if directory == "" {
		return result, nil
	}
	entries, err := os.ReadDir(directory)
	if err != nil {
		return result, fmt.Errorf("read plugins directory: %w", err)
	}
	result.shortcodes = make(map[string]ShortcodeSpec)
	for _, entry := range entries {
		if !strings.HasSuffix(entry.Name(), ".json") {
			continue
		}
		id := strings.TrimSuffix(entry.Name(), ".json")
		if len(result.plugins) == 32 || !pluginID.MatchString(id) {
			return Renderer{}, fmt.Errorf("invalid plugin filename or count: %s", entry.Name())
		}
		info, err := entry.Info()
		if err != nil || !info.Mode().IsRegular() || info.Size() > 64<<10 {
			return Renderer{}, fmt.Errorf("invalid plugin file: %s", id)
		}
		data, err := os.ReadFile(filepath.Join(directory, entry.Name()))
		if err != nil {
			return Renderer{}, err
		}
		decoder := json.NewDecoder(bytes.NewReader(data))
		decoder.DisallowUnknownFields()
		var plugin Plugin
		var extra any
		if err = decoder.Decode(&plugin); err != nil || decoder.Decode(&extra) != io.EOF ||
			plugin.APIVersion != 1 || plugin.ID != id || !displayText(plugin.Name, 100) ||
			!displayText(plugin.Version, 30) || len(plugin.Shortcodes) == 0 || len(plugin.Shortcodes) > 16 {
			return Renderer{}, fmt.Errorf("invalid plugin manifest: %s", id)
		}
		for _, spec := range plugin.Shortcodes {
			_, exists := result.shortcodes[spec.ID]
			if exists || !pluginShortcodeID.MatchString(spec.ID) || !displayText(spec.Label, 100) ||
				(spec.Style != "note" && spec.Style != "warning" && spec.Style != "fold") {
				return Renderer{}, fmt.Errorf("invalid or duplicate shortcode in plugin: %s", id)
			}
			result.shortcodes[spec.ID] = spec
		}
		result.plugins = append(result.plugins, plugin)
	}
	return result, nil
}

func displayText(value string, limit int) bool {
	return strings.TrimSpace(value) != "" && utf8.RuneCountInString(value) <= limit && !strings.ContainsAny(value, "\r\n")
}

func (r Renderer) Plugins() []Plugin {
	items := make([]Plugin, len(r.plugins))
	for i, plugin := range r.plugins {
		plugin.Shortcodes = append([]ShortcodeSpec(nil), plugin.Shortcodes...)
		items[i] = plugin
	}
	return items
}
