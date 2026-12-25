package web

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"image"
	stddraw "image/draw"
	"image/jpeg"
	"image/png"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"sync"
	"time"

	"github.com/hoshimoe/hoshiki/internal/store"
	"golang.org/x/image/draw"
)

const maxImageBytes = 20 << 20
const maxExifBytes = 64 << 10

var thumbnailWidths = []int{320, 640, 960, 1600}
var imageJobs = make(chan struct{}, 1)
var thumbnailQueue = make(chan struct{}, 128)
var (
	thumbnailFlightsMu sync.Mutex
	thumbnailFlights   = map[string]chan struct{}{}
)

func imageDimensionsAllowed(width, height int) bool {
	return width > 0 && height > 0 && width <= 16384 && height <= 16384 && int64(width)*int64(height) <= 40_000_000
}

func encodeStaticImage(img image.Image, format string) ([]byte, string, string, error) {
	var output bytes.Buffer
	if format == "jpeg" {
		err := jpeg.Encode(&output, img, &jpeg.Options{Quality: 85})
		return output.Bytes(), "image/jpeg", ".jpg", err
	}
	err := png.Encode(&output, img)
	return output.Bytes(), "image/png", ".png", err
}

func thumbnailWidth(value string) (int, bool) {
	for _, width := range thumbnailWidths {
		if value == strconv.Itoa(width) {
			return width, true
		}
	}
	return 0, false
}

func thumbnailKey(m store.Media, width int) string {
	input := fmt.Sprintf("thumbnail-v2-exif-jpeg85-png\x00%s\x00%s\x00%d", m.StorageKey, m.Checksum, width)
	sum := sha256.Sum256([]byte(input))
	return hex.EncodeToString(sum[:])
}

func cachedImageType(path string) (string, bool, error) {
	info, err := os.Lstat(path)
	if os.IsNotExist(err) {
		return "", false, nil
	}
	if err != nil {
		return "", false, err
	}
	if !info.Mode().IsRegular() || info.Size() < 1 || info.Size() > maxImageBytes {
		return "", false, store.ErrInvalid
	}
	file, err := os.Open(path)
	if err != nil {
		return "", false, err
	}
	defer file.Close()
	header := make([]byte, 512)
	n, err := file.Read(header)
	if err != nil && err != io.EOF {
		return "", false, err
	}
	contentType := http.DetectContentType(header[:n])
	if contentType != "image/jpeg" && contentType != "image/png" {
		return "", false, store.ErrInvalid
	}
	return contentType, true, nil
}

func (s *Server) cachedThumbnail(ctx context.Context, m store.Media, width int) (string, string, error) {
	if err := ctx.Err(); err != nil {
		return "", "", err
	}
	directory := filepath.Join(s.cfg.MediaDir, ".thumbnails")
	if info, err := os.Lstat(directory); err == nil {
		if !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
			return "", "", store.ErrInvalid
		}
	} else if !os.IsNotExist(err) {
		return "", "", err
	}
	key := thumbnailKey(m, width)
	target := filepath.Join(directory, key+".image")
	contentType, found, err := cachedImageType(target)
	if err != nil || found {
		return target, contentType, err
	}
	thumbnailFlightsMu.Lock()
	if wait, busy := thumbnailFlights[key]; busy {
		thumbnailFlightsMu.Unlock()
		select {
		case <-wait:
			contentType, found, err = cachedImageType(target)
			if err != nil || found {
				return target, contentType, err
			}
		case <-ctx.Done():
			return "", "", ctx.Err()
		}
		thumbnailFlightsMu.Lock()
	}
	wait := make(chan struct{})
	thumbnailFlights[key] = wait
	thumbnailFlightsMu.Unlock()
	defer func() {
		thumbnailFlightsMu.Lock()
		delete(thumbnailFlights, key)
		close(wait)
		thumbnailFlightsMu.Unlock()
	}()
	select {
	case thumbnailQueue <- struct{}{}:
		defer func() { <-thumbnailQueue }()
	default:
		return "", "", store.ErrRateLimited
	}
	select {
	case imageJobs <- struct{}{}:
		defer func() { <-imageJobs }()
	case <-ctx.Done():
		return "", "", ctx.Err()
	}
	contentType, found, err = cachedImageType(target)
	if err != nil || found {
		return target, contentType, err
	}
	data, err := s.createThumbnail(ctx, m, width)
	if err != nil {
		return "", "", err
	}
	if err = ctx.Err(); err != nil {
		return "", "", err
	}
	if err = os.MkdirAll(directory, 0700); err != nil {
		return "", "", err
	}
	file, err := os.CreateTemp(directory, ".thumbnail-")
	if err != nil {
		return "", "", err
	}
	temporary := file.Name()
	defer os.Remove(temporary)
	_, err = file.Write(data)
	closeErr := file.Close()
	if err == nil {
		err = closeErr
	}
	if err == nil {
		err = ctx.Err()
	}
	if err == nil {
		err = os.Rename(temporary, target)
	}
	if err != nil {
		return "", "", err
	}
	return target, http.DetectContentType(data), nil
}

func (s *Server) createThumbnail(ctx context.Context, m store.Media, width int) ([]byte, error) {
	if m.Size < 1 || m.Size > maxImageBytes {
		return nil, store.ErrInvalid
	}
	file, _, err := s.blobs.Open(ctx, m.StorageKey)
	if err != nil {
		return nil, err
	}
	defer file.Close()
	return createThumbnailFromReader(m, file, width)
}

func createThumbnail(m store.Media, source string, width int) ([]byte, error) {
	if m.Size < 1 || m.Size > maxImageBytes {
		return nil, store.ErrInvalid
	}
	file, err := os.Open(source)
	if err != nil {
		return nil, err
	}
	defer file.Close()
	return createThumbnailFromReader(m, file, width)
}

func createThumbnailFromReader(m store.Media, file io.Reader, width int) ([]byte, error) {
	data, err := io.ReadAll(io.LimitReader(file, maxImageBytes+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) != m.Size || checksum(data) != m.Checksum {
		return nil, store.ErrInvalid
	}
	dimensions, format, err := image.DecodeConfig(bytes.NewReader(data))
	if err != nil || !imageDimensionsAllowed(dimensions.Width, dimensions.Height) {
		return nil, store.ErrInvalid
	}
	img, _, err := image.Decode(bytes.NewReader(data))
	if err != nil {
		return nil, store.ErrInvalid
	}
	if img.Bounds().Dx() != dimensions.Width || img.Bounds().Dy() != dimensions.Height {
		canvas := image.NewNRGBA(image.Rect(0, 0, dimensions.Width, dimensions.Height))
		stddraw.Draw(canvas, img.Bounds(), img, img.Bounds().Min, stddraw.Src)
		img = canvas
	}
	if format == "jpeg" {
		img = orientImage(img, jpegOrientation(data))
	}
	originalWidth, originalHeight := img.Bounds().Dx(), img.Bounds().Dy()
	if width < originalWidth {
		height := max(1, (originalHeight*width+originalWidth/2)/originalWidth)
		resized := image.NewNRGBA(image.Rect(0, 0, width, height))
		draw.CatmullRom.Scale(resized, resized.Bounds(), img, img.Bounds(), draw.Src, nil)
		img = resized
	}
	result, _, _, err := encodeStaticImage(img, format)
	if err != nil || len(result) > maxImageBytes {
		return nil, store.ErrInvalid
	}
	return result, nil
}

// jpegOrientation reads only bounded header segments before compressed pixels.
// Invalid or missing Exif metadata uses the standard upright orientation.
func jpegOrientation(data []byte) int {
	limit := min(len(data), maxExifBytes)
	if limit < 4 || data[0] != 0xff || data[1] != 0xd8 {
		return 1
	}
	position := 2
	for position+1 < limit {
		if data[position] != 0xff {
			return 1
		}
		for position < limit && data[position] == 0xff {
			position++
		}
		if position >= limit {
			return 1
		}
		marker := data[position]
		position++
		if marker == 0xda || marker == 0xd9 {
			return 1
		}
		if marker == 0x01 || marker >= 0xd0 && marker <= 0xd8 {
			continue
		}
		if position+2 > limit {
			return 1
		}
		length := int(binary.BigEndian.Uint16(data[position : position+2]))
		if length < 2 || length > limit-position {
			return 1
		}
		segment := data[position+2 : position+length]
		if marker == 0xe1 && bytes.HasPrefix(segment, []byte("Exif\x00\x00")) {
			return tiffOrientation(segment[6:])
		}
		position += length
	}
	return 1
}

func tiffOrientation(data []byte) int {
	if len(data) < 8 {
		return 1
	}
	var order binary.ByteOrder
	switch string(data[:2]) {
	case "II":
		order = binary.LittleEndian
	case "MM":
		order = binary.BigEndian
	default:
		return 1
	}
	if order.Uint16(data[2:4]) != 42 {
		return 1
	}
	offset := uint64(order.Uint32(data[4:8]))
	if offset < 8 || offset+2 > uint64(len(data)) {
		return 1
	}
	position := int(offset)
	count := int(order.Uint16(data[position : position+2]))
	position += 2
	if count > (len(data)-position)/12 {
		return 1
	}
	for index := 0; index < count; index++ {
		entry := data[position+index*12 : position+(index+1)*12]
		if order.Uint16(entry[:2]) != 0x0112 {
			continue
		}
		if order.Uint16(entry[2:4]) != 3 || order.Uint32(entry[4:8]) != 1 {
			return 1
		}
		orientation := int(order.Uint16(entry[8:10]))
		if orientation >= 1 && orientation <= 8 {
			return orientation
		}
		return 1
	}
	return 1
}

func orientImage(source image.Image, orientation int) image.Image {
	if orientation < 2 || orientation > 8 {
		return source
	}
	bounds := source.Bounds()
	width, height := bounds.Dx(), bounds.Dy()
	outputWidth, outputHeight := width, height
	if orientation >= 5 {
		outputWidth, outputHeight = height, width
	}
	output := image.NewNRGBA(image.Rect(0, 0, outputWidth, outputHeight))
	for y := 0; y < height; y++ {
		for x := 0; x < width; x++ {
			destinationX, destinationY := x, y
			switch orientation {
			case 2:
				destinationX = width - 1 - x
			case 3:
				destinationX, destinationY = width-1-x, height-1-y
			case 4:
				destinationY = height - 1 - y
			case 5:
				destinationX, destinationY = y, x
			case 6:
				destinationX, destinationY = height-1-y, x
			case 7:
				destinationX, destinationY = height-1-y, width-1-x
			case 8:
				destinationX, destinationY = y, width-1-x
			}
			output.Set(destinationX, destinationY, source.At(bounds.Min.X+x, bounds.Min.Y+y))
		}
	}
	return output
}

func (s *Server) thumbnail(w http.ResponseWriter, r *http.Request, m store.Media, width int) {
	path, contentType, err := s.cachedThumbnail(r.Context(), m, width)
	if err != nil {
		if errors.Is(err, store.ErrRateLimited) {
			w.Header().Set("Retry-After", "2")
		}
		s.failure(w, r, err)
		return
	}
	file, err := os.Open(path)
	if err != nil {
		s.failure(w, r, err)
		return
	}
	defer file.Close()
	w.Header().Set("Content-Type", contentType)
	w.Header().Set("Content-Disposition", "inline")
	w.Header().Set("ETag", `"thumbnail-`+thumbnailKey(m, width)+`"`)
	http.ServeContent(w, r, m.Name, time.Time{}, file)
}
