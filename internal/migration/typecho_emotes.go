package migration

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"image/png"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/hoshimoe/hoshiki/internal/store"
)

const typechoEmoteSource = "typecho-theme-g-comment-emotes"

var packCodePattern = regexp.MustCompile(`^[a-z][a-z0-9-]{0,31}$`)

type typechoEmoteAsset struct {
	Token  string `json:"token"`
	Label  string `json:"label"`
	File   string `json:"file"`
	Size   int64  `json:"size"`
	SHA256 string `json:"sha256"`
}

type typechoEmotePack struct {
	ID    string              `json:"id"`
	Name  string              `json:"name"`
	Items []typechoEmoteAsset `json:"items"`
}

type TypechoEmoteReport struct {
	Packs    int                            `json:"packs"`
	Stickers int                            `json:"stickers"`
	Bytes    int64                          `json:"bytes"`
	Rewrites store.LegacyCommentEmoteReport `json:"rewrites"`
	Applied  bool                           `json:"applied"`
}

func MigrateTypechoEmotes(ctx context.Context, db store.Repository, source, mediaDir string, apply bool) (TypechoEmoteReport, error) {
	var report TypechoEmoteReport
	if source == "" {
		return report, fmt.Errorf("a prepared sticker manifest is required")
	}
	file, err := os.Open(source)
	if err != nil {
		return report, err
	}
	data, err := io.ReadAll(io.LimitReader(file, (1<<20)+1))
	file.Close()
	if err != nil {
		return report, err
	}
	var manifest struct {
		Version int                `json:"version"`
		Packs   []typechoEmotePack `json:"packs"`
	}
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	var trailing any
	if len(data) > 1<<20 || decoder.Decode(&manifest) != nil || decoder.Decode(&trailing) != io.EOF ||
		manifest.Version != 1 || len(manifest.Packs) == 0 || len(manifest.Packs) > 32 {
		return report, fmt.Errorf("invalid sticker manifest")
	}
	hash := sha256.Sum256(data)
	snapshot := store.Snapshot{Version: 1, Source: typechoEmoteSource, Checksum: hex.EncodeToString(hash[:])}
	files := make(map[string]string)
	mapping := make(map[string]string)
	packIDs := make(map[string]bool)
	for _, pack := range manifest.Packs {
		if !packCodePattern.MatchString(pack.ID) || packIDs[pack.ID] || !validStickerLabel(pack.Name, 64) || len(pack.Items) == 0 {
			return report, fmt.Errorf("invalid sticker pack")
		}
		packIDs[pack.ID] = true
		report.Packs++
		packID := store.LegacyID(typechoEmoteSource, "pack", pack.ID)
		for _, item := range pack.Items {
			if report.Stickers >= 1000 || !store.ValidLegacyCommentEmote(item.Token) ||
				mapping[item.Token] != "" || !validStickerLabel(item.Label, 80) ||
				!strings.HasSuffix(item.File, ".png") || item.Size < 1 || item.Size > 512<<10 {
				return report, fmt.Errorf("invalid sticker asset in pack %s", pack.ID)
			}
			root := filepath.Dir(source)
			assetPath, err := safePath(root, item.File)
			if err != nil {
				return report, err
			}
			if info, err := os.Lstat(assetPath); err != nil || !info.Mode().IsRegular() || info.Size() != item.Size {
				return report, fmt.Errorf("invalid sticker file in pack %s", pack.ID)
			}
			raw, err := os.ReadFile(assetPath)
			if err != nil {
				return report, err
			}
			sum := sha256.Sum256(raw)
			dimensions, decodeErr := png.DecodeConfig(bytes.NewReader(raw))
			if decodeErr != nil || hex.EncodeToString(sum[:]) != item.SHA256 ||
				dimensions.Width < 1 || dimensions.Height < 1 || dimensions.Width > 512 || dimensions.Height > 512 {
				return report, fmt.Errorf("invalid PNG in pack %s", pack.ID)
			}
			if _, err = png.Decode(bytes.NewReader(raw)); err != nil {
				return report, fmt.Errorf("could not decode sticker in pack %s", pack.ID)
			}
			mediaID := store.LegacyID(typechoEmoteSource, "media", item.Token)
			emoteID := store.LegacyID(typechoEmoteSource, "sticker", item.Token)
			snapshot.Media = append(snapshot.Media, store.Media{
				ID: mediaID, StorageKey: mediaID + ".png", Name: item.Label + ".png",
				MIME: "image/png", Size: item.Size, Checksum: item.SHA256,
			})
			snapshot.Emotes = append(snapshot.Emotes, store.Emote{
				ID: emoteID, SiteOwned: true, Label: item.Label, MediaID: mediaID, Status: "active", PackID: "site-" + packID, PackName: pack.Name,
			})
			mapping[item.Token] = emoteID
			files[mediaID] = assetPath
			report.Stickers++
			report.Bytes += item.Size
		}
	}
	if apply {
		for _, media := range snapshot.Media {
			if err := copyVerified(files[media.ID], filepath.Join(mediaDir, media.StorageKey), media.Checksum); err != nil {
				return report, err
			}
		}
		if _, err := db.ImportSnapshot(ctx, snapshot); err != nil {
			return report, err
		}
	}
	report.Rewrites, err = db.MigrateLegacyCommentEmotes(ctx, mapping, apply)
	report.Applied = apply && err == nil
	return report, err
}

func validStickerLabel(value string, max int) bool {
	return value != "" && value == strings.TrimSpace(value) && utf8.ValidString(value) &&
		utf8.RuneCountInString(value) <= max && strings.IndexFunc(value, unicode.IsControl) < 0
}
