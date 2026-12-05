package dompdf

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestDispositionMatchesSymfony(t *testing.T) {
	for _, tc := range []struct{ kind, name, want string }{
		{"attachment", "invoice.pdf", "attachment; filename=invoice.pdf"},
		{"inline", "document.pdf", "inline; filename=document.pdf"},
		{"attachment", "my invoice.pdf", `attachment; filename="my invoice.pdf"`},
		{"attachment", `say "hi".pdf`, `attachment; filename="say \"hi\".pdf"`},
		{"inline", "100%.pdf", "inline; filename=100.pdf; filename*=utf-8''100%25.pdf"},
		{"inline", "Bücher.pdf", "inline; filename=Bucher.pdf; filename*=utf-8''B%C3%BCcher.pdf"},
	} {
		got, err := disposition(tc.kind, tc.name)
		if err != nil || got != tc.want {
			t.Errorf("%s %q: got %q, %v; want %q", tc.kind, tc.name, got, err, tc.want)
		}
	}
	for _, name := range []string{"a/b.pdf", `a\b.pdf`, "line\nbreak.pdf"} {
		if _, err := disposition("attachment", name); err == nil {
			t.Errorf("%q: want an error", name)
		}
	}
}

func TestOptionsSetCoercesValues(t *testing.T) {
	var o Options
	for _, tc := range []struct {
		name  string
		value any
	}{
		{"enable_remote", "true"},
		{"dpi", "120"},
		{"font_dir", "/fonts"},
		{"chroot", []any{"/a", "/b"}},
		{"allowed_remote_hosts", []string{"example.com"}},
		{"pdf_backend", "CPDF"},
	} {
		if err := o.Set(tc.name, tc.value); err != nil {
			t.Fatalf("%s: %v", tc.name, err)
		}
	}
	if !o.EnableRemote || o.DPI != 120 || o.FontDir != "/fonts" || len(o.Chroot) != 2 || o.AllowedRemoteHosts[0] != "example.com" {
		t.Fatalf("got %+v", o)
	}
	for _, tc := range []struct {
		name  string
		value any
	}{
		{"enable_remote", "maybe"},
		{"dpi", true},
		{"font_dir", 3},
		{"chroot", 3},
		{"chroot", []any{1}},
	} {
		if err := o.Set(tc.name, tc.value); err == nil {
			t.Errorf("%s %#v: want an error", tc.name, tc.value)
		}
	}
}

func TestDataURLsDecode(t *testing.T) {
	for _, tc := range []struct{ url, content, mime string }{
		{"data:text/plain;base64,aGVsbG8=", "hello", "text/plain"},
		{"data:;base64,aGVsbG8", "hello", "text/plain"},
		{"data:text/css,p%20%7B%7D", "p {}", "text/css"},
		{"data:image/svg+xml;charset=utf-8;base64,PHN2Zy8+", "<svg/>", "image/svg+xml"},
	} {
		got, err := decodeDataURL(tc.url)
		if err != nil || string(got.Content) != tc.content || got.MimeType != tc.mime {
			t.Errorf("%s: got %q %q, %v", tc.url, got.Content, got.MimeType, err)
		}
	}
	if _, err := decodeDataURL("data:nocomma"); err == nil {
		t.Error("want an error without a comma")
	}
	if _, err := decodeDataURL("data:;base64,!!!"); err == nil {
		t.Error("want an error for bad base64")
	}
}

func TestFetchAppliesTheProtocolsAndChroot(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "a.css"), []byte("p{}"), 0o644); err != nil {
		t.Fatal(err)
	}
	outside := filepath.Join(t.TempDir(), "b.css")
	if err := os.WriteFile(outside, []byte("p{}"), 0o644); err != nil {
		t.Fatal(err)
	}
	// A symlink inside the chroot that points out of it is refused.
	if err := os.Symlink(outside, filepath.Join(root, "link.css")); err != nil {
		t.Fatal(err)
	}
	doc := &Document{
		BaseURL: fileURL(root),
		Options: Options{Chroot: []string{root}, AllowedProtocols: []string{"data", "file", "http", "https"}},
	}
	ctx := context.Background()

	if res, err := doc.Fetch(ctx, "a.css"); err != nil || string(res.Content) != "p{}" || res.MimeType != "text/css; charset=utf-8" {
		t.Fatalf("got %+v, %v", res, err)
	}
	if _, err := doc.Fetch(ctx, filepath.Join(root, "a.css")); err != nil {
		t.Fatalf("an absolute path inside the chroot: %v", err)
	}
	for _, target := range []string{outside, "link.css", "../" + filepath.Base(outside), "ftp://example.com/a.css", "http://example.com/a.css"} {
		if _, err := doc.Fetch(ctx, target); !errors.Is(err, ErrNotAllowed) && !strings.Contains(errString(err), "can't be read") {
			t.Errorf("%s: want it refused, got %v", target, err)
		}
	}
	doc.Options.AllowedProtocols = []string{"file"}
	if _, err := doc.Fetch(ctx, "data:,x"); !errors.Is(err, ErrNotAllowed) {
		t.Errorf("want data: refused when not allowed, got %v", err)
	}
	doc.Options.AllowedProtocols = []string{"data"}
	if _, err := doc.Fetch(ctx, "a.css"); !errors.Is(err, ErrNotAllowed) {
		t.Errorf("want file refused when not allowed, got %v", err)
	}
	doc.BaseURL = ""
	doc.Options.AllowedProtocols = []string{"file"}
	if _, err := doc.Fetch(ctx, "a.css"); err == nil {
		t.Error("want an error for a relative URL without a base")
	}
}

func TestFetchHoldsRedirectsToTheSameRules(t *testing.T) {
	allowed := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/ok":
			w.Header().Set("Content-Type", "text/css; charset=utf-8")
			_, _ = w.Write([]byte("p{}"))
		case "/away":
			http.Redirect(w, r, "http://elsewhere.invalid/x", http.StatusFound)
		case "/file":
			http.Redirect(w, r, "file:///etc/passwd", http.StatusFound)
		default:
			http.NotFound(w, r)
		}
	}))
	defer allowed.Close()
	doc := &Document{Options: Options{
		AllowedProtocols:   []string{"http", "https"},
		EnableRemote:       true,
		AllowedRemoteHosts: []string{"127.0.0.1"},
	}}
	ctx := context.Background()
	res, err := doc.Fetch(ctx, allowed.URL+"/ok")
	if err != nil || string(res.Content) != "p{}" || res.MimeType != "text/css" {
		t.Fatalf("got %+v, %v", res, err)
	}
	for _, path := range []string{"/away", "/file"} {
		if _, err := doc.Fetch(ctx, allowed.URL+path); !errors.Is(err, ErrNotAllowed) {
			t.Errorf("%s: want the redirect refused, got %v", path, err)
		}
	}
	if _, err := doc.Fetch(ctx, allowed.URL+"/missing"); err == nil || !strings.Contains(err.Error(), "404") {
		t.Errorf("want a 404 error, got %v", err)
	}
}

func TestFontFamilyQuotesNames(t *testing.T) {
	for in, want := range map[string]string{
		"serif":         "serif",
		"Sans-Serif":    "sans-serif",
		"":              "serif",
		"DejaVu Sans":   `"DejaVu Sans", serif`,
		`Evil"; } body`: `"Evil\"; } body", serif`,
	} {
		if got := fontFamily(in); got != want {
			t.Errorf("%q: got %q, want %q", in, got, want)
		}
	}
}

func TestDummyPDFIsCopied(t *testing.T) {
	a, b := DummyPDF(), DummyPDF()
	a[0] = 'X'
	if b[0] != '%' || DummyPDF()[0] != '%' {
		t.Fatal("DummyPDF shares its bytes")
	}
}

func errString(err error) string {
	if err == nil {
		return ""
	}

	return err.Error()
}
