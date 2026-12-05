package web

import (
	"archive/zip"
	"bytes"
	"errors"
	"image"
	"image/gif"
	"mime"
	"net/http"
	"path/filepath"
	"strings"
	"unicode/utf8"

	"github.com/hoshimoe/hoshiki/internal/store"
)

var errUploadBusy = errors.New("image decoder is busy")
var errUploadTooLarge = errors.New("upload exceeds its size limit")

type normalizedUpload struct {
	Data      []byte
	MIME      string
	Extension string
}

// normalizeUploadedFile identifies the bytes and checks the supplied filename
// and MIME type before encoding images or retaining a downloadable attachment.
func normalizeUploadedFile(data []byte, filename, declared string) (normalizedUpload, error) {
	var result normalizedUpload
	if len(data) == 0 {
		return result, store.ErrInvalid
	}
	if len(data) > 10<<20 {
		return result, errUploadTooLarge
	}
	extension := strings.ToLower(filepath.Ext(filename))
	if dimensions, format, err := image.DecodeConfig(bytes.NewReader(data)); err == nil {
		if !imageDimensionsAllowed(dimensions.Width, dimensions.Height) {
			return result, store.ErrInvalid
		}
		var expected string
		var extensions []string
		switch format {
		case "jpeg":
			expected, extensions = "image/jpeg", []string{".jpg", ".jpeg"}
		case "png":
			expected, extensions = "image/png", []string{".png"}
		case "gif":
			expected, extensions = "image/gif", []string{".gif"}
		case "webp":
			expected, extensions = "image/webp", []string{".webp"}
		default:
			return result, store.ErrInvalid
		}
		if !oneOf(extension, extensions) || !declaredMatches(declared, expected) {
			return result, store.ErrInvalid
		}
		select {
		case imageJobs <- struct{}{}:
			defer func() { <-imageJobs }()
		default:
			return result, errUploadBusy
		}
		if format == "gif" {
			if !boundedGIF(data, dimensions.Width, dimensions.Height) {
				return result, store.ErrInvalid
			}
			animation, err := gif.DecodeAll(bytes.NewReader(data))
			if err != nil {
				return result, store.ErrInvalid
			}
			var output bytes.Buffer
			if gif.EncodeAll(&output, animation) != nil {
				return result, store.ErrInvalid
			}
			result = normalizedUpload{Data: output.Bytes(), MIME: expected, Extension: ".gif"}
		} else {
			img, _, err := image.Decode(bytes.NewReader(data))
			if err != nil {
				return result, store.ErrInvalid
			}
			if format == "jpeg" {
				img = orientImage(img, jpegOrientation(data))
			}
			encoded, contentType, suffix, err := encodeStaticImage(img, format)
			if err != nil {
				return result, store.ErrInvalid
			}
			result = normalizedUpload{Data: encoded, MIME: contentType, Extension: suffix}
		}
		if len(result.Data) > maxImageBytes {
			return normalizedUpload{}, errUploadTooLarge
		}
		return result, nil
	}

	switch extension {
	case ".pdf":
		tail := data
		if len(tail) > 1024 {
			tail = tail[len(tail)-1024:]
		}
		if !bytes.HasPrefix(data, []byte("%PDF-")) || !bytes.Contains(tail, []byte("%%EOF")) || !declaredMatches(declared, "application/pdf") {
			return result, store.ErrInvalid
		}
		result.MIME = "application/pdf"
	case ".txt":
		if !plainText(data) || !declaredMatches(declared, "text/plain") {
			return result, store.ErrInvalid
		}
		result.MIME = "text/plain; charset=utf-8"
	case ".zip":
		if !bytes.HasPrefix(data, []byte("PK\x03\x04")) && !bytes.HasPrefix(data, []byte("PK\x05\x06")) {
			return result, store.ErrInvalid
		}
		if _, err := zip.NewReader(bytes.NewReader(data), int64(len(data))); err != nil || !declaredMatches(declared, "application/zip") {
			return result, store.ErrInvalid
		}
		result.MIME = "application/zip"
	default:
		return result, store.ErrInvalid
	}
	result.Data, result.Extension = data, extension
	return result, nil
}

func oneOf(value string, choices []string) bool {
	for _, choice := range choices {
		if value == choice {
			return true
		}
	}
	return false
}

func declaredMatches(declared, expected string) bool {
	if declared == "" {
		return true
	}
	contentType, _, err := mime.ParseMediaType(declared)
	return err == nil && (contentType == expected || contentType == "application/octet-stream" || (expected == "application/zip" && contentType == "application/x-zip-compressed"))
}

func plainText(data []byte) bool {
	if !utf8.Valid(data) {
		return false
	}
	for _, value := range data {
		if value < 32 && value != '\n' && value != '\r' && value != '\t' {
			return false
		}
	}
	return strings.HasPrefix(http.DetectContentType(data), "text/plain")
}
