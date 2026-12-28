package jsonfeed

import (
	"encoding/json"
	"errors"
	"time"

	"github.com/zewelor/feedway/internal/entry"
)

const version = "https://jsonfeed.org/version/1.1"

type feedHeader struct {
	Version     string `json:"version"`
	Title       string `json:"title"`
	HomePageURL string `json:"home_page_url,omitempty"`
	FeedURL     string `json:"feed_url,omitempty"`
}

type item struct {
	ID            string       `json:"id"`
	URL           string       `json:"url"`
	Title         *string      `json:"title,omitempty"`
	ContentHTML   string       `json:"content_html"`
	DatePublished string       `json:"date_published"`
	Attachments   []attachment `json:"attachments,omitempty"`
}

type attachment struct {
	URL      string `json:"url"`
	MIMEType string `json:"mime_type"`
}

func Marshal(
	entries []entry.Published,
	omitted bool,
	baseURL string,
	selected *entry.Feed,
	maxItems, maxBytes int,
) ([]byte, error) {
	if maxItems < 1 {
		return nil, errors.New("maximum feed entries must be positive")
	}
	header := feedHeader{Version: version, Title: "Feedway"}
	path := "/feed.json"
	if selected != nil {
		header.Title = selected.String()
		path = "/feeds/" + selected.String() + "/feed.json"
	}
	if baseURL != "" {
		header.HomePageURL = baseURL + "/"
		header.FeedURL = baseURL + path
	}
	encodedHeader, err := json.Marshal(header)
	if err != nil {
		return nil, err
	}
	// Continue the header object with the items array and truncation metadata.
	prefix := append(encodedHeader[:len(encodedHeader)-1], `,"items":[`...)
	const complete = `],"_feedway":{"truncated":false}}`
	const truncated = `],"_feedway":{"truncated":true}}`
	if len(prefix)+len(complete) > maxBytes {
		return nil, errors.New("maximum feed size is smaller than an empty feed")
	}

	limit := min(len(entries), maxItems)
	items := make([][]byte, 0, limit)
	size := len(prefix)
	for index, published := range entries[:limit] {
		candidate := item{
			ID:            published.ID,
			URL:           baseURL + "/entries/" + published.ID,
			Title:         published.Title,
			ContentHTML:   published.ContentHTML.String(),
			DatePublished: published.CreatedAt.UTC().Format(time.RFC3339Nano),
		}
		if published.HasDataJSON {
			candidate.Attachments = []attachment{{
				URL:      candidate.URL + "/data.json",
				MIMEType: "application/json",
			}}
		}
		encoded, err := json.Marshal(candidate)
		if err != nil {
			return nil, err
		}

		nextSize := size + len(encoded)
		if index > 0 {
			nextSize++ // comma
		}
		suffix := truncated
		if !omitted && index+1 == len(entries) {
			suffix = complete
		}
		if nextSize+len(suffix) > maxBytes {
			break
		}
		items = append(items, encoded)
		size = nextSize
	}

	suffix := complete
	if omitted || len(items) < len(entries) {
		suffix = truncated
	}
	body := make([]byte, 0, size+len(suffix))
	body = append(body, prefix...)
	for i, encoded := range items {
		if i > 0 {
			body = append(body, ',')
		}
		body = append(body, encoded...)
	}
	return append(body, suffix...), nil
}
