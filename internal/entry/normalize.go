package entry

import (
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"strings"
	"unicode/utf8"

	"github.com/microcosm-cc/bluemonday"
)

const (
	maxTitleCharacters  = 1000
	maxContentHTMLBytes = 256 * 1024
)

var htmlPolicy = bluemonday.UGCPolicy()

type Values struct {
	ContentHash string
	Feed        *Feed
	Title       *string
	ContentHTML HTML
	DataJSON    JSON
}

type HTML struct {
	value string
}

func (h HTML) String() string {
	return h.value
}

func Normalize(title, contentHTML string, dataJSON json.RawMessage) (Values, error) {
	title = normalizeWhitespace(title)
	if utf8.RuneCountInString(title) > maxTitleCharacters {
		return Values{}, errors.New("title must not exceed 1000 characters")
	}

	contentHTML = normalizeWhitespace(contentHTML)
	if contentHTML == "" {
		return Values{}, errors.New("content_html is required")
	}
	if len(contentHTML) > maxContentHTMLBytes {
		return Values{}, errors.New("content_html must not exceed 256 KiB")
	}

	contentHTML = strings.TrimSpace(htmlPolicy.Sanitize(contentHTML))
	if contentHTML == "" {
		return Values{}, errors.New("content_html is empty after sanitization")
	}
	if len(contentHTML) > maxContentHTMLBytes {
		return Values{}, errors.New("sanitized content_html must not exceed 256 KiB")
	}

	var normalizedTitle *string
	if title != "" {
		normalizedTitle = &title
	}
	data, err := parseJSON(dataJSON)
	if err != nil {
		return Values{}, err
	}

	return Values{
		ContentHash: contentHash(title, contentHTML),
		Title:       normalizedTitle,
		ContentHTML: HTML{value: contentHTML},
		DataJSON:    data,
	}, nil
}

func ParseHTML(contentHTML string) (HTML, error) {
	if contentHTML == "" {
		return HTML{}, errors.New("content_html is required")
	}
	if len(contentHTML) > maxContentHTMLBytes {
		return HTML{}, errors.New("content_html must not exceed 256 KiB")
	}
	sanitized := strings.TrimSpace(htmlPolicy.Sanitize(contentHTML))
	if sanitized == "" {
		return HTML{}, errors.New("content_html is empty after sanitization")
	}
	if len(sanitized) > maxContentHTMLBytes {
		return HTML{}, errors.New("sanitized content_html must not exceed 256 KiB")
	}

	return HTML{value: sanitized}, nil
}

func contentHash(title, contentHTML string) string {
	input := []byte("feedway-entry-v1")
	input = binary.BigEndian.AppendUint64(input, uint64(len(title)))
	input = append(input, title...)
	input = binary.BigEndian.AppendUint64(input, uint64(len(contentHTML)))
	input = append(input, contentHTML...)
	sum := sha256.Sum256(input)

	return "sha256-v1:" + hex.EncodeToString(sum[:])
}

func normalizeWhitespace(value string) string {
	value = strings.ReplaceAll(value, "\r\n", "\n")
	value = strings.ReplaceAll(value, "\r", "\n")

	return strings.TrimSpace(value)
}
