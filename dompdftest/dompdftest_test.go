package dompdftest_test

import (
	"bytes"
	"context"
	"fmt"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/benoitkugler/pdf/reader"
	laravel "go.laravel.com"
	"go.laravel.com/config"
	"go.laravel.com/laraveltest"
	"go.laravel.com/routing"
	"go.laravel.com/web"

	dompdf "github.com/reusserdesign/laravel-go-dompdf"
	"github.com/reusserdesign/laravel-go-dompdf/dompdftest"
)

type invoice struct {
	Number   string
	Customer map[string]string
	Lines    []string
}

// recorder is a testing.TB that keeps failures instead of failing the
// test, to check that assertions fail.
type recorder struct {
	testing.TB
	failures []string
}

func (r *recorder) Errorf(format string, args ...any) {
	r.failures = append(r.failures, fmt.Sprintf(format, args...))
}

func (r *recorder) Helper() {}

func newApp(t *testing.T) *laraveltest.Client {
	t.Helper()

	return laraveltest.New(t, laravel.Options{
		Packages: []laravel.Package{dompdf.New()},
		Views: fstest.MapFS{
			"pdf/invoice.html": {Data: []byte(`<h1>Invoice #{{.Number}}</h1>`)},
		},
		Routes: laravel.Routes{
			Web: func(route *routing.Router, _ *config.Config) {
				route.Get("/invoices/1/download", func(r *web.Request) *web.Response {
					pdf, err := dompdf.LoadView(r, "pdf.invoice", invoice{
						Number:   "1",
						Customer: map[string]string{"name": "Taylor"},
						Lines:    []string{"Coffee"},
					})
					if err != nil {
						return web.Fail(err)
					}

					return pdf.SetPaper("letter", "landscape").Download("invoice.pdf")
				})
				route.Get("/invoices/1/stream", func(r *web.Request) *web.Response {
					return dompdf.LoadHTML(r, "<p>Receipt</p>").Stream("receipt.pdf")
				})
				route.Post("/invoices/1/archive", func(r *web.Request) *web.Response {
					if err := dompdf.LoadHTML(r, "<p>Archived</p>").SaveTo(r, "invoices/1.pdf", "local"); err != nil {
						return web.Fail(err)
					}

					return web.NoContent()
				})
			},
		},
	}, laraveltest.FakeDisk("local"))
}

func TestTheFakeRecordsResponsesWithoutRendering(t *testing.T) {
	client := newApp(t)
	pdfs := dompdftest.New(t, client)
	pdfs.AssertNothingRendered()

	res := client.Get("/invoices/1/download").AssertOK().AssertDownload("invoice.pdf")
	if res.Body != string(dompdf.DummyPDF()) {
		t.Fatal("want the dummy PDF in the response")
	}
	client.Get("/invoices/1/stream").AssertOK().AssertHeader("Content-Disposition", "inline; filename=receipt.pdf")

	pdfs.AssertRenderedTimes(2)
	pdfs.AssertViewIs("pdf.invoice")
	pdfs.AssertViewHas("Number", "1")
	pdfs.AssertViewHas("Customer.name", "Taylor")
	pdfs.AssertViewHas("Lines.0")
	pdfs.AssertSee("Invoice #1")
	pdfs.AssertSee("Receipt")
	pdfs.AssertDontSee("Refund")
	pdfs.AssertDownloaded("invoice.pdf")
	pdfs.AssertStreamed("receipt.pdf")
	pdfs.AssertPaper("letter", "landscape")
	pdfs.AssertNotSaved()
	pdfs.AssertRendered(func(r dompdf.Record) bool { return r.Action == dompdf.ActionDownload && r.Document.Paper.Width == 792 })
}

func TestTheFakeRecordsSavesWithoutWriting(t *testing.T) {
	client := newApp(t)
	pdfs := dompdftest.New(t, client)

	client.Post("/invoices/1/archive", nil).AssertNoContent()

	pdfs.AssertSaved("invoices/1.pdf")
	pdfs.AssertSaved("invoices/1.pdf", "local")
	client.Disk("local").AssertMissing("invoices/1.pdf")

	out, err := dompdf.LoadHTML(client.Context(), "<p>x</p>").Output(client.Context())
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := reader.ParsePDFReader(bytes.NewReader(out), reader.Options{}); err != nil {
		t.Fatalf("the dummy PDF isn't a valid PDF: %v", err)
	}
	pdfs.AssertRendered(func(r dompdf.Record) bool { return r.Action == dompdf.ActionOutput })
}

func TestAssertionsFailWithWhatWasRecorded(t *testing.T) {
	client := newApp(t)
	rec := &recorder{TB: t}
	pdfs := dompdftest.New(rec, client)
	client.Get("/invoices/1/download").AssertOK()

	pdfs.AssertNothingRendered()
	pdfs.AssertRenderedTimes(3)
	pdfs.AssertViewIs("pdf.receipt")
	pdfs.AssertViewHas("Number", "2")
	pdfs.AssertViewHas("Missing")
	pdfs.AssertSee("Refund")
	pdfs.AssertDontSee("Invoice")
	pdfs.AssertSaved("x.pdf")
	pdfs.AssertDownloaded("other.pdf")
	pdfs.AssertStreamed("invoice.pdf")
	pdfs.AssertPaper("a4", "portrait")
	pdfs.AssertRendered(func(dompdf.Record) bool { return false })

	if len(rec.failures) != 12 {
		t.Fatalf("want 12 failures, got %d: %q", len(rec.failures), rec.failures)
	}
	if !strings.Contains(rec.failures[2], `download of view "pdf.invoice" as "invoice.pdf" (letter landscape)`) {
		t.Fatalf("want the failure to describe what was rendered, got %q", rec.failures[2])
	}
}

func TestASecondFakeFailsTheTest(t *testing.T) {
	client := newApp(t)
	dompdftest.New(t, client)
	rec := &fatalRecorder{TB: t}
	func() {
		defer func() { _ = recover() }()
		dompdftest.New(rec, client)
	}()
	if !rec.failed {
		t.Fatal("want the second fake to fail the test")
	}
}

type fatalRecorder struct {
	testing.TB
	failed bool
}

func (r *fatalRecorder) Helper() {}

func (r *fatalRecorder) Fatalf(string, ...any) {
	r.failed = true
	panic("fatal")
}

func TestTheFakeStopsWithTheTest(t *testing.T) {
	client := newApp(t)
	var service *dompdf.DomPDF
	t.Run("faked", func(t *testing.T) {
		dompdftest.New(t, client)
		service = dompdf.From(client.Context())
	})
	stop, err := service.Fake(noop{})
	if err != nil {
		t.Fatalf("want the fake gone after its test, got %v", err)
	}
	stop()
}

type noop struct{}

func (noop) Record(context.Context, dompdf.Record) {}
