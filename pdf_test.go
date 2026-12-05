package dompdf_test

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"image"
	"image/color"
	"image/png"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"go.laravel.com/laraveltest"
	"golang.org/x/image/font/gofont/gomedium"

	dompdf "github.com/reusserdesign/laravel-go-dompdf"
)

func TestLoadHTMLRendersAPDFOnTheConfiguredPaper(t *testing.T) {
	a := newApp(t, nil)
	pdf, err := dompdf.LoadHTML(a.Context(), "<h1>Hello</h1><p>World</p>").Output(a.Context())
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.HasPrefix(pdf, []byte("%PDF-")) {
		t.Fatalf("want a PDF, got %q", pdf[:min(len(pdf), 20)])
	}
	if w, h := pageSize(t, parse(t, pdf)); w != 595.28 || h != 841.89 {
		t.Fatalf("want a4 portrait, got %v x %v", w, h)
	}
}

func TestSetPaperSetsTheSizeAndOrientation(t *testing.T) {
	a := newApp(t, nil)
	ctx := a.Context()
	for _, tc := range []struct {
		size, orientation string
		w, h              float64
	}{
		{"a4", "landscape", 841.89, 595.28},
		{"LETTER", "portrait", 612, 792},
		{"legal", "Landscape", 1008, 612},
		// Dompdf swaps the sides of a landscape size too.
		{"ledger", "landscape", 792, 1224},
		// And falls back to letter for a size it doesn't know.
		{"nope", "portrait", 612, 792},
	} {
		pdf, err := dompdf.LoadHTML(ctx, "<p>x</p>").SetPaper(tc.size, tc.orientation).Output(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if w, h := pageSize(t, parse(t, pdf)); w != tc.w || h != tc.h {
			t.Errorf("%s %s: want %v x %v, got %v x %v", tc.size, tc.orientation, tc.w, tc.h, w, h)
		}
	}

	pdf, err := dompdf.LoadHTML(ctx, "<p>x</p>").SetCustomPaper([4]float64{0, 0, 300, 400}, "landscape").Output(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if w, h := pageSize(t, parse(t, pdf)); w != 400 || h != 300 {
		t.Errorf("custom paper: want 400 x 300, got %v x %v", w, h)
	}
}

func TestTheDocumentsOwnPageRuleWinsOverThePaper(t *testing.T) {
	a := newApp(t, nil)
	ctx := a.Context()
	pdf, err := dompdf.LoadHTML(ctx, `<style>@page { size: 200pt 100pt }</style><p>x</p>`).SetPaper("a4", "portrait").Output(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if w, h := pageSize(t, parse(t, pdf)); w != 200 || h != 100 {
		t.Fatalf("want 200 x 100, got %v x %v", w, h)
	}
}

func TestPageBreaksMakePages(t *testing.T) {
	a := newApp(t, nil)
	ctx := a.Context()
	pdf, err := dompdf.LoadHTML(ctx, `<p>One</p><div style="page-break-before: always">Two</div><div style="break-before: page">Three</div>`).Output(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if pages := len(parse(t, pdf).Catalog.Pages.FlattenInherit()); pages != 3 {
		t.Fatalf("want 3 pages, got %d", pages)
	}
}

func TestDefaultPaperComesFromTheEnvironment(t *testing.T) {
	a := newApp(t, nil, laraveltest.Env(map[string]string{
		"DOMPDF_DEFAULT_PAPER_SIZE":        "letter",
		"DOMPDF_DEFAULT_PAPER_ORIENTATION": "landscape",
	}))
	pdf := dompdf.LoadHTML(a.Context(), "<p>x</p>")
	if paper := pdf.Paper(); paper.Name != "letter" || paper.Orientation != "landscape" || paper.Width != 792 {
		t.Fatalf("want letter landscape, got %+v", paper)
	}
	// Until SetPaper is called, the paper follows the default options.
	pdf.SetOption("default_paper_size", "a5")
	if paper := pdf.Paper(); paper.Name != "a5" {
		t.Fatalf("want a5 after changing the option, got %+v", paper)
	}
}

func TestAddInfoSetsTheDocumentInformation(t *testing.T) {
	a := newApp(t, nil)
	ctx := a.Context()
	pdf, err := dompdf.LoadHTML(ctx, "<p>x</p>").AddInfo(map[string]string{
		"Title": "Invoice 1", "Author": "Acme", "Subject": "Billing", "Keywords": "invoice, acme", "Creator": "Shop",
	}).Output(ctx)
	if err != nil {
		t.Fatal(err)
	}
	info := parse(t, pdf).Trailer.Info
	if info.Title != "Invoice 1" || info.Author != "Acme" || info.Subject != "Billing" || info.Keywords != "invoice, acme" || info.Creator != "Shop" {
		t.Fatalf("got %+v", info)
	}
}

func TestTheTitleComesFromTheHTML(t *testing.T) {
	a := newApp(t, nil)
	ctx := a.Context()
	pdf, err := dompdf.LoadView(ctx, "pdf.invoice", invoice{Number: "42", Lines: []line{{"Coffee", "12.00"}}})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(pdf.HTML(), "Invoice #42") || !strings.Contains(pdf.HTML(), "Coffee") {
		t.Fatalf("the view wasn't rendered: %s", pdf.HTML())
	}
	out, err := pdf.Output(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if title := parse(t, out).Trailer.Info.Title; title != "Invoice 42" {
		t.Fatalf("want the title Invoice 42, got %q", title)
	}
}

func TestLoadViewReturnsTheViewsError(t *testing.T) {
	a := newApp(t, nil)
	if _, err := dompdf.LoadView(a.Context(), "pdf.missing", nil); err == nil {
		t.Fatal("want an error for a missing view")
	}
	if _, err := dompdf.LoadView(a.Context(), "pdf.broken", invoice{}); err == nil {
		t.Fatal("want an error for a view that fails")
	}
}

func TestOutputIsRenderedOnceUntilThePDFChanges(t *testing.T) {
	renderer := &countingRenderer{}
	a := newApp(t, func(cfg *dompdf.Config) { cfg.Renderer = renderer })
	ctx := a.Context()
	pdf := dompdf.LoadHTML(ctx, "<p>x</p>")
	for range 3 {
		if _, err := pdf.Output(ctx); err != nil {
			t.Fatal(err)
		}
	}
	if renderer.count() != 1 {
		t.Fatalf("want one render, got %d", renderer.count())
	}
	pdf.SetPaper("a5", "portrait")
	if err := pdf.Render(ctx); err != nil {
		t.Fatal(err)
	}
	if renderer.count() != 2 {
		t.Fatalf("want a second render after SetPaper, got %d", renderer.count())
	}
	if doc := renderer.last(); doc.Paper.Name != "a5" || doc.HTML != "<p>x</p>" {
		t.Fatalf("the renderer got %+v", doc)
	}
}

type countingRenderer struct {
	mu   sync.Mutex
	docs []*dompdf.Document
}

func (c *countingRenderer) Render(_ context.Context, doc *dompdf.Document) ([]byte, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.docs = append(c.docs, doc)

	return dompdf.DummyPDF(), nil
}

func (c *countingRenderer) count() int {
	c.mu.Lock()
	defer c.mu.Unlock()

	return len(c.docs)
}

func (c *countingRenderer) last() *dompdf.Document {
	c.mu.Lock()
	defer c.mu.Unlock()

	return c.docs[len(c.docs)-1]
}

func TestSetOptionTakesDompdfsNames(t *testing.T) {
	a := newApp(t, nil)
	pdf := dompdf.LoadHTML(a.Context(), "x").
		SetOption("enable_remote", true).
		SetOption("isRemoteEnabled", true).
		SetOption("defaultFont", "DejaVu Sans").
		SetOption("dpi", 150).
		SetOption("chroot", "/a, /b").
		SetOption("allowed_protocols", map[string]any{"https://": nil, "data://": nil}).
		SetOption("enable_php", true)
	options := pdf.Options()
	if !options.EnableRemote || options.DefaultFont != "DejaVu Sans" || options.DPI != 150 {
		t.Fatalf("got %+v", options)
	}
	if strings.Join(options.Chroot, "|") != "/a|/b" || strings.Join(options.AllowedProtocols, "|") != "data|https" {
		t.Fatalf("got chroot %q and protocols %q", options.Chroot, options.AllowedProtocols)
	}
}

func TestSetOptionWithAValueOfTheWrongTypeFailsTheRender(t *testing.T) {
	a := newApp(t, nil)
	_, err := dompdf.LoadHTML(a.Context(), "x").SetOption("dpi", []int{1}).Output(a.Context())
	if err == nil || !strings.Contains(err.Error(), "dpi") {
		t.Fatalf("want an error about dpi, got %v", err)
	}
	a.Get("/invoice/broken").AssertStatus(http.StatusInternalServerError)
}

func TestSetOptionsReplacesOrMergesTheOptions(t *testing.T) {
	a := newApp(t, nil, laraveltest.Env(map[string]string{"DOMPDF_ENABLE_REMOTE": "true", "DOMPDF_DEFAULT_FONT": "Go"}))
	ctx := a.Context()

	replaced := dompdf.LoadHTML(ctx, "x").SetOptions(map[string]any{"dpi": 72}, false).Options()
	if replaced.DPI != 72 || replaced.EnableRemote || replaced.DefaultFont != "serif" || replaced.DefaultPaperSize != "letter" {
		t.Fatalf("want dompdf's defaults with dpi 72, got %+v", replaced)
	}
	merged := dompdf.LoadHTML(ctx, "x").SetOptions(map[string]any{"dpi": 72}, true).Options()
	if merged.DPI != 72 || !merged.EnableRemote || merged.DefaultFont != "Go" || merged.DefaultPaperSize != "a4" {
		t.Fatalf("want the configured options with dpi 72, got %+v", merged)
	}
}

func TestSaveWritesAFileUnderTheBasePath(t *testing.T) {
	a := newApp(t, nil)
	ctx := a.Context()
	if err := dompdf.LoadHTML(ctx, "<p>x</p>").Save(ctx, "invoice.pdf"); err != nil {
		t.Fatal(err)
	}
	written, err := os.ReadFile(filepath.Join(a.base, "invoice.pdf"))
	if err != nil {
		t.Fatal(err)
	}
	parse(t, written)

	absolute := filepath.Join(t.TempDir(), "absolute.pdf")
	if err := dompdf.LoadHTML(ctx, "<p>x</p>").Save(ctx, absolute); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(absolute); err != nil {
		t.Fatal(err)
	}
}

func TestSaveToWritesToAStorageDisk(t *testing.T) {
	a := newApp(t, nil, laraveltest.FakeDisk("local"))
	ctx := a.Context()
	pdf := dompdf.LoadHTML(ctx, "<p>x</p>")
	if err := pdf.SaveTo(ctx, "invoices/1.pdf", "local"); err != nil {
		t.Fatal(err)
	}
	a.Disk("local").AssertExists("invoices/1.pdf")
	out, _ := pdf.Output(ctx)
	a.Disk("local").AssertContents("invoices/1.pdf", string(out))

	if err := pdf.SaveTo(ctx, "x.pdf", "nope"); err == nil || !strings.Contains(err.Error(), "nope") {
		t.Fatalf("want an error for a missing disk, got %v", err)
	}
}

func TestSaveUsesTheConfiguredDisk(t *testing.T) {
	a := newApp(t, nil, laraveltest.FakeDisk("public"), laraveltest.Env(map[string]string{"DOMPDF_DISK": "public"}))
	ctx := a.Context()
	if err := dompdf.LoadHTML(ctx, "<p>x</p>").Save(ctx, "reports/1.pdf"); err != nil {
		t.Fatal(err)
	}
	a.Disk("public").AssertExists("reports/1.pdf")
}

func TestDownloadRespondsWithAnAttachment(t *testing.T) {
	a := newApp(t, nil)
	res := a.Get("/invoice/download").
		AssertOK().
		AssertHeader("Content-Type", "application/pdf").
		AssertHeader("Content-Disposition", "attachment; filename=invoice.pdf").
		AssertDownload("invoice.pdf").
		AssertHeaderPresent("Content-Length")
	if w, h := pageSize(t, parse(t, []byte(res.Body))); w != 841.89 || h != 595.28 {
		t.Fatalf("want a4 landscape, got %v x %v", w, h)
	}
}

func TestStreamRespondsInline(t *testing.T) {
	a := newApp(t, nil)
	a.Get("/invoice/stream").
		AssertOK().
		AssertHeader("Content-Type", "application/pdf").
		AssertHeader("Content-Disposition", "inline; filename=document.pdf")
	a.Get("/invoice/stream?name=my%20invoice.pdf").
		AssertHeader("Content-Disposition", `inline; filename="my invoice.pdf"`)
	a.Get("/invoice/stream?name="+"%D1%81%D1%87%D1%91%D1%82.pdf").
		AssertHeader("Content-Disposition", "inline; filename=schyot.pdf; filename*=utf-8''%D1%81%D1%87%D1%91%D1%82.pdf")
	// Symfony refuses a name with a slash.
	a.Get("/invoice/stream?name=a%2Fb.pdf").AssertStatus(http.StatusInternalServerError)
}

func TestLoadFileReadsOnlyInsideTheChroot(t *testing.T) {
	a := newApp(t, nil)
	ctx := a.Context()
	writeFile(t, filepath.Join(a.base, "resources", "pdf", "letter.html"), []byte(`<p>Dear Taylor</p><img src="logo.png">`))
	writeFile(t, filepath.Join(a.base, "resources", "pdf", "logo.png"), pngBytes(t))

	pdf, err := dompdf.LoadFile(ctx, "resources/pdf/letter.html")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(pdf.HTML(), "Dear Taylor") {
		t.Fatalf("got %q", pdf.HTML())
	}
	doc := pdf.Document()
	if doc.File != "resources/pdf/letter.html" || !strings.HasSuffix(doc.BaseURL, "/resources/pdf/") {
		t.Fatalf("got file %q and base %q", doc.File, doc.BaseURL)
	}
	// The image next to the file resolves against its directory.
	if _, err := pdf.SetWarnings(true).Output(ctx); err != nil {
		t.Fatal(err)
	}

	outside := filepath.Join(t.TempDir(), "secret.html")
	writeFile(t, outside, []byte("secret"))
	if _, err := dompdf.LoadFile(ctx, outside); !errors.Is(err, dompdf.ErrNotAllowed) {
		t.Fatalf("want ErrNotAllowed outside the chroot, got %v", err)
	}
	if _, err := dompdf.LoadFile(ctx, "../"+filepath.Base(a.base)+"/../etc/passwd"); err == nil {
		t.Fatal("want an error for a path that climbs out")
	}
}

func TestLocalImagesResolveAgainstThePublicPath(t *testing.T) {
	a := newApp(t, nil)
	ctx := a.Context()
	writeFile(t, filepath.Join(a.base, "public", "images", "logo.png"), pngBytes(t))
	if _, err := dompdf.LoadHTML(ctx, `<img src="images/logo.png">`).SetWarnings(true).Output(ctx); err != nil {
		t.Fatalf("want the image found under public: %v", err)
	}
	_, err := dompdf.LoadHTML(ctx, `<img src="images/missing.png">`).SetWarnings(true).Output(ctx)
	var warnings *dompdf.WarningsError
	if !errors.As(err, &warnings) {
		t.Fatalf("want warnings for a missing image, got %v", err)
	}
}

func TestDataURIImagesLoad(t *testing.T) {
	a := newApp(t, nil)
	ctx := a.Context()
	src := "data:image/png;base64," + base64.StdEncoding.EncodeToString(pngBytes(t))
	if _, err := dompdf.LoadHTML(ctx, `<img src="`+src+`">`).SetWarnings(true).Output(ctx); err != nil {
		t.Fatal(err)
	}
}

func TestShowWarningsFailsOnWarnings(t *testing.T) {
	a := newApp(t, nil, laraveltest.Env(map[string]string{"DOMPDF_SHOW_WARNINGS": "true"}))
	ctx := a.Context()
	_, err := dompdf.LoadHTML(ctx, `<p style="colour: red">x</p>`).Output(ctx)
	var warnings *dompdf.WarningsError
	if !errors.As(err, &warnings) || !strings.Contains(err.Error(), "colour") {
		t.Fatalf("want a warning about colour, got %v", err)
	}
	if _, err := dompdf.LoadHTML(ctx, `<p style="colour: red">x</p>`).SetWarnings(false).Output(ctx); err != nil {
		t.Fatalf("want no error with warnings off, got %v", err)
	}
	if _, err := dompdf.LoadHTML(ctx, `<p style="color: red">x</p>`).Output(ctx); err != nil {
		t.Fatalf("want no error for clean HTML, got %v", err)
	}
}

func TestRemoteImagesNeedEnableRemote(t *testing.T) {
	var hits sync.Map
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Store(r.URL.Path, true)
		w.Header().Set("Content-Type", "image/png")
		_, _ = w.Write(pngBytes(t))
	}))
	defer server.Close()
	html := `<img src="` + server.URL + `/logo.png">`

	a := newApp(t, nil)
	ctx := a.Context()
	_, err := dompdf.LoadHTML(ctx, html).SetWarnings(true).Output(ctx)
	if err == nil || !strings.Contains(err.Error(), "enable_remote") {
		t.Fatalf("want a warning about enable_remote, got %v", err)
	}
	if _, ok := hits.Load("/logo.png"); ok {
		t.Fatal("the server was asked without enable_remote")
	}

	if _, err := dompdf.LoadHTML(ctx, html).SetOption("enable_remote", true).SetWarnings(true).Output(ctx); err != nil {
		t.Fatal(err)
	}
	if _, ok := hits.Load("/logo.png"); !ok {
		t.Fatal("the image wasn't fetched with enable_remote")
	}

	_, err = dompdf.LoadHTML(ctx, html).
		SetOption("enable_remote", true).
		SetOption("allowed_remote_hosts", "example.com").
		SetWarnings(true).Output(ctx)
	if err == nil || !strings.Contains(err.Error(), "allowed_remote_hosts") {
		t.Fatalf("want a warning about allowed_remote_hosts, got %v", err)
	}
}

func TestEmbeddedFilesAreAttached(t *testing.T) {
	a := newApp(t, nil)
	ctx := a.Context()
	writeFile(t, filepath.Join(a.base, "storage", "factur-x.xml"), []byte("<invoice/>"))
	pdf, err := dompdf.LoadHTML(ctx, "<p>x</p>").
		AddEmbeddedFile(filepath.Join(a.base, "storage", "factur-x.xml"), "factur-x.xml", "Invoice data", "").
		Output(ctx)
	if err != nil {
		t.Fatal(err)
	}
	files := parse(t, pdf).Catalog.Names.EmbeddedFiles
	if len(files) != 1 || files[0].FileSpec.UF != "factur-x.xml" || files[0].FileSpec.Desc != "Invoice data" {
		t.Fatalf("got %+v", files)
	}

	_, err = dompdf.LoadHTML(ctx, "<p>x</p>").AddEmbeddedFile("/etc/hosts", "hosts", "", "").Output(ctx)
	if !errors.Is(err, dompdf.ErrNotAllowed) {
		t.Fatalf("want ErrNotAllowed for a file outside the chroot, got %v", err)
	}
}

func TestFontsInTheFontDirAreUsed(t *testing.T) {
	a := newApp(t, nil)
	ctx := a.Context()
	// A font dropped in storage/fonts is used by its family name.
	writeFile(t, filepath.Join(a.base, "storage", "fonts", "brand.ttf"), goMediumTTF())
	pdf, err := dompdf.LoadHTML(ctx, `<p style="font-family: 'Go Medium'">Brand</p>`).Output(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Contains(pdf, []byte("GoMedium")) && !bytes.Contains(pdf, []byte("Go Medium")) && !bytes.Contains(pdf, []byte("Go-Medium")) {
		t.Fatal("want the Go Medium font from the font directory embedded")
	}

	writeFile(t, filepath.Join(a.base, "storage", "fonts", "broken.ttf"), []byte("not a font"))
	if _, err := dompdf.LoadHTML(ctx, "<p>x</p>").Output(ctx); err == nil || !strings.Contains(err.Error(), "broken.ttf") {
		t.Fatalf("want an error naming the broken font, got %v", err)
	}
}

func TestRendersRunConcurrently(t *testing.T) {
	a := newApp(t, nil)
	ctx := a.Context()
	var wg sync.WaitGroup
	errs := make(chan error, 8)
	for i := range 8 {
		wg.Go(func() {
			pdf := dompdf.LoadHTML(ctx, `<h1>Invoice</h1><table><tr><td>Line</td><td>1.00</td></tr></table>`)
			// Half of them collect warnings, which run alone.
			pdf.SetWarnings(i%2 == 0)
			if _, err := pdf.Output(ctx); err != nil {
				errs <- err
			}
		})
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Error(err)
	}
}

func TestACancelledContextStopsTheRender(t *testing.T) {
	a := newApp(t, nil)
	ctx, cancel := context.WithCancel(a.Context())
	cancel()
	if _, err := dompdf.LoadHTML(ctx, "<p>x</p>").Output(ctx); !errors.Is(err, context.Canceled) {
		t.Fatalf("want context.Canceled, got %v", err)
	}
}

func TestEmptyHTMLRendersABlankPage(t *testing.T) {
	a := newApp(t, nil)
	pdf, err := dompdf.From(a.Context()).Make().Output(a.Context())
	if err != nil {
		t.Fatal(err)
	}
	if pages := len(parse(t, pdf).Catalog.Pages.FlattenInherit()); pages != 1 {
		t.Fatalf("want one blank page, got %d", pages)
	}
}

func pngBytes(t testing.TB) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, 4, 4))
	for x := range 4 {
		for y := range 4 {
			img.Set(x, y, color.RGBA{R: 200, A: 255})
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}

	return buf.Bytes()
}

func goMediumTTF() []byte {
	return gomedium.TTF
}
