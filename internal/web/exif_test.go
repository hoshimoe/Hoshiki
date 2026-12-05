package web

import (
	"bytes"
	"encoding/binary"
	"image"
	"image/color"
	"image/jpeg"
	"os"
	"path/filepath"
	"testing"

	"github.com/hoshimoe/hoshiki/internal/store"
)

func jpegWithOrientation(data []byte, orientation uint16, order binary.ByteOrder) []byte {
	tiff := make([]byte, 26)
	copy(tiff, "II")
	if order == binary.BigEndian {
		copy(tiff, "MM")
	}
	order.PutUint16(tiff[2:4], 42)
	order.PutUint32(tiff[4:8], 8)
	order.PutUint16(tiff[8:10], 1)
	order.PutUint16(tiff[10:12], 0x0112)
	order.PutUint16(tiff[12:14], 3)
	order.PutUint32(tiff[14:18], 1)
	order.PutUint16(tiff[18:20], orientation)
	payload := append([]byte("Exif\x00\x00"), tiff...)
	segment := []byte{0xff, 0xe1, 0, 0}
	binary.BigEndian.PutUint16(segment[2:4], uint16(len(payload)+2))
	result := append([]byte(nil), data[:2]...)
	result = append(result, segment...)
	result = append(result, payload...)
	return append(result, data[2:]...)
}

func TestJPEGOrientationTransformsAllEightLayouts(t *testing.T) {
	input := image.NewNRGBA(image.Rect(0, 0, 2, 3))
	for index := range 6 {
		input.SetNRGBA(index%2, index/2, color.NRGBA{R: uint8(index + 1), A: 255})
	}
	expected := [][][]uint8{
		{{1, 2}, {3, 4}, {5, 6}},
		{{2, 1}, {4, 3}, {6, 5}},
		{{6, 5}, {4, 3}, {2, 1}},
		{{5, 6}, {3, 4}, {1, 2}},
		{{1, 3, 5}, {2, 4, 6}},
		{{5, 3, 1}, {6, 4, 2}},
		{{6, 4, 2}, {5, 3, 1}},
		{{2, 4, 6}, {1, 3, 5}},
	}
	for orientation, rows := range expected {
		result := orientImage(input, orientation+1)
		if result.Bounds().Dx() != len(rows[0]) || result.Bounds().Dy() != len(rows) {
			t.Fatalf("orientation %d dimensions %v", orientation+1, result.Bounds())
		}
		for y, row := range rows {
			for x, value := range row {
				actual := color.NRGBAModel.Convert(result.At(x, y)).(color.NRGBA)
				if actual.R != value || actual.A != 255 {
					t.Fatalf("orientation %d position %d,%d = %v", orientation+1, x, y, actual)
				}
			}
		}
	}
}

func TestJPEGOrientationParsingBoundsAndByteOrders(t *testing.T) {
	base := []byte{0xff, 0xd8, 0xff, 0xd9}
	for _, order := range []binary.ByteOrder{binary.LittleEndian, binary.BigEndian} {
		for orientation := uint16(1); orientation <= 8; orientation++ {
			data := jpegWithOrientation(base, orientation, order)
			if actual := jpegOrientation(data); actual != int(orientation) {
				t.Fatalf("orientation parse got %d, expected %d", actual, orientation)
			}
			for length := range len(data) {
				if actual := jpegOrientation(data[:length]); actual < 1 || actual > 8 {
					t.Fatal("invalid truncated metadata result", actual)
				}
			}
		}
	}
	invalidOffset := jpegWithOrientation(base, 6, binary.LittleEndian)
	binary.LittleEndian.PutUint32(invalidOffset[16:20], 0xffffffff)
	if jpegOrientation(invalidOffset) != 1 || jpegOrientation(jpegWithOrientation(base, 9, binary.LittleEndian)) != 1 {
		t.Fatal("invalid Exif metadata was accepted")
	}
	valid := jpegWithOrientation(base, 6, binary.LittleEndian)
	for index := range valid {
		mutated := append([]byte(nil), valid...)
		mutated[index] = 0xff
		if orientation := jpegOrientation(mutated); orientation < 1 || orientation > 8 {
			t.Fatal("invalid corrupted metadata result", orientation)
		}
	}
	padding := []byte{0xff, 0xd8, 0xff, 0xe0, 0xff, 0xff}
	padding = append(padding, make([]byte, 65533)...)
	late := jpegWithOrientation(base, 6, binary.LittleEndian)
	padding = append(padding, late[2:]...)
	if jpegOrientation(padding) != 1 {
		t.Fatal("Exif scan exceeded the 64 KiB header bound")
	}
}

func TestJPEGThumbnailOrientsWithoutChangingSource(t *testing.T) {
	img := image.NewNRGBA(image.Rect(0, 0, 2, 3))
	var encoded bytes.Buffer
	if err := jpeg.Encode(&encoded, img, &jpeg.Options{Quality: 95}); err != nil {
		t.Fatal(err)
	}
	for _, orientation := range []uint16{6, 8} {
		data := jpegWithOrientation(encoded.Bytes(), orientation, binary.LittleEndian)
		path := filepath.Join(t.TempDir(), "source.jpg")
		if err := os.WriteFile(path, data, 0600); err != nil {
			t.Fatal(err)
		}
		result, err := createThumbnail(store.Media{Size: int64(len(data)), Checksum: checksum(data)}, path, 320)
		if err != nil {
			t.Fatal(err)
		}
		dimensions, _, err := image.DecodeConfig(bytes.NewReader(result))
		if err != nil || dimensions.Width != 3 || dimensions.Height != 2 || jpegOrientation(result) != 1 || bytes.Contains(result, []byte("Exif\x00\x00")) {
			t.Fatal("thumbnail pixels or metadata orientation is wrong", dimensions, err)
		}
		original, err := os.ReadFile(path)
		if err != nil || !bytes.Equal(original, data) {
			t.Fatal("source JPEG was changed", err)
		}
	}
}
