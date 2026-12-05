package dompdf_test

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"
	"testing/fstest"

	"github.com/benoitkugler/pdf/model"
	"github.com/benoitkugler/pdf/reader"
	laravel "go.laravel.com"
	"go.laravel.com/config"
	"go.laravel.com/laraveltest"
	"go.laravel.com/routing"
	"go.laravel.com/web"

	dompdf "github.com/reusserdesign/laravel-go-dompdf"
)

// invoice is the data of the pdf.invoice view.
type invoice struct {
	Number string
	Lines  []line
}

type line struct {
	Description string
	Total       string
}

var views = fstest.MapFS{
	"pdf/invoice.html": {Data: []byte(`<!DOCTYPE html>
<html><head><title>Invoice {{.Number}}</title></head>
<body><h1>Invoice #{{.Number}}</h1>
<table>{{range .Lines}}<tr><td>{{.Description}}</td><td>{{.Total}}</td></tr>{{end}}</table>
</body></html>`)},
	"pdf/broken.html": {Data: []byte(`{{.Missing.Field}}`)},
}

// app is a test application with the package installed, its base path a
// temporary directory with a public directory in it.
type app struct {
	*laraveltest.Client
	base string
}

func newApp(t testing.TB, configure func(cfg *dompdf.Config), with ...laraveltest.Option) *app {
	t.Helper()
	base := t.TempDir()
	if err := os.MkdirAll(filepath.Join(base, "public", "images"), 0o755); err != nil {
		t.Fatal(err)
	}
	var configures []func(cfg *dompdf.Config)
	if configure != nil {
		configures = append(configures, configure)
	}
	with = append([]laraveltest.Option{laraveltest.Env(map[string]string{"APP_BASE_PATH": base})}, with...)
	client := laraveltest.New(t, laravel.Options{
		Packages: []laravel.Package{dompdf.New(configures...)},
		Views:    views,
		Routes: laravel.Routes{
			Web: func(route *routing.Router, _ *config.Config) {
				route.Get("/invoice/download", func(r *web.Request) *web.Response {
					pdf, err := dompdf.LoadView(r, "pdf.invoice", invoice{Number: "1"})
					if err != nil {
						return web.Fail(err)
					}

					return pdf.SetPaper("a4", "landscape").Download("invoice.pdf")
				})
				route.Get("/invoice/stream", func(r *web.Request) *web.Response {
					return dompdf.LoadHTML(r, "<p>Hello</p>").Stream(r.URL.Query().Get("name"))
				})
				route.Get("/invoice/broken", func(r *web.Request) *web.Response {
					return dompdf.LoadHTML(r, "<p>Hello</p>").SetOption("dpi", "many").Download("x.pdf")
				})
			},
		},
	}, with...)

	return &app{Client: client, base: base}
}

// parse reads a PDF, failing the test when it isn't one.
func parse(t testing.TB, pdf []byte) model.Document {
	t.Helper()
	doc, _, err := reader.ParsePDFReader(bytes.NewReader(pdf), reader.Options{})
	if err != nil {
		t.Fatalf("the output isn't a PDF: %v", err)
	}

	return doc
}

// pageSize returns the size of a PDF's first page, in points, rounded to
// two places.
func pageSize(t testing.TB, doc model.Document) (float64, float64) {
	t.Helper()
	pages := doc.Catalog.Pages.FlattenInherit()
	if len(pages) == 0 {
		t.Fatal("the PDF has no pages")
	}
	box := pages[0].MediaBox

	return round(float64(box.Urx - box.Llx)), round(float64(box.Ury - box.Lly))
}

func round(f float64) float64 {
	return float64(int(f*100+0.5)) / 100
}

func writeFile(t testing.TB, path string, content []byte) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, content, 0o644); err != nil {
		t.Fatal(err)
	}
}
