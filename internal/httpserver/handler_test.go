package httpserver

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/zewelor/feedway/internal/entry"
)

const testAPIToken = "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"

func TestHandler(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name           string
		method         string
		path           string
		body           string
		headers        map[string]string
		expectedStatus int
		expectedError  string
		expectedAllow  string
		skipLog        bool
	}{
		{
			name:           "health is public",
			method:         http.MethodGet,
			path:           "/healthz",
			expectedStatus: http.StatusOK,
			skipLog:        true,
		},
		{
			name:           "publishing requires authorization",
			method:         http.MethodPost,
			path:           "/api/v1/entries",
			expectedStatus: http.StatusUnauthorized,
			expectedError:  "unauthorized",
		},
		{
			name:   "publishing rejects invalid token",
			method: http.MethodPost,
			path:   "/api/v1/entries",
			headers: map[string]string{
				"Authorization": "Bearer invalid",
			},
			expectedStatus: http.StatusUnauthorized,
			expectedError:  "unauthorized",
		},
		{
			name:   "publishing rejects wrong authorization scheme",
			method: http.MethodPost,
			path:   "/api/v1/entries",
			headers: map[string]string{
				"Authorization": "Basic " + testAPIToken,
			},
			expectedStatus: http.StatusUnauthorized,
			expectedError:  "unauthorized",
		},
		{
			name:   "publishing rejects authorization without separator",
			method: http.MethodPost,
			path:   "/api/v1/entries",
			headers: map[string]string{
				"Authorization": "Bearer" + testAPIToken,
			},
			expectedStatus: http.StatusUnauthorized,
			expectedError:  "unauthorized",
		},
		{
			name:   "publishing rejects extra authorization whitespace",
			method: http.MethodPost,
			path:   "/api/v1/entries",
			headers: map[string]string{
				"Authorization": "Bearer  " + testAPIToken,
			},
			expectedStatus: http.StatusUnauthorized,
			expectedError:  "unauthorized",
		},
		{
			name:   "publishing rejects token with valid prefix",
			method: http.MethodPost,
			path:   "/api/v1/entries",
			headers: map[string]string{
				"Authorization": "Bearer " + testAPIToken + "0",
			},
			expectedStatus: http.StatusUnauthorized,
			expectedError:  "unauthorized",
		},
		{
			name:   "publishing requires JSON",
			method: http.MethodPost,
			path:   "/api/v1/entries",
			headers: map[string]string{
				"Authorization": "Bearer " + testAPIToken,
				"Content-Type":  "text/plain",
			},
			expectedStatus: http.StatusUnsupportedMediaType,
			expectedError:  "Content-Type must be application/json",
		},
		{
			name:   "publishing accepts JSON media type parameters",
			method: http.MethodPost,
			path:   "/api/v1/entries",
			body:   `{"content_html":"<p>content</p>"}`,
			headers: map[string]string{
				"Authorization": "Bearer " + testAPIToken,
				"Content-Type":  "application/json; charset=utf-8",
			},
			expectedStatus: http.StatusCreated,
		},
		{
			name:   "publishing limits request body",
			method: http.MethodPost,
			path:   "/api/v1/entries",
			body:   `{"content_html":"` + strings.Repeat("a", requestMaxBytes) + `"}`,
			headers: map[string]string{
				"Authorization": "Bearer " + testAPIToken,
				"Content-Type":  "application/json",
			},
			expectedStatus: http.StatusRequestEntityTooLarge,
			expectedError:  "request body is too large",
		},
		{
			name:           "unknown route is not found",
			method:         http.MethodGet,
			path:           "/missing",
			expectedStatus: http.StatusNotFound,
		},
		{
			name:           "unsupported method is rejected",
			method:         http.MethodPost,
			path:           "/healthz",
			expectedStatus: http.StatusMethodNotAllowed,
			expectedAllow:  "GET, HEAD",
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()

			request := httptest.NewRequest(test.method, test.path, strings.NewReader(test.body))
			for name, value := range test.headers {
				request.Header.Set(name, value)
			}
			response := httptest.NewRecorder()
			var logs bytes.Buffer
			logger := slog.New(slog.NewJSONHandler(&logs, nil))
			readiness := &readiness{
				database: pinger{},
			}

			newHandler(
				testAPIToken,
				readiness,
				func(context.Context, entry.Values) (string, bool, error) {
					return "stored-id", true, nil
				},
				testEntry,
				testEntryData,
				testFeed,
				nil,
				logger,
			).ServeHTTP(response, request)

			if response.Code != test.expectedStatus {
				t.Fatalf("status = %d, want %d", response.Code, test.expectedStatus)
			}
			if test.expectedError != "" {
				var body errorResponse
				if err := json.NewDecoder(response.Body).Decode(&body); err != nil {
					t.Fatalf("decode error response: %v", err)
				}
				if body.Error != test.expectedError {
					t.Fatalf("error = %q, want %q", body.Error, test.expectedError)
				}
			}
			if response.Header().Get("Allow") != test.expectedAllow {
				t.Fatalf(
					"Allow = %q, want %q",
					response.Header().Get("Allow"),
					test.expectedAllow,
				)
			}

			if test.skipLog && logs.Len() != 0 {
				t.Fatalf("logs = %q, want no access log", logs.String())
			}
			if !test.skipLog && logs.Len() == 0 {
				t.Fatal("access log is empty")
			}
			if strings.Contains(logs.String(), testAPIToken) || strings.Contains(logs.String(), test.body) && test.body != "" {
				t.Fatal("logs contain a secret or request body")
			}
		})
	}
}

func TestRequestLogging(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name           string
		pattern        string
		method         string
		target         string
		expectedPath   string
		expectedStatus int
	}{
		{
			name:           "dynamic path",
			pattern:        "GET /entries/{id}",
			method:         http.MethodGet,
			target:         "/entries/sha256-v1:test?token=secret",
			expectedPath:   "/entries/sha256-v1:test",
			expectedStatus: http.StatusOK,
		},
		{
			name:           "unknown path",
			pattern:        "GET /healthz",
			method:         http.MethodGet,
			target:         "/favicon.ico?token=secret",
			expectedPath:   "/favicon.ico",
			expectedStatus: http.StatusNotFound,
		},
		{
			name:           "unsupported method",
			pattern:        "GET /healthz",
			method:         http.MethodPost,
			target:         "/healthz?token=secret",
			expectedPath:   "/healthz",
			expectedStatus: http.StatusMethodNotAllowed,
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()

			mux := http.NewServeMux()
			mux.HandleFunc(test.pattern, func(http.ResponseWriter, *http.Request) {})

			var logs bytes.Buffer
			logger := slog.New(slog.NewJSONHandler(&logs, nil))
			request := httptest.NewRequest(test.method, test.target, nil)
			response := httptest.NewRecorder()

			logRequests(logger, mux).ServeHTTP(response, request)

			if response.Code != test.expectedStatus {
				t.Fatalf("status = %d, want %d", response.Code, test.expectedStatus)
			}
			var logged struct {
				Method string `json:"method"`
				Path   string `json:"path"`
				Status int    `json:"status"`
			}
			if err := json.NewDecoder(&logs).Decode(&logged); err != nil {
				t.Fatalf("decode log: %v", err)
			}
			if logged.Method != test.method {
				t.Errorf("method = %q, want %q", logged.Method, test.method)
			}
			if logged.Path != test.expectedPath {
				t.Errorf("path = %q, want %q", logged.Path, test.expectedPath)
			}
			if logged.Status != test.expectedStatus {
				t.Errorf("logged status = %d, want %d", logged.Status, test.expectedStatus)
			}
			if strings.Contains(logs.String(), "secret") {
				t.Fatal("log contains query string")
			}
			if strings.Contains(logs.String(), `"route":`) {
				t.Fatal("log contains redundant route")
			}
		})
	}
}

func TestAuthenticateRejectsMultipleAuthorizationHeaders(t *testing.T) {
	t.Parallel()

	request := httptest.NewRequest(http.MethodPost, "/api/v1/entries", nil)
	request.Header.Add("Authorization", "Bearer "+testAPIToken)
	request.Header.Add("Authorization", "Bearer invalid")
	response := httptest.NewRecorder()

	authenticate(testAPIToken, http.HandlerFunc(func(response http.ResponseWriter, _ *http.Request) {
		response.WriteHeader(http.StatusNoContent)
	})).ServeHTTP(response, request)

	if response.Code != http.StatusUnauthorized {
		t.Fatalf("status = %d, want %d", response.Code, http.StatusUnauthorized)
	}
}

func TestReadiness(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name                   string
		databaseError          error
		isShuttingDown         bool
		expectedStatus         int
		expectLog              bool
		expectedReadinessError string
	}{
		{
			name:           "ready",
			expectedStatus: http.StatusOK,
		},
		{
			name:                   "database unavailable",
			databaseError:          errors.New("database unavailable"),
			expectedStatus:         http.StatusServiceUnavailable,
			expectLog:              true,
			expectedReadinessError: "database unavailable",
		},
		{
			name:           "shutting down",
			isShuttingDown: true,
			expectedStatus: http.StatusServiceUnavailable,
			expectLog:      true,
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()

			var logs bytes.Buffer
			logger := slog.New(slog.NewJSONHandler(&logs, nil))
			readiness := &readiness{
				database: pinger{err: test.databaseError},
			}
			readiness.isShuttingDown.Store(test.isShuttingDown)
			request := httptest.NewRequest(http.MethodGet, "/readyz", nil)
			response := httptest.NewRecorder()

			newHandler(
				testAPIToken,
				readiness,
				func(context.Context, entry.Values) (string, bool, error) {
					return "stored-id", true, nil
				},
				testEntry,
				testEntryData,
				testFeed,
				nil,
				logger,
			).ServeHTTP(response, request)

			if response.Code != test.expectedStatus {
				t.Fatalf("status = %d, want %d", response.Code, test.expectedStatus)
			}
			if test.expectLog && logs.Len() == 0 {
				t.Fatal("access log is empty")
			}
			if !test.expectLog && logs.Len() != 0 {
				t.Fatalf("logs = %q, want no access log", logs.String())
			}
			if test.expectedReadinessError != "" && !strings.Contains(
				logs.String(),
				`"msg":"readiness check failed","error":"`+test.expectedReadinessError+`"`,
			) {
				t.Fatalf("logs = %q, want readiness error %q", logs.String(), test.expectedReadinessError)
			}
		})
	}
}

func TestPublishEntry(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name           string
		body           string
		created        bool
		publishError   error
		expectedStatus int
		expectedResult string
		expectedError  string
	}{
		{
			name:           "created",
			body:           `{"title":" title ","content_html":"<p onclick=\"bad\">content</p>"}`,
			created:        true,
			expectedStatus: http.StatusCreated,
			expectedResult: "created",
		},
		{
			name:           "deduplicated",
			body:           `{"content_html":"<p>content</p>"}`,
			expectedStatus: http.StatusOK,
			expectedResult: "deduplicated",
		},
		{
			name:           "missing content",
			body:           `{}`,
			expectedStatus: http.StatusUnprocessableEntity,
			expectedError:  "content_html is required",
		},
		{
			name:           "json only is rejected",
			body:           `{"data_json":{}}`,
			expectedStatus: http.StatusUnprocessableEntity,
			expectedError:  "content_html is required",
		},
		{
			name:           "null data is absent",
			body:           `{"content_html":"content","data_json":null}`,
			expectedStatus: http.StatusOK,
			expectedResult: "deduplicated",
		},
		{
			name:           "old field name is rejected",
			body:           `{"content_html":"content","json_data":{}}`,
			expectedStatus: http.StatusBadRequest,
			expectedError:  "request body is invalid",
		},
		{
			name:           "malformed data",
			body:           `{"content_html":"content","data_json":{]}`,
			expectedStatus: http.StatusBadRequest,
			expectedError:  "request body is invalid",
		},
		{
			name:           "duplicate data keys",
			body:           `{"content_html":"content","data_json":{"a":1,"a":2}}`,
			expectedStatus: http.StatusOK,
			expectedResult: "deduplicated",
		},
		{
			name:           "data size limit",
			body:           `{"content_html":"content","data_json":"` + strings.Repeat("x", 256*1024) + `"}`,
			expectedStatus: http.StatusUnprocessableEntity,
			expectedError:  "data_json must not exceed 256 KiB",
		},
		{
			name:           "unknown field",
			body:           `{"content_html":"content","id":"client-id"}`,
			expectedStatus: http.StatusBadRequest,
			expectedError:  "request body is invalid",
		},
		{
			name:           "trailing JSON",
			body:           `{"content_html":"content"} {}`,
			expectedStatus: http.StatusBadRequest,
			expectedError:  "request body is invalid",
		},
		{
			name:           "database error",
			body:           `{"content_html":"content"}`,
			publishError:   errors.New("database error"),
			expectedStatus: http.StatusInternalServerError,
			expectedError:  "internal server error",
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()

			request := httptest.NewRequest(
				http.MethodPost,
				"/api/v1/entries",
				strings.NewReader(test.body),
			)
			request.Header.Set("Authorization", "Bearer "+testAPIToken)
			request.Header.Set("Content-Type", "application/json")
			response := httptest.NewRecorder()
			var published entry.Values
			publish := func(_ context.Context, values entry.Values) (string, bool, error) {
				published = values
				return "stored-id", test.created, test.publishError
			}

			newHandler(
				testAPIToken,
				&readiness{database: pinger{}},
				publish,
				testEntry,
				testEntryData,
				testFeed,
				nil,
				slog.New(slog.NewTextHandler(io.Discard, nil)),
			).ServeHTTP(response, request)

			if response.Code != test.expectedStatus {
				t.Fatalf("status = %d, want %d", response.Code, test.expectedStatus)
			}
			if test.expectedError != "" {
				var body errorResponse
				if err := json.NewDecoder(response.Body).Decode(&body); err != nil {
					t.Fatalf("decode error response: %v", err)
				}
				if body.Error != test.expectedError {
					t.Fatalf("error = %q, want %q", body.Error, test.expectedError)
				}
				return
			}

			var body entryResponse
			if err := json.NewDecoder(response.Body).Decode(&body); err != nil {
				t.Fatalf("decode response: %v", err)
			}
			if body.Result != test.expectedResult {
				t.Errorf("result = %q, want %q", body.Result, test.expectedResult)
			}
			if body.ID != "stored-id" {
				t.Errorf("ID = %q, want %q", body.ID, "stored-id")
			}
			if published.ContentHash == "" {
				t.Fatal("publication has no content hash")
			}
		})
	}
}

func TestEntryPage(t *testing.T) {
	t.Parallel()

	title := "<Daily & report>"
	contentHTML, err := entry.ParseHTML("<p>content</p>")
	if err != nil {
		t.Fatalf("ParseHTML() error = %v", err)
	}
	const pageWithTitle = `<!doctype html>
<html>
<head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width, initial-scale=1">
<title>&lt;Daily &amp; report&gt;</title>
</head>
<body>
<article>
<h1>&lt;Daily &amp; report&gt;</h1>
<p>content</p>
</article>
</body>
</html>
`
	const pageWithoutTitle = `<!doctype html>
<html>
<head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width, initial-scale=1">
<title>Feedway</title>
</head>
<body>
<article>
<p>content</p>
</article>
</body>
</html>
`

	tests := []struct {
		name           string
		method         string
		published      entry.Published
		found          bool
		loadError      error
		expectedStatus int
		expectedBody   string
		expectedLength int
		expectedAllow  string
	}{
		{
			name:   "entry with title",
			method: http.MethodGet,
			published: entry.Published{
				Title:       &title,
				ContentHTML: contentHTML,
			},
			found:          true,
			expectedStatus: http.StatusOK,
			expectedBody:   pageWithTitle,
			expectedLength: len(pageWithTitle),
		},
		{
			name:   "entry without title",
			method: http.MethodGet,
			published: entry.Published{
				ContentHTML: contentHTML,
			},
			found:          true,
			expectedStatus: http.StatusOK,
			expectedBody:   pageWithoutTitle,
			expectedLength: len(pageWithoutTitle),
		},
		{
			name:   "head",
			method: http.MethodHead,
			published: entry.Published{
				Title:       &title,
				ContentHTML: contentHTML,
			},
			found:          true,
			expectedStatus: http.StatusOK,
			expectedLength: len(pageWithTitle),
		},
		{
			name:           "not found",
			method:         http.MethodGet,
			expectedStatus: http.StatusNotFound,
			expectedBody:   "404 page not found\n",
		},
		{
			name:           "database error",
			method:         http.MethodGet,
			loadError:      errors.New("database error"),
			expectedStatus: http.StatusInternalServerError,
			expectedBody:   "internal server error\n",
		},
		{
			name:           "unsupported method",
			method:         http.MethodPost,
			expectedStatus: http.StatusMethodNotAllowed,
			expectedBody:   "Method Not Allowed\n",
			expectedAllow:  "GET, HEAD",
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()

			load := func(_ context.Context, id string) (entry.Published, bool, error) {
				if id != "sha256-v1:test" {
					t.Errorf("ID = %q, want sha256-v1:test", id)
				}
				return test.published, test.found, test.loadError
			}
			request := httptest.NewRequest(test.method, "/entries/sha256-v1:test", nil)
			response := httptest.NewRecorder()

			newHandler(
				testAPIToken,
				&readiness{database: pinger{}},
				func(context.Context, entry.Values) (string, bool, error) {
					return "stored-id", true, nil
				},
				load,
				testEntryData,
				testFeed,
				nil,
				slog.New(slog.NewTextHandler(io.Discard, nil)),
			).ServeHTTP(response, request)

			if response.Code != test.expectedStatus {
				t.Fatalf("status = %d, want %d", response.Code, test.expectedStatus)
			}
			if response.Body.String() != test.expectedBody {
				t.Errorf("body = %q, want %q", response.Body.String(), test.expectedBody)
			}
			if response.Header().Get("Allow") != test.expectedAllow {
				t.Errorf("Allow = %q, want %q", response.Header().Get("Allow"), test.expectedAllow)
			}
			if test.expectedStatus == http.StatusOK {
				if response.Header().Get("Content-Type") != "text/html; charset=utf-8" {
					t.Errorf("Content-Type = %q", response.Header().Get("Content-Type"))
				}
				if response.Header().Get("Content-Length") != strconv.Itoa(test.expectedLength) {
					t.Errorf("Content-Length = %q", response.Header().Get("Content-Length"))
				}
				if response.Header().Get("X-Content-Type-Options") != "nosniff" {
					t.Errorf("X-Content-Type-Options = %q", response.Header().Get("X-Content-Type-Options"))
				}
				checkHTMLPolicy(t, response.Result().Header)
			}
		})
	}
}

func checkHTMLPolicy(t *testing.T, headers http.Header) {
	t.Helper()
	const want = "default-src 'none'; img-src https: http:; style-src 'unsafe-inline'; base-uri 'none'; form-action 'none'; frame-ancestors 'none'"
	if got := headers.Get("Content-Security-Policy"); got != want {
		t.Errorf("Content-Security-Policy = %q, want %q", got, want)
	}
}

func TestHomePageHandlesZeroFeed(t *testing.T) {
	t.Parallel()

	render := func(feeds []entry.Feed) string {
		t.Helper()
		request := httptest.NewRequest(http.MethodGet, "/", nil)
		response := httptest.NewRecorder()
		homePage(func(context.Context) ([]entry.Feed, error) {
			return feeds, nil
		}, slog.New(slog.DiscardHandler)).ServeHTTP(response, request)
		if response.Code != http.StatusOK {
			t.Fatalf("status = %d, want %d", response.Code, http.StatusOK)
		}
		checkHTMLPolicy(t, response.Result().Header)
		return response.Body.String()
	}

	empty := render([]entry.Feed{{}})
	if !strings.Contains(empty, "No feeds yet.") || strings.Contains(empty, "<li>") || strings.Contains(empty, `rel="alternate"`) {
		t.Error("zero feed should show the empty state without rows or discovery links")
	}

	valid, err := entry.ParseFeed("daily-briefing")
	if err != nil {
		t.Fatal(err)
	}
	mixed := render([]entry.Feed{{}, valid})
	if strings.Count(mixed, "<li>") != 1 || strings.Count(mixed, `rel="alternate"`) != 1 ||
		strings.Count(mixed, `href="/feeds/daily-briefing/feed.json"`) != 2 || !strings.Contains(mixed, "<span>Daily Briefing</span>") {
		t.Error("expected only the valid feed in the list and discovery links")
	}
}

func TestFeed(t *testing.T) {
	t.Parallel()

	const body = `{"version":"https://jsonfeed.org/version/1.1","title":"Feedway","items":[]}`
	const etag = `"810768039550b475b5f15ef292e34ec3fa2440c38f0f9ffee7e3acf7a987f44f"`

	tests := []struct {
		name           string
		method         string
		path           string
		ifNoneMatch    string
		load           loadFeed
		expectedStatus int
		expectedBody   string
		expectedLength int
		expectedETag   string
		expectedError  string
		expectedAllow  string
	}{
		{
			name:           "get",
			method:         http.MethodGet,
			path:           "/feed.json",
			load:           testFeed,
			expectedStatus: http.StatusOK,
			expectedBody:   body,
			expectedLength: len(body),
			expectedETag:   etag,
		},
		{
			name:           "head",
			method:         http.MethodHead,
			path:           "/feed.json",
			load:           testFeed,
			expectedStatus: http.StatusOK,
			expectedLength: len(body),
			expectedETag:   etag,
		},
		{
			name:           "not modified",
			method:         http.MethodGet,
			path:           "/feed.json",
			ifNoneMatch:    etag,
			load:           testFeed,
			expectedStatus: http.StatusNotModified,
			expectedETag:   etag,
		},
		{
			name:           "unsupported method",
			method:         http.MethodPost,
			path:           "/feed.json",
			load:           testFeed,
			expectedStatus: http.StatusMethodNotAllowed,
			expectedBody:   "Method Not Allowed\n",
			expectedAllow:  "GET, HEAD",
		},
		{
			name:   "maximum size",
			method: http.MethodGet,
			path:   "/feed.json",
			load: func(context.Context, *entry.Feed) ([]byte, error) {
				return []byte(strings.Repeat("x", maxFeedBytes)), nil
			},
			expectedStatus: http.StatusOK,
			expectedBody:   strings.Repeat("x", maxFeedBytes),
			expectedLength: maxFeedBytes,
		},
		{
			name:   "load error",
			method: http.MethodGet,
			path:   "/feed.json",
			load: func(context.Context, *entry.Feed) ([]byte, error) {
				return nil, errors.New("database error")
			},
			expectedStatus: http.StatusInternalServerError,
			expectedError:  "internal server error",
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()

			request := httptest.NewRequest(test.method, test.path, nil)
			request.Header.Set("If-None-Match", test.ifNoneMatch)
			response := httptest.NewRecorder()

			newHandler(
				testAPIToken,
				&readiness{database: pinger{}},
				func(context.Context, entry.Values) (string, bool, error) {
					return "stored-id", true, nil
				},
				testEntry,
				testEntryData,
				test.load,
				nil,
				slog.New(slog.NewTextHandler(io.Discard, nil)),
			).ServeHTTP(response, request)

			if response.Code != test.expectedStatus {
				t.Fatalf("status = %d, want %d", response.Code, test.expectedStatus)
			}
			if response.Header().Get("Allow") != test.expectedAllow {
				t.Fatalf(
					"Allow = %q, want %q",
					response.Header().Get("Allow"),
					test.expectedAllow,
				)
			}
			if test.expectedError != "" {
				var errorBody errorResponse
				if err := json.NewDecoder(response.Body).Decode(&errorBody); err != nil {
					t.Fatalf("decode error response: %v", err)
				}
				if errorBody.Error != test.expectedError {
					t.Fatalf("error = %q, want %q", errorBody.Error, test.expectedError)
				}
				return
			}
			if response.Body.String() != test.expectedBody {
				t.Errorf("body size = %d, want %d", response.Body.Len(), len(test.expectedBody))
			}
			isFeedResponse := test.expectedStatus == http.StatusOK ||
				test.expectedStatus == http.StatusNotModified
			if isFeedResponse {
				if response.Header().Get("Content-Type") != "application/feed+json; charset=utf-8" {
					t.Errorf("Content-Type = %q", response.Header().Get("Content-Type"))
				}
				if response.Header().Get("Cache-Control") != "public, max-age=60, must-revalidate" {
					t.Errorf("Cache-Control = %q", response.Header().Get("Cache-Control"))
				}
				if response.Header().Get("X-Content-Type-Options") != "nosniff" {
					t.Errorf("X-Content-Type-Options = %q", response.Header().Get("X-Content-Type-Options"))
				}
			}
			if test.expectedStatus == http.StatusOK {
				if response.Header().Get("Content-Length") != strconv.Itoa(test.expectedLength) {
					t.Errorf("Content-Length = %q", response.Header().Get("Content-Length"))
				}
			}
			if test.expectedETag != "" &&
				response.Header().Get("ETag") != test.expectedETag {
				t.Errorf("ETag = %q, want %q", response.Header().Get("ETag"), test.expectedETag)
			}
		})
	}
}

func TestFeedConditionalRequests(t *testing.T) {
	t.Parallel()

	handler := newHandler(
		testAPIToken,
		&readiness{database: pinger{}},
		nil,
		nil,
		nil,
		testFeed,
		nil,
		slog.New(slog.NewTextHandler(io.Discard, nil)),
	)
	baseline := httptest.NewRecorder()
	handler.ServeHTTP(baseline, httptest.NewRequest(http.MethodGet, "/feed.json", nil))
	if baseline.Code != http.StatusOK {
		t.Fatalf("baseline status = %d, want %d", baseline.Code, http.StatusOK)
	}
	etag := baseline.Header().Get("ETag")
	if etag == "" {
		t.Fatal("baseline has no ETag")
	}

	tests := []struct {
		name        string
		values      []string
		notModified bool
	}{
		{name: "absent", values: []string{}},
		{name: "empty", values: []string{""}},
		{name: "exact", values: []string{etag}, notModified: true},
		{name: "weak", values: []string{"W/" + etag}, notModified: true},
		{name: "whitespace", values: []string{" \tW/" + etag + "\t "}, notModified: true},
		{name: "different", values: []string{`"different"`}},
		{name: "different weak", values: []string{`W/"different"`}},
		{name: "case sensitive", values: []string{strings.ToUpper(etag)}},
		{name: "list first", values: []string{etag + `, "different"`}, notModified: true},
		{name: "list last", values: []string{`"different", ` + etag}, notModified: true},
		{name: "list weak", values: []string{`"different", W/` + etag + `, "other"`}, notModified: true},
		{name: "list different", values: []string{`"different", W/"other"`}},
		{name: "repeated headers", values: []string{`"different"`, "W/" + etag}, notModified: true},
		{name: "comma in opaque tag", values: []string{`"different,tag", ` + etag}, notModified: true},
		{name: "empty list elements", values: []string{", , " + etag + ",,"}, notModified: true},
		{name: "wildcard", values: []string{"*"}, notModified: true},
		{name: "wildcard whitespace", values: []string{" \t*\t "}, notModified: true},
		{name: "quoted wildcard", values: []string{`"*"`}},
		{name: "unterminated tag", values: []string{`"unterminated`}},
		{name: "missing separator", values: []string{`"different" ` + etag}},
		{name: "invalid weak prefix", values: []string{"W/ " + etag}},
		{name: "trailing garbage", values: []string{etag + " garbage"}},
		{name: "wildcard in list", values: []string{etag + ", *"}},
		{name: "space in opaque tag", values: []string{`"invalid tag", ` + etag}},
		{name: "quoted tag fragment", values: []string{`"different,` + etag}},
	}

	for _, method := range []string{http.MethodGet, http.MethodHead} {
		for _, path := range []string{"/feed.json", "/feeds/daily-briefing/feed.json"} {
			for _, test := range tests {
				t.Run(method+" "+path+"/"+test.name, func(t *testing.T) {
					t.Parallel()

					request := httptest.NewRequest(method, path, nil)
					for _, value := range test.values {
						request.Header.Add("If-None-Match", value)
					}
					response := httptest.NewRecorder()
					handler.ServeHTTP(response, request)

					status := http.StatusOK
					if test.notModified {
						status = http.StatusNotModified
					}
					if response.Code != status {
						t.Fatalf("status = %d, want %d", response.Code, status)
					}
					for _, header := range []string{"ETag", "Cache-Control"} {
						if response.Header().Get(header) != baseline.Header().Get(header) {
							t.Errorf(
								"%s = %q, want %q",
								header,
								response.Header().Get(header),
								baseline.Header().Get(header),
							)
						}
					}
					body := baseline.Body.String()
					if method == http.MethodHead || test.notModified {
						body = ""
					}
					if response.Body.String() != body {
						t.Errorf("body = %q, want %q", response.Body.String(), body)
					}
				})
			}
		}
	}
}

func testFeed(context.Context, *entry.Feed) ([]byte, error) {
	return []byte(`{"version":"https://jsonfeed.org/version/1.1","title":"Feedway","items":[]}`), nil
}

func TestPublishDataJSON(t *testing.T) {
	t.Parallel()

	request := httptest.NewRequest(http.MethodPost, "/api/v1/entries", strings.NewReader(
		`{"content_html":"<p>report</p>","data_json":{"count":9007199254740993,"sections":[]}}`,
	))
	request.Header.Set("Authorization", "Bearer "+testAPIToken)
	request.Header.Set("Content-Type", "application/json")
	response := httptest.NewRecorder()
	called := false
	newHandler(
		testAPIToken,
		&readiness{database: pinger{}},
		func(_ context.Context, values entry.Values) (string, bool, error) {
			called = true
			if got := values.DataJSON.String(); got != `{"count":9007199254740993,"sections":[]}` {
				t.Errorf("data_json = %q", got)
			}
			return "stored-id", true, nil
		},
		testEntry,
		testEntryData,
		testFeed,
		nil,
		slog.New(slog.NewTextHandler(io.Discard, nil)),
	).ServeHTTP(response, request)
	if response.Code != http.StatusCreated || !called {
		t.Fatalf("publish status = %d, called = %v, body = %s", response.Code, called, response.Body)
	}
}

func testEntry(context.Context, string) (entry.Published, bool, error) {
	return entry.Published{}, false, nil
}

func TestPingDatabaseTimeout(t *testing.T) {
	t.Parallel()

	err := pingDatabase(t.Context(), pinger{waitForContext: true}, time.Millisecond)
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("pingDatabase() error = %v, want context deadline exceeded", err)
	}
}

type pinger struct {
	err            error
	waitForContext bool
}

func (p pinger) Ping(ctx context.Context) error {
	if p.waitForContext {
		<-ctx.Done()
		return ctx.Err()
	}
	return p.err
}

func testEntryData(context.Context, string) ([]byte, bool, error) {
	return nil, false, nil
}

func TestEntryData(t *testing.T) {
	t.Parallel()

	const data = `{"text":"<script>not HTML</script>","number":9007199254740993}`
	tests := []struct {
		name      string
		method    string
		found     bool
		loadError error
		status    int
		body      string
	}{
		{name: "public get", method: http.MethodGet, found: true, status: http.StatusOK, body: data},
		{name: "public head", method: http.MethodHead, found: true, status: http.StatusOK},
		{name: "missing data", method: http.MethodGet, status: http.StatusNotFound, body: "404 page not found\n"},
		{name: "missing head", method: http.MethodHead, status: http.StatusNotFound, body: "404 page not found\n"},
		{name: "database failure", method: http.MethodGet, loadError: errors.New("private database error"),
			status: http.StatusInternalServerError, body: "internal server error\n"},
		{name: "unsupported method", method: http.MethodPost, status: http.StatusMethodNotAllowed,
			body: "Method Not Allowed\n"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			var logs bytes.Buffer
			load := func(_ context.Context, id string) ([]byte, bool, error) {
				if id != "test-id" {
					t.Errorf("id = %q", id)
				}
				return []byte(data), test.found, test.loadError
			}
			response := httptest.NewRecorder()
			newHandler(
				testAPIToken,
				&readiness{database: pinger{}},
				func(context.Context, entry.Values) (string, bool, error) { return "stored-id", true, nil },
				testEntry,
				load,
				testFeed,
				nil,
				slog.New(slog.NewJSONHandler(&logs, nil)),
			).ServeHTTP(response, httptest.NewRequest(test.method, "/entries/test-id/data.json", nil))
			if response.Code != test.status || response.Body.String() != test.body {
				t.Fatalf("response = %d %q, want %d %q", response.Code, response.Body, test.status, test.body)
			}
			if test.status == http.StatusOK {
				if response.Header().Get("Content-Type") != "application/json; charset=utf-8" ||
					response.Header().Get("X-Content-Type-Options") != "nosniff" ||
					response.Header().Get("Content-Length") != strconv.Itoa(len(data)) {
					t.Errorf("headers = %v", response.Header())
				}
			}
			if test.loadError != nil && !strings.Contains(logs.String(), test.loadError.Error()) {
				t.Error("database error was not logged")
			}
			if strings.Contains(logs.String(), data) {
				t.Error("logs contain JSON data")
			}
			if test.status == http.StatusMethodNotAllowed && response.Header().Get("Allow") != "GET, HEAD" {
				t.Errorf("Allow = %q", response.Header().Get("Allow"))
			}
		})
	}
}
