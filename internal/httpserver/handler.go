package httpserver

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"html/template"
	"io"
	"log/slog"
	"mime"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/zewelor/feedway/internal/entry"
)

const (
	readinessTimeout = 2 * time.Second
	// maxFeedBytes caps the JSON Feed and budgets raw HTML read from the database.
	maxFeedBytes              = 4 * 1024 * 1024
	htmlContentSecurityPolicy = "default-src 'none'; img-src https: http:; style-src 'unsafe-inline'; base-uri 'none'; form-action 'none'; frame-ancestors 'none'"
)

type errorResponse struct {
	Error string `json:"error"`
}

type entryRequest struct {
	Feed        *string         `json:"feed"`
	Title       string          `json:"title"`
	ContentHTML string          `json:"content_html"`
	DataJSON    json.RawMessage `json:"data_json"`
}

type entryResponse struct {
	Result string `json:"result"`
	ID     string `json:"id"`
}

type entryPageData struct {
	Title       *string
	ContentHTML template.HTML
}

var entryPageTemplate = template.Must(template.New("entry").Parse(`<!doctype html>
<html>
<head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width, initial-scale=1">
<title>{{if .Title}}{{.Title}}{{else}}Feedway{{end}}</title>
</head>
<body>
<article>
{{if .Title}}<h1>{{.Title}}</h1>
{{end}}{{.ContentHTML}}
</article>
</body>
</html>
`))

type databasePinger interface {
	Ping(context.Context) error
}

type publishEntry func(context.Context, entry.Values) (string, bool, error)
type loadEntry func(context.Context, string) (entry.Published, bool, error)
type loadEntryData func(context.Context, string) ([]byte, bool, error)
type loadFeed func(context.Context, *entry.Feed) ([]byte, error)

func newHandler(
	apiToken string,
	readiness *readiness,
	publish publishEntry,
	loadOne loadEntry,
	loadData loadEntryData,
	load loadFeed,
	list loadFeeds,
	logger *slog.Logger,
) http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /{$}", homePage(list, logger))
	mux.HandleFunc("GET /healthz", health)
	mux.HandleFunc("GET /readyz", readiness.handle(logger))
	mux.Handle("POST /api/v1/entries", authenticate(
		apiToken,
		requireJSON(http.HandlerFunc(entries(publish, logger))),
	))
	mux.HandleFunc("GET /entries/{id}", entryPage(loadOne, logger))
	mux.HandleFunc("GET /entries/{id}/data.json", entryData(loadData, logger))
	mux.HandleFunc("GET /feed.json", feed(load, logger))
	mux.HandleFunc("GET /feeds/{feed}/feed.json", feed(load, logger))

	return logRequests(logger, mux)
}

func entryData(load loadEntryData, logger *slog.Logger) http.HandlerFunc {
	return func(response http.ResponseWriter, request *http.Request) {
		body, found, err := load(request.Context(), request.PathValue("id"))
		if err != nil {
			logger.ErrorContext(request.Context(), "load entry data", "error", err)
			http.Error(response, "internal server error", http.StatusInternalServerError)
			return
		}
		if !found {
			http.NotFound(response, request)
			return
		}
		response.Header().Set("Content-Type", "application/json; charset=utf-8")
		response.Header().Set("Content-Length", strconv.Itoa(len(body)))
		response.Header().Set("X-Content-Type-Options", "nosniff")
		response.WriteHeader(http.StatusOK)
		if request.Method == http.MethodHead {
			return
		}
		if _, err := response.Write(body); err != nil {
			return
		}
	}
}

func entryPage(load loadEntry, logger *slog.Logger) http.HandlerFunc {
	return func(response http.ResponseWriter, request *http.Request) {
		published, found, err := load(request.Context(), request.PathValue("id"))
		if err != nil {
			logger.ErrorContext(request.Context(), "load entry", "error", err)
			http.Error(response, "internal server error", http.StatusInternalServerError)
			return
		}
		if !found {
			http.NotFound(response, request)
			return
		}

		var body bytes.Buffer
		if err := entryPageTemplate.Execute(&body, entryPageData{
			Title:       published.Title,
			ContentHTML: template.HTML(published.ContentHTML.String()),
		}); err != nil {
			logger.ErrorContext(request.Context(), "render entry", "error", err)
			http.Error(response, "internal server error", http.StatusInternalServerError)
			return
		}

		writeHTML(response, request, body.Bytes())
	}
}

func writeHTML(response http.ResponseWriter, request *http.Request, body []byte) {
	response.Header().Set("Content-Type", "text/html; charset=utf-8")
	response.Header().Set("Content-Length", strconv.Itoa(len(body)))
	response.Header().Set("X-Content-Type-Options", "nosniff")
	response.Header().Set("Content-Security-Policy", htmlContentSecurityPolicy)
	response.WriteHeader(http.StatusOK)
	if request.Method == http.MethodHead {
		return
	}
	if _, err := response.Write(body); err != nil {
		return
	}
}

func feed(load loadFeed, logger *slog.Logger) http.HandlerFunc {
	return func(response http.ResponseWriter, request *http.Request) {
		var selected *entry.Feed
		if name := request.PathValue("feed"); name != "" {
			parsed, err := entry.ParseFeed(name)
			if err != nil {
				writeError(response, http.StatusBadRequest, err.Error())
				return
			}
			selected = &parsed
		}
		body, err := load(request.Context(), selected)
		if err != nil {
			logger.ErrorContext(request.Context(), "load feed", "error", err)
			writeError(response, http.StatusInternalServerError, "internal server error")
			return
		}
		hash := sha256.Sum256(body)
		etag := fmt.Sprintf(`"%x"`, hash)
		response.Header().Set("Content-Type", "application/feed+json; charset=utf-8")
		response.Header().Set("Cache-Control", "public, max-age=60, must-revalidate")
		response.Header().Set("X-Content-Type-Options", "nosniff")
		response.Header().Set("ETag", etag)
		response.Header().Set("Content-Length", strconv.Itoa(len(body)))

		if matchesIfNoneMatch(request.Header.Values("If-None-Match"), etag) {
			response.WriteHeader(http.StatusNotModified)
			return
		}
		if request.Method == http.MethodHead {
			response.WriteHeader(http.StatusOK)
			return
		}

		response.WriteHeader(http.StatusOK)
		if _, err := response.Write(body); err != nil {
			return
		}
	}
}

// matchesIfNoneMatch uses weak comparison and ignores malformed field values.
func matchesIfNoneMatch(values []string, etag string) bool {
	value := strings.Trim(strings.Join(values, ","), " \t")
	if value == "*" {
		return true
	}

	matched := false
	for value != "" {
		if value[0] == ',' {
			value = strings.Trim(value[1:], " \t")
			continue
		}
		value = strings.TrimPrefix(value, "W/")
		if !strings.HasPrefix(value, `"`) {
			return false
		}
		opaque, remaining, found := strings.Cut(value[1:], `"`)
		if !found {
			return false
		}
		for index := range len(opaque) {
			if opaque[index] < 0x21 || opaque[index] == 0x7f {
				return false
			}
		}
		matched = matched || `"`+opaque+`"` == etag
		value = strings.Trim(remaining, " \t")
		if value != "" && value[0] != ',' {
			return false
		}
	}
	return matched
}

func health(response http.ResponseWriter, _ *http.Request) {
	response.WriteHeader(http.StatusOK)
}

func (r *readiness) handle(logger *slog.Logger) http.HandlerFunc {
	return func(response http.ResponseWriter, request *http.Request) {
		if r.isShuttingDown.Load() {
			writeError(response, http.StatusServiceUnavailable, "not ready")
			return
		}

		if err := pingDatabase(request.Context(), r.database, readinessTimeout); err != nil {
			logger.WarnContext(request.Context(), "readiness check failed", "error", err)
			writeError(response, http.StatusServiceUnavailable, "not ready")
			return
		}

		response.WriteHeader(http.StatusOK)
	}
}

func pingDatabase(ctx context.Context, database databasePinger, timeout time.Duration) error {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	return database.Ping(ctx)
}

func entries(publish publishEntry, logger *slog.Logger) http.HandlerFunc {
	return func(response http.ResponseWriter, request *http.Request) {
		var input entryRequest
		decoder := json.NewDecoder(request.Body)
		decoder.DisallowUnknownFields()
		if err := decoder.Decode(&input); err != nil {
			writeDecodeError(response, err)
			return
		}
		if err := decoder.Decode(&struct{}{}); !errors.Is(err, io.EOF) {
			writeDecodeError(response, err)
			return
		}

		values, err := entry.Normalize(input.Title, input.ContentHTML, input.DataJSON)
		if err != nil {
			writeError(response, http.StatusUnprocessableEntity, err.Error())
			return
		}
		if input.Feed != nil {
			selected, err := entry.ParseFeed(*input.Feed)
			if err != nil {
				writeError(response, http.StatusUnprocessableEntity, err.Error())
				return
			}
			values.Feed = &selected
		}

		id, created, err := publish(request.Context(), values)
		if err != nil {
			logger.ErrorContext(request.Context(), "publish entry", "error", err)
			writeError(response, http.StatusInternalServerError, "internal server error")
			return
		}

		result := "deduplicated"
		status := http.StatusOK
		if created {
			result = "created"
			status = http.StatusCreated
		}

		logger.InfoContext(
			request.Context(),
			"entry published",
			"id", id,
			"result", result,
		)
		writeJSON(response, status, entryResponse{
			Result: result,
			ID:     id,
		})
	}
}

func writeDecodeError(response http.ResponseWriter, err error) {
	var maxBytesError *http.MaxBytesError
	if errors.As(err, &maxBytesError) {
		writeError(response, http.StatusRequestEntityTooLarge, "request body is too large")
		return
	}
	writeError(response, http.StatusBadRequest, "request body is invalid")
}

func requireJSON(next http.Handler) http.Handler {
	return http.HandlerFunc(func(response http.ResponseWriter, request *http.Request) {
		mediaType, _, err := mime.ParseMediaType(request.Header.Get("Content-Type"))
		if err != nil || mediaType != "application/json" {
			writeError(response, http.StatusUnsupportedMediaType, "Content-Type must be application/json")
			return
		}

		request.Body = http.MaxBytesReader(response, request.Body, requestMaxBytes)
		next.ServeHTTP(response, request)
	})
}

func writeError(response http.ResponseWriter, status int, message string) {
	writeJSON(response, status, errorResponse{Error: message})
}

func writeJSON(response http.ResponseWriter, status int, value any) {
	response.Header().Set("Content-Type", "application/json; charset=utf-8")
	body, err := json.Marshal(value)
	if err != nil {
		response.WriteHeader(http.StatusInternalServerError)
		return
	}

	response.WriteHeader(status)
	if _, err := response.Write(append(body, '\n')); err != nil {
		return
	}
}

func logRequests(logger *slog.Logger, next http.Handler) http.Handler {
	return http.HandlerFunc(func(response http.ResponseWriter, request *http.Request) {
		startedAt := time.Now()
		recorder := &statusRecorder{
			ResponseWriter: response,
			status:         http.StatusOK,
		}

		next.ServeHTTP(recorder, request)

		isSuccessfulProbe := recorder.status == http.StatusOK &&
			(request.Pattern == "GET /healthz" || request.Pattern == "GET /readyz")
		if isSuccessfulProbe {
			return
		}

		logger.InfoContext(
			request.Context(),
			"HTTP request",
			"method", request.Method,
			"path", request.URL.Path,
			"status", recorder.status,
			"duration", time.Since(startedAt),
		)
	})
}

type statusRecorder struct {
	http.ResponseWriter
	status      int
	wroteHeader bool
}

func (r *statusRecorder) WriteHeader(status int) {
	if r.wroteHeader {
		return
	}
	r.wroteHeader = true
	r.status = status
	r.ResponseWriter.WriteHeader(status)
}
