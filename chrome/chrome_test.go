package chrome_test

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/benoitkugler/pdf/reader"

	dompdf "github.com/reusserdesign/laravel-go-dompdf"
	"github.com/reusserdesign/laravel-go-dompdf/chrome"
)

// fakeChrome writes a shell script that behaves like Chrome's
// --print-to-pdf: it records its arguments and the page it was given, and
// writes a PDF.
func fakeChrome(t *testing.T, body string) (path, dir string) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("the fake browser is a shell script")
	}
	dir = t.TempDir()
	path = filepath.Join(dir, "chrome")
	script := `#!/bin/sh
out=""
for arg in "$@"; do
  echo "$arg" >> "` + dir + `/args"
  case "$arg" in
    --print-to-pdf=*) out="${arg#--print-to-pdf=}" ;;
    file://*) page="${arg#file://}" ;;
  esac
done
cp "$page" "` + dir + `/page.html"
` + body + "\n"
	if err := os.WriteFile(path, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}

	return path, dir
}

func document() *dompdf.Document {
	return &dompdf.Document{
		HTML:    `<!DOCTYPE html><html><head><title>Invoice</title></head><body><h1>Invoice</h1></body></html>`,
		BaseURL: "file:///srv/app/public/",
		Paper:   dompdf.Paper{Name: "a4", Orientation: "landscape", Width: 841.89, Height: 595.28},
		Options: dompdf.Options{TempDir: os.TempDir(), DefaultFont: "DejaVu Sans"},
	}
}

func TestRenderPrintsWithTheBrowser(t *testing.T) {
	path, dir := fakeChrome(t, `printf '%%PDF-1.4 fake' > "$out"`)
	pdf, err := (&chrome.Renderer{Path: path, Args: []string{"--no-sandbox"}}).Render(context.Background(), document())
	if err != nil {
		t.Fatal(err)
	}
	if string(pdf) != "%PDF-1.4 fake" {
		t.Fatalf("got %q", pdf)
	}
	args, _ := os.ReadFile(filepath.Join(dir, "args"))
	for _, want := range []string{"--headless", "--no-pdf-header-footer", "--host-resolver-rules=MAP * ~NOTFOUND", "--no-sandbox"} {
		if !strings.Contains(string(args), want+"\n") {
			t.Errorf("want %s in the arguments, got %s", want, args)
		}
	}
	page, _ := os.ReadFile(filepath.Join(dir, "page.html"))
	want := `<head><base href="file:///srv/app/public/"><style>@page { size: 841.89pt 595.28pt; margin: 1.2cm } html { font-family: "DejaVu Sans", serif }</style><title>Invoice</title>`
	if !strings.Contains(string(page), want) {
		t.Fatalf("want the paper and base injected at the start of the head, got %s", page)
	}
}

func TestRemoteLoadingIsLeftToTheBrowserWithEnableRemote(t *testing.T) {
	path, dir := fakeChrome(t, `printf '%%PDF-1.4' > "$out"`)
	doc := document()
	doc.Options.EnableRemote = true
	doc.HTML = "<p>no head</p>"
	if _, err := (&chrome.Renderer{Path: path}).Render(context.Background(), doc); err != nil {
		t.Fatal(err)
	}
	args, _ := os.ReadFile(filepath.Join(dir, "args"))
	if strings.Contains(string(args), "host-resolver-rules") {
		t.Fatalf("want no resolver rules with enable_remote, got %s", args)
	}
	page, _ := os.ReadFile(filepath.Join(dir, "page.html"))
	if !strings.HasPrefix(string(page), "<head><base") || !strings.HasSuffix(string(page), "</head><p>no head</p>") {
		t.Fatalf("got %s", page)
	}
}

func TestRenderReportsTheBrowsersFailure(t *testing.T) {
	path, _ := fakeChrome(t, `echo "crashed badly" >&2; exit 3`)
	if _, err := (&chrome.Renderer{Path: path}).Render(context.Background(), document()); err == nil || !strings.Contains(err.Error(), "crashed badly") {
		t.Fatalf("want the browser's output in the error, got %v", err)
	}

	path, _ = fakeChrome(t, `exit 0`)
	if _, err := (&chrome.Renderer{Path: path}).Render(context.Background(), document()); err == nil || !strings.Contains(err.Error(), "no PDF") {
		t.Fatalf("want an error when no PDF is written, got %v", err)
	}
}

func TestRenderStopsWithTheContext(t *testing.T) {
	path, _ := fakeChrome(t, `sleep 10`)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := (&chrome.Renderer{Path: path}).Render(ctx, document()); !errors.Is(err, context.Canceled) {
		t.Fatalf("want context.Canceled, got %v", err)
	}
}

func TestEmbeddedFilesAreRefused(t *testing.T) {
	doc := document()
	doc.Attachments = []dompdf.Attachment{{Path: "x.xml", Name: "x.xml"}}
	if _, err := (&chrome.Renderer{Path: "/nonexistent"}).Render(context.Background(), doc); err == nil {
		t.Fatal("want an error for embedded files")
	}
}

func TestAMissingBrowserIsReported(t *testing.T) {
	t.Setenv("PATH", t.TempDir())
	t.Setenv("CHROME_PATH", "")
	if runtime.GOOS == "darwin" || runtime.GOOS == "windows" {
		t.Skip("the install locations may hold a browser")
	}
	if _, err := chrome.New().Render(context.Background(), document()); !errors.Is(err, chrome.ErrNotFound) {
		t.Fatalf("want ErrNotFound, got %v", err)
	}
}

// TestRealChrome prints with the installed browser when DOMPDF_TEST_CHROME
// is set, as it takes seconds.
func TestRealChrome(t *testing.T) {
	if os.Getenv("DOMPDF_TEST_CHROME") == "" {
		t.Skip("set DOMPDF_TEST_CHROME=1 to print with the installed browser")
	}
	pdf, err := chrome.New().Render(context.Background(), document())
	if err != nil {
		t.Fatal(err)
	}
	doc, _, err := reader.ParsePDFReader(bytes.NewReader(pdf), reader.Options{})
	if err != nil {
		t.Fatal(err)
	}
	box := doc.Catalog.Pages.FlattenInherit()[0].MediaBox
	if w := box.Urx - box.Llx; w < 840 || w > 843 {
		t.Fatalf("want a4 landscape, got a page %v wide", w)
	}
}
