package web

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"image"
	"image/color"
	"image/jpeg"
	"image/png"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/hoshimoe/hoshiki/internal/store"
)

func jpegFixture(t *testing.T) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, 1200, 600))
	for y := 0; y < 600; y++ {
		for x := 0; x < 1200; x++ {
			img.SetRGBA(x, y, color.RGBA{R: byte(x), G: byte(y), B: byte((x + y) / 4), A: 255})
		}
	}
	var output bytes.Buffer
	if err := jpeg.Encode(&output, img, &jpeg.Options{Quality: 95}); err != nil {
		t.Fatal(err)
	}
	return output.Bytes()
}

func TestResponsiveImagesKeepOriginalAndRecheckPublication(t *testing.T) {
	s, db, cfg := fixture(t)
	data := jpegFixture(t)
	m := store.Media{ID: store.ID(), StorageKey: "legacy-file-key", Name: "cover.jpg", MIME: "image/jpeg", Size: int64(len(data)), Checksum: checksum(data), CreatedAt: time.Now()}
	if err := os.WriteFile(filepath.Join(cfg.MediaDir, m.StorageKey), data, 0600); err != nil {
		t.Fatal(err)
	}
	if err := db.AddMedia(context.Background(), "author", m); err != nil {
		t.Fatal(err)
	}
	entry, err := db.CreateEntry(context.Background(), "author", store.EntryInput{Slug: "cover-only", Title: "Cover only", Body: "Body", CoverMediaID: m.ID}, store.ID())
	if err != nil {
		t.Fatal(err)
	}
	path := "/media/" + m.ID + "/cover?width=320"
	if response := request(s, "GET", path, ""); response.Code != 404 {
		t.Fatal("draft thumbnail is public", response.Code)
	}
	entry, err = s.publishEntry(context.Background(), "author", entry.ID, entry.Revision, store.ID())
	if err != nil {
		t.Fatal(err)
	}
	response := request(s, "GET", path, "")
	if response.Code != 200 || response.Header().Get("Content-Type") != "image/jpeg" {
		t.Fatal(response.Code, response.Body.String())
	}
	dimensions, format, err := image.DecodeConfig(bytes.NewReader(response.Body.Bytes()))
	if err != nil || format != "jpeg" || dimensions.Width != 320 || dimensions.Height != 160 {
		t.Fatal("wrong thumbnail dimensions", dimensions, format, err)
	}
	etag := response.Header().Get("ETag")
	if etag == `"`+m.Checksum+`"` || etag == "" {
		t.Fatal("thumbnail shares original validator")
	}
	for range cap(thumbnailQueue) {
		thumbnailQueue <- struct{}{}
	}
	cached := request(s, "GET", path, "")
	busy := request(s, "GET", "/media/"+m.ID+"/cover?width=640", "")
	for range cap(thumbnailQueue) {
		<-thumbnailQueue
	}
	if cached.Code != 200 || busy.Code != 429 {
		t.Fatal("thumbnail admission limit failed", cached.Code, busy.Code)
	}
	for _, size := range []struct{ requested, actual int }{{640, 640}, {960, 960}, {1600, 1200}} {
		url := mediaDTO(m).Variants[strconv.Itoa(size.requested)]
		result := request(s, "GET", url, "")
		config, _, err := image.DecodeConfig(bytes.NewReader(result.Body.Bytes()))
		if result.Code != 200 || err != nil || config.Width != size.actual {
			t.Fatal("responsive width failed", size, result.Code, err)
		}
	}
	for _, invalid := range []string{"0", "900", "99999999", "320&width=640"} {
		if result := request(s, "GET", "/media/"+m.ID+"/cover?width="+invalid, ""); result.Code != 422 {
			t.Fatal("invalid width accepted", invalid, result.Code)
		}
	}
	original := request(s, "GET", "/media/"+m.ID+"/cover.jpg", "")
	if original.Code != 200 || !bytes.Equal(original.Body.Bytes(), data) {
		t.Fatal("original image changed")
	}
	if _, err = db.SetEntryState(context.Background(), "author", entry.ID, entry.Revision, "draft", store.ID()); err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest("GET", "http://localhost:26820"+path, nil)
	req.Header.Set("If-None-Match", etag)
	recorder := httptest.NewRecorder()
	s.ServeHTTP(recorder, req)
	if recorder.Code != 404 || !strings.Contains(recorder.Header().Get("Cache-Control"), "no-store") {
		t.Fatal("withdrawn cached thumbnail disclosed", recorder.Code)
	}
}

func TestMediaDTOAndImageEncoding(t *testing.T) {
	m := store.Media{ID: store.ID(), StorageKey: "private-storage-key", Name: "image name.jpg", MIME: "image/jpeg", Size: 100, CreatedBy: "private-author", LegacyPath: "/private/source", Checksum: "private-checksum"}
	encoded, err := json.Marshal(mediaDTO(m))
	if err != nil {
		t.Fatal(err)
	}
	for _, private := range []string{m.StorageKey, m.CreatedBy, m.LegacyPath, m.Checksum, "storage_key", "created_by"} {
		if strings.Contains(string(encoded), private) {
			t.Fatal("media DTO exposed private metadata")
		}
	}
	if len(mediaDTO(m).Variants) != 4 || !strings.Contains(mediaDTO(m).URL, "image%20name.jpg") {
		t.Fatal("missing responsive URLs")
	}
	m.MIME = "image/svg+xml"
	if len(mediaDTO(m).Variants) != 0 {
		t.Fatal("vector attachment advertises raster variants")
	}
	imageData := jpegFixture(t)
	img, _, err := image.Decode(bytes.NewReader(imageData))
	if err != nil {
		t.Fatal(err)
	}
	output, contentType, extension, err := encodeStaticImage(img, "jpeg")
	if err != nil || contentType != "image/jpeg" || extension != ".jpg" || len(output) >= len(imageData) {
		t.Fatal("JPEG was not reasonably compressed", contentType, extension, err)
	}
	transparent := image.NewNRGBA(image.Rect(0, 0, 2, 2))
	output, contentType, _, err = encodeStaticImage(transparent, "png")
	if err != nil {
		t.Fatal(err)
	}
	decoded, err := png.Decode(bytes.NewReader(output))
	if err != nil || contentType != "image/png" {
		t.Fatal("transparent PNG encoding failed", err)
	}
	_, _, _, alpha := decoded.At(0, 0).RGBA()
	if alpha != 0 {
		t.Fatal("transparency changed")
	}
	if imageDimensionsAllowed(16385, 1) || imageDimensionsAllowed(10000, 5000) {
		t.Fatal("oversized images accepted")
	}
	other := m
	other.StorageKey = "other-source-key"
	if thumbnailKey(m, 320) == thumbnailKey(other, 320) || thumbnailKey(m, 320) == thumbnailKey(m, 640) {
		t.Fatal("derived cache identities collided")
	}
	other = m
	other.Checksum = "changed-source-checksum"
	if thumbnailKey(m, 320) == thumbnailKey(other, 320) {
		t.Fatal("changed source reused a cached thumbnail")
	}
}

func TestThumbnailRejectsCorruptSourceAndPrivateLibrary(t *testing.T) {
	s, _, cfg := fixture(t)
	data := jpegFixture(t)
	path := filepath.Join(cfg.MediaDir, "source")
	if err := os.WriteFile(path, data, 0600); err != nil {
		t.Fatal(err)
	}
	m := store.Media{StorageKey: "source", MIME: "image/jpeg", Size: int64(len(data)), Checksum: "different"}
	if _, err := s.createThumbnail(context.Background(), m, 320); err == nil {
		t.Fatal("source checksum mismatch accepted")
	}
	imageJobs <- struct{}{}
	ctx, cancel := context.WithTimeout(context.Background(), 25*time.Millisecond)
	_, _, err := s.cachedThumbnail(ctx, m, 320)
	cancel()
	<-imageJobs
	if !errors.Is(err, context.DeadlineExceeded) || len(thumbnailQueue) != 0 {
		t.Fatal("canceled thumbnail left work queued", err)
	}
	recorder := request(s, "GET", "/api/v1/admin/media?page=1&limit=24", "")
	if recorder.Code != 401 {
		t.Fatal("anonymous media library request accepted", recorder.Code)
	}
}
