// Package dompdftest fakes PDFs in an application's tests: while a [Fake] is
// installed, nothing is rendered or saved, and every PDF the application
// asks for is recorded for the assertions:
//
//	func TestInvoicesDownload(t *testing.T) {
//		client := laraveltest.New(t, bootstrap.Options())
//		pdfs := dompdftest.New(t, client)
//
//		client.Get("/invoices/1/download").AssertOK().AssertDownload("invoice.pdf")
//
//		pdfs.AssertViewIs("pdf.invoice")
//		pdfs.AssertSee("Invoice #1")
//		pdfs.AssertDownloaded("invoice.pdf")
//	}
//
// Output returns dompdf.DummyPDF, and responses carry it, so code that reads
// the bytes keeps working.
package dompdftest

import (
	"context"
	"fmt"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"

	dompdf "github.com/reusserdesign/laravel-go-dompdf"
)

// Fake records the PDFs an application asks for. It's safe for concurrent
// use.
type Fake struct {
	t       testing.TB
	mu      sync.Mutex
	records []dompdf.Record
}

// New installs a Fake on the application client tests, until the test ends,
// and returns it. It fails the test when a fake is already installed.
func New(t testing.TB, client interface{ Context() context.Context }) *Fake {
	t.Helper()
	f := &Fake{t: t}
	stop, err := dompdf.From(client.Context()).Fake(f)
	if err != nil {
		t.Fatalf("dompdftest.New: %v: keep the fake the first call returned, and assert on it", err)
	}
	t.Cleanup(stop)

	return f
}

// Record records a PDF. The application's DomPDF calls it.
func (f *Fake) Record(_ context.Context, record dompdf.Record) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.records = append(f.records, record)
}

// Records returns every PDF asked for, in order.
func (f *Fake) Records() []dompdf.Record {
	f.mu.Lock()
	defer f.mu.Unlock()

	return slices.Clone(f.records)
}

// AssertRendered fails the test unless a PDF was asked for that every match
// function accepts. Without match functions, any PDF passes.
func (f *Fake) AssertRendered(match ...func(dompdf.Record) bool) {
	f.t.Helper()
	if f.find(match...) < 0 {
		f.t.Errorf("dompdftest: no matching PDF was rendered; got %s", f.summary())
	}
}

// AssertRenderedTimes fails the test unless exactly count PDFs were asked
// for.
func (f *Fake) AssertRenderedTimes(count int) {
	f.t.Helper()
	if got := len(f.Records()); got != count {
		f.t.Errorf("dompdftest: want %d PDFs rendered, got %d: %s", count, got, f.summary())
	}
}

// AssertNothingRendered fails the test if any PDF was asked for.
func (f *Fake) AssertNothingRendered() {
	f.t.Helper()
	if len(f.Records()) > 0 {
		f.t.Errorf("dompdftest: want no PDFs rendered, got %s", f.summary())
	}
}

// AssertViewIs fails the test unless a PDF was made from the view name.
func (f *Fake) AssertViewIs(name string) {
	f.t.Helper()
	if f.find(func(r dompdf.Record) bool { return r.Document.View == name }) < 0 {
		f.t.Errorf("dompdftest: no PDF was made from the view %q; got %s", name, f.summary())
	}
}

// AssertViewHas fails the test unless a PDF's view data has path, a dotted
// path of map keys, struct fields and list indexes such as "Invoice.Lines.0",
// and, when value is given, unless it equals value.
func (f *Fake) AssertViewHas(path string, value ...any) {
	f.t.Helper()
	found := f.find(func(r dompdf.Record) bool {
		got, ok := lookup(r.Document.Data, path)
		if !ok {
			return false
		}

		return len(value) == 0 || reflect.DeepEqual(got, value[0])
	})
	if found < 0 {
		if len(value) == 0 {
			f.t.Errorf("dompdftest: no PDF's view data has %q", path)
		} else {
			f.t.Errorf("dompdftest: no PDF's view data has %q equal to %#v", path, value[0])
		}
	}
}

// AssertSee fails the test unless one PDF's HTML contains every text.
func (f *Fake) AssertSee(texts ...string) {
	f.t.Helper()
	if f.find(func(r dompdf.Record) bool {
		return !slices.ContainsFunc(texts, func(text string) bool { return !strings.Contains(r.Document.HTML, text) })
	}) < 0 {
		f.t.Errorf("dompdftest: no PDF's HTML contains %q; got %s", texts, f.summary())
	}
}

// AssertDontSee fails the test if any PDF's HTML contains one of texts.
func (f *Fake) AssertDontSee(texts ...string) {
	f.t.Helper()
	for _, record := range f.Records() {
		for _, text := range texts {
			if strings.Contains(record.Document.HTML, text) {
				f.t.Errorf("dompdftest: a PDF's HTML contains %q", text)
			}
		}
	}
}

// AssertSaved fails the test unless a PDF was saved to path, on the disk
// named disk when one is given ("" for a file path).
func (f *Fake) AssertSaved(path string, disk ...string) {
	f.t.Helper()
	if f.find(func(r dompdf.Record) bool {
		return r.Action == dompdf.ActionSave && r.Path == path && (len(disk) == 0 || r.Disk == disk[0])
	}) < 0 {
		f.t.Errorf("dompdftest: no PDF was saved to %q; got %s", path, f.summary())
	}
}

// AssertNotSaved fails the test if any PDF was saved.
func (f *Fake) AssertNotSaved() {
	f.t.Helper()
	if f.find(func(r dompdf.Record) bool { return r.Action == dompdf.ActionSave }) >= 0 {
		f.t.Errorf("dompdftest: want no PDFs saved, got %s", f.summary())
	}
}

// AssertDownloaded fails the test unless a response downloaded a PDF as
// filename.
func (f *Fake) AssertDownloaded(filename string) {
	f.t.Helper()
	if f.find(func(r dompdf.Record) bool { return r.Action == dompdf.ActionDownload && r.Filename == filename }) < 0 {
		f.t.Errorf("dompdftest: no PDF was downloaded as %q; got %s", filename, f.summary())
	}
}

// AssertStreamed fails the test unless a response showed a PDF in the
// browser as filename.
func (f *Fake) AssertStreamed(filename string) {
	f.t.Helper()
	if f.find(func(r dompdf.Record) bool { return r.Action == dompdf.ActionStream && r.Filename == filename }) < 0 {
		f.t.Errorf("dompdftest: no PDF was streamed as %q; got %s", filename, f.summary())
	}
}

// AssertPaper fails the test unless a PDF was on the paper size (such as a4)
// in orientation (portrait or landscape).
func (f *Fake) AssertPaper(size, orientation string) {
	f.t.Helper()
	if f.find(func(r dompdf.Record) bool {
		return strings.EqualFold(r.Document.Paper.Name, size) && strings.EqualFold(r.Document.Paper.Orientation, orientation)
	}) < 0 {
		f.t.Errorf("dompdftest: no PDF was on %s %s paper; got %s", size, orientation, f.summary())
	}
}

func (f *Fake) find(match ...func(dompdf.Record) bool) int {
	return slices.IndexFunc(f.Records(), func(record dompdf.Record) bool {
		return !slices.ContainsFunc(match, func(m func(dompdf.Record) bool) bool { return !m(record) })
	})
}

// summary describes what was recorded, for failure messages.
func (f *Fake) summary() string {
	records := f.Records()
	if len(records) == 0 {
		return "none"
	}
	parts := make([]string, len(records))
	for i, r := range records {
		desc := string(r.Action)
		switch {
		case r.Document.View != "":
			desc += " of view " + strconv.Quote(r.Document.View)
		case r.Document.File != "":
			desc += " of file " + strconv.Quote(r.Document.File)
		}
		switch r.Action {
		case dompdf.ActionSave:
			desc += " to " + strconv.Quote(r.Path)
			if r.Disk != "" {
				desc += " on disk " + strconv.Quote(r.Disk)
			}
		case dompdf.ActionDownload, dompdf.ActionStream:
			desc += " as " + strconv.Quote(r.Filename)
		}
		desc += fmt.Sprintf(" (%s %s)", r.Document.Paper.Name, r.Document.Paper.Orientation)
		parts[i] = desc
	}

	return strings.Join(parts, ", ")
}

// lookup follows a dotted path of map keys, struct fields and list indexes.
func lookup(data any, path string) (any, bool) {
	v := reflect.ValueOf(data)
	for part := range strings.SplitSeq(path, ".") {
		for v.Kind() == reflect.Pointer || v.Kind() == reflect.Interface {
			if v.IsNil() {
				return nil, false
			}
			v = v.Elem()
		}
		switch v.Kind() {
		case reflect.Map:
			if v.Type().Key().Kind() != reflect.String {
				return nil, false
			}
			v = v.MapIndex(reflect.ValueOf(part).Convert(v.Type().Key()))
		case reflect.Struct:
			field, ok := v.Type().FieldByName(part)
			if !ok || !field.IsExported() {
				return nil, false
			}
			var err error
			if v, err = v.FieldByIndexErr(field.Index); err != nil {
				return nil, false
			}
		case reflect.Slice, reflect.Array:
			i, err := strconv.Atoi(part)
			if err != nil || i < 0 || i >= v.Len() {
				return nil, false
			}
			v = v.Index(i)
		default:
			return nil, false
		}
		if !v.IsValid() {
			return nil, false
		}
	}
	if !v.IsValid() || !v.CanInterface() {
		return nil, false
	}

	return v.Interface(), true
}
