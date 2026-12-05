package theme

// EmoteSource optionally adds plain-text emotes to a theme's catalog.
type EmoteSource interface{ Emotes() []Emote }
