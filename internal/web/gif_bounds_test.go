package web

import (
	"bytes"
	"errors"
	"image"
	"image/color"
	"image/gif"
	"testing"

	"github.com/hoshimoe/hoshiki/internal/store"
)

func animatedGIF(t *testing.T, frames, width, height int) []byte {
	t.Helper()
	palette := color.Palette{color.Black, color.White}
	animation := &gif.GIF{Config: image.Config{ColorModel: palette, Width: width, Height: height}}
	for i := range frames {
		frame := image.NewPaletted(image.Rect(0, 0, width, height), palette)
		frame.SetColorIndex(i%width, 0, 1)
		animation.Image = append(animation.Image, frame)
		animation.Delay = append(animation.Delay, 10)
	}
	var out bytes.Buffer
	if err := gif.EncodeAll(&out, animation); err != nil {
		t.Fatal(err)
	}
	return out.Bytes()
}

// boundedGIF walks the block structure before gif.DecodeAll allocates a canvas
// per frame, so a small upload cannot expand into gigabytes of frames.
func TestBoundedGIFLimitsFramesAndPixels(t *testing.T) {
	small := animatedGIF(t, 3, 8, 8)
	if !boundedGIF(small, 8, 8) {
		t.Fatal("small animation rejected")
	}
	if !boundedGIF(animatedGIF(t, 100, 4, 4), 4, 4) {
		t.Fatal("animation at the frame limit rejected")
	}
	if boundedGIF(animatedGIF(t, 101, 4, 4), 4, 4) {
		t.Fatal("animation over the frame limit accepted")
	}
	// The budget counts the logical screen for every frame: 3 frames of a
	// 4000×4000 screen exceed 40 million pixels however small each frame is.
	if boundedGIF(small, 4000, 4000) {
		t.Fatal("pixel budget not applied to the logical screen")
	}
	for name, data := range map[string][]byte{
		"empty":         nil,
		"header only":   small[:13],
		"truncated":     small[:len(small)/2],
		"no trailer":    small[:len(small)-1],
		"unknown block": append(append([]byte{}, small[:len(small)-1]...), 0x99),
		"not a gif":     bytes.Repeat([]byte{0x2c}, 64),
	} {
		if boundedGIF(data, 8, 8) {
			t.Errorf("%s accepted", name)
		}
	}
	// A frame with zero width is malformed and must not count as harmless.
	zero := append([]byte{}, small...)
	descriptor := bytes.IndexByte(zero[13+3*2:], 0x2c) + 13 + 3*2
	zero[descriptor+5], zero[descriptor+6] = 0, 0
	if boundedGIF(zero, 8, 8) {
		t.Fatal("zero-width frame accepted")
	}
}

func TestUploadRejectsGIFsOverTheFrameBudget(t *testing.T) {
	if _, err := normalizeUploadedFile(animatedGIF(t, 101, 4, 4), "many.gif", "image/gif"); !errors.Is(err, store.ErrInvalid) {
		t.Fatal("animation over the frame limit uploaded", err)
	}
	result, err := normalizeUploadedFile(animatedGIF(t, 2, 4, 4), "two.gif", "image/gif")
	if err != nil || result.MIME != "image/gif" || result.Extension != ".gif" {
		t.Fatal("small animation not uploaded", err, result.MIME)
	}
	decoded, err := gif.DecodeAll(bytes.NewReader(result.Data))
	if err != nil || len(decoded.Image) != 2 {
		t.Fatal("re-encoded animation lost frames", err)
	}
	// A GIF named or declared as another type is rejected before decoding.
	if _, err := normalizeUploadedFile(animatedGIF(t, 1, 4, 4), "image.png", "image/gif"); !errors.Is(err, store.ErrInvalid) {
		t.Fatal("GIF accepted with a PNG name", err)
	}
	if _, err := normalizeUploadedFile(animatedGIF(t, 1, 4, 4), "image.gif", "text/html"); !errors.Is(err, store.ErrInvalid) {
		t.Fatal("GIF accepted with an HTML content type", err)
	}
}
