package entry_test

import (
	"strings"
	"testing"

	"github.com/zewelor/feedway/internal/entry"
)

func TestNormalize(t *testing.T) {
	t.Parallel()

	got, err := entry.Normalize(
		"  Daily\rreport  ",
		" \r\n<p>one\r\ntwo   three</p>\r ",
		nil,
	)
	if err != nil {
		t.Fatalf("Normalize() error = %v", err)
	}

	const wantHash = "sha256-v1:8506cee5fab15db87988e0f15c82fb23e29d31473dfd503fdd5caccb909de3e5"
	if got.ContentHash != wantHash {
		t.Errorf("content hash = %q, want %q", got.ContentHash, wantHash)
	}
	if got.Title == nil {
		t.Fatal("Title = nil, want a title")
	}
	if *got.Title != "Daily\nreport" {
		t.Errorf("Title = %q, want %q", *got.Title, "Daily\nreport")
	}
	if got.ContentHTML.String() != "<p>one\ntwo   three</p>" {
		t.Errorf(
			"ContentHTML = %q, want %q",
			got.ContentHTML.String(),
			"<p>one\ntwo   three</p>",
		)
	}
}

func TestNormalize_EmptyTitleBecomesNil(t *testing.T) {
	t.Parallel()

	got, err := entry.Normalize(" \r\n ", "<p>content</p>", nil)
	if err != nil {
		t.Fatalf("Normalize() error = %v", err)
	}
	if got.Title != nil {
		t.Errorf("Title = %q, want nil", *got.Title)
	}
}

func TestNormalize_SanitizesUntrustedHTML(t *testing.T) {
	t.Parallel()

	got, err := entry.Normalize(
		"",
		`<style>body { display: none }</style>`+
			`<p style="color: red" onclick="alert(1)">Hello<script>alert(1)</script>`+
			`<a href="javascript:alert(1)">bad</a>`+
			`<a href="https://example.com">safe</a></p>`,
		nil,
	)
	if err != nil {
		t.Fatalf("Normalize() error = %v", err)
	}

	for _, unsafe := range []string{
		"onclick",
		"<script",
		"javascript:",
		"<style",
		`style="`,
	} {
		if strings.Contains(got.ContentHTML.String(), unsafe) {
			t.Errorf("ContentHTML contains unsafe %q: %q", unsafe, got.ContentHTML.String())
		}
	}
	if !strings.Contains(
		got.ContentHTML.String(),
		`<a href="https://example.com" rel="nofollow">safe</a>`,
	) {
		t.Errorf("ContentHTML does not preserve the safe link: %q", got.ContentHTML.String())
	}
}

func TestNormalize_ValidatesInput(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name        string
		title       string
		contentHTML string
		wantError   string
	}{
		{
			name:        "title character limit",
			title:       strings.Repeat("ą", 1001),
			contentHTML: "<p>content</p>",
			wantError:   "title must not exceed 1000 characters",
		},
		{
			name:        "content is required",
			contentHTML: " \r\n ",
			wantError:   "content_html is required",
		},
		{
			name:        "content byte limit before sanitization",
			contentHTML: strings.Repeat("x", 256*1024+1),
			wantError:   "content_html must not exceed 256 KiB",
		},
		{
			name:        "empty content after sanitization",
			contentHTML: "<script>alert(1)</script>",
			wantError:   "content_html is empty after sanitization",
		},
		{
			name:        "content byte limit after sanitization",
			contentHTML: strings.Repeat(`<a href="https://x">x</a>`, 7000),
			wantError:   "sanitized content_html must not exceed 256 KiB",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			_, err := entry.Normalize(tt.title, tt.contentHTML, nil)
			if err == nil {
				t.Fatal("Normalize() error = nil, want an error")
			}
			if err.Error() != tt.wantError {
				t.Errorf("Normalize() error = %q, want %q", err, tt.wantError)
			}
		})
	}
}

func TestNormalize_AcceptsLimits(t *testing.T) {
	t.Parallel()

	got, err := entry.Normalize(
		strings.Repeat("ą", 1000),
		strings.Repeat("x", 256*1024),
		nil,
	)
	if err != nil {
		t.Fatalf("Normalize() error = %v", err)
	}
	if len(got.ContentHTML.String()) != 256*1024 {
		t.Errorf("ContentHTML size = %d, want %d", len(got.ContentHTML.String()), 256*1024)
	}
}

func TestParseHTML(t *testing.T) {
	t.Parallel()

	got, err := entry.ParseHTML(`<p>safe</p>`)
	if err != nil {
		t.Fatalf("ParseHTML() error = %v", err)
	}
	if got.String() != `<p>safe</p>` {
		t.Errorf("ParseHTML() = %q, want %q", got.String(), `<p>safe</p>`)
	}

	drifted, err := entry.ParseHTML(`<a href="https://example.com">link</a>`)
	if err != nil {
		t.Fatalf("ParseHTML() drifted error = %v", err)
	}
	if drifted.String() != `<a href="https://example.com" rel="nofollow">link</a>` {
		t.Errorf("ParseHTML() drifted = %q", drifted.String())
	}

	link := `<a href="https://example.com">link</a>`
	atLimit := strings.Repeat("x", 256*1024-len(link)) + link
	if _, err := entry.ParseHTML(atLimit); err == nil {
		t.Fatal("ParseHTML() accepted HTML exceeding 256 KiB after adding rel=nofollow")
	}

	if _, err := entry.ParseHTML(`<script>alert(1)</script>`); err == nil {
		t.Fatal("ParseHTML() unsafe error = nil, want an error")
	}
}

func TestNormalize_GeneratesDeterministicHashFromFinalContent(t *testing.T) {
	t.Parallel()

	first, err := entry.Normalize(
		" title\r\n",
		`<p onclick="alert(1)">content</p>`,
		nil,
	)
	if err != nil {
		t.Fatalf("first Normalize() error = %v", err)
	}
	second, err := entry.Normalize(
		"title",
		`<p>content</p>`,
		nil,
	)
	if err != nil {
		t.Fatalf("second Normalize() error = %v", err)
	}
	if first.ContentHash != second.ContentHash {
		t.Errorf("content hashes differ: %q and %q", first.ContentHash, second.ContentHash)
	}

	changed, err := entry.Normalize("different title", `<p>content</p>`, nil)
	if err != nil {
		t.Fatalf("changed Normalize() error = %v", err)
	}
	if first.ContentHash == changed.ContentHash {
		t.Errorf("content hash = %q for different final content", first.ContentHash)
	}

	left, err := entry.Normalize("ab", "c", nil)
	if err != nil {
		t.Fatalf("left Normalize() error = %v", err)
	}
	right, err := entry.Normalize("a", "bc", nil)
	if err != nil {
		t.Fatalf("right Normalize() error = %v", err)
	}
	if left.ContentHash == right.ContentHash {
		t.Errorf("content hash = %q for different field boundaries", left.ContentHash)
	}
}
