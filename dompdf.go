// Package dompdf makes PDFs from HTML and views in Laravel for Go, after
// barryvdh/laravel-dompdf: load HTML, a view or a file, set the paper, then
// output, save, download or stream the PDF.
//
// Install it in bootstrap/app.go:
//
//	Packages: []laravel.Package{dompdf.New()},
//
// Then make PDFs in handlers, jobs and commands:
//
//	func Invoice(r *web.Request) *web.Response {
//		pdf, err := dompdf.LoadView(r, "pdf.invoice", invoice)
//		if err != nil {
//			return web.Fail(err)
//		}
//
//		return pdf.SetPaper("a4", "landscape").Download("invoice.pdf")
//	}
//
// PDFs are rendered in pure Go by [NativeRenderer], without cgo, PHP or a
// browser. Set [Config.Renderer] to render with another engine, such as the
// chrome package's headless Chrome.
package dompdf

import (
	"context"
	"errors"
	"path/filepath"
	"sync/atomic"

	laravel "go.laravel.com"
)

// DomPDF is the package and its service: the settings every [PDF] starts
// from, and the renderer that draws them.
type DomPDF struct {
	configure []func(cfg *Config)
	config    Config
	renderer  Renderer
	basePath  string
	recorder  atomic.Pointer[recorderSlot]
}

// New returns the package. Each configure function changes the settings
// read from the environment.
func New(configure ...func(cfg *Config)) *DomPDF {
	return &DomPDF{configure: configure}
}

// Register installs the package: it reads the settings, checks them, and
// registers the service that [From] returns. laravel-dompdf has no routes,
// commands or migrations, so neither does this package.
func (d *DomPDF) Register(app *laravel.Registrar) error {
	appConfig := app.Config()
	base, err := filepath.Abs(appConfig.App.BasePath)
	if err != nil {
		return err
	}
	appInfo := appConfig.App
	appInfo.BasePath = base
	cfg := configFromEnv(app.Env(), appInfo)
	for _, change := range d.configure {
		change(&cfg)
	}
	cfg.resolve(base)
	if err := cfg.check(appConfig); err != nil {
		return err
	}

	d.config = cfg
	d.basePath = base
	d.renderer = cfg.Renderer
	if d.renderer == nil {
		d.renderer = NewNativeRenderer()
	}
	app.Services(d)

	return nil
}

// From returns the DomPDF that ctx's application installed. It panics when
// the application didn't list the package in laravel.Options.Packages.
func From(ctx context.Context) *DomPDF {
	return laravel.ServicesOf[*DomPDF](ctx)
}

// Config returns a copy of the settings.
func (d *DomPDF) Config() Config {
	cfg := d.config
	cfg.Options = cfg.Options.clone()

	return cfg
}

// Renderer returns the renderer PDFs are drawn with.
func (d *DomPDF) Renderer() Renderer {
	return d.renderer
}

// Make returns an empty PDF with the configured paper and options, as
// resolving dompdf.wrapper from Laravel's container does.
func (d *DomPDF) Make() *PDF {
	return &PDF{
		service:  d,
		warnings: d.config.ShowWarnings,
		doc: Document{
			BaseURL:     fileURL(d.config.PublicPath),
			Options:     d.config.Options.clone(),
			SystemFonts: d.config.SystemFonts,
		},
	}
}

// LoadHTML returns a PDF of html: Pdf::loadHTML($html).
func LoadHTML(ctx context.Context, html string) *PDF {
	return From(ctx).Make().LoadHTML(html)
}

// LoadView renders the view name with data and returns a PDF of its HTML:
// Pdf::loadView($view, $data). Render the view from a job or command with
// the ctx it received; a view that calls the request's helpers, such as
// csrfField, needs a request.
func LoadView(ctx context.Context, name string, data any) (*PDF, error) {
	return From(ctx).Make().LoadView(ctx, name, data)
}

// LoadFile returns a PDF of the HTML file at path: Pdf::loadFile($file).
// As in dompdf, a local file must be inside the chroot, and a URL needs
// enable_remote.
func LoadFile(ctx context.Context, path string) (*PDF, error) {
	return From(ctx).Make().LoadFile(ctx, path)
}

// Action is what was done with a PDF a [Recorder] saw.
type Action string

// The actions a [Recorder] sees.
const (
	// ActionOutput is a call to Output or Render.
	ActionOutput Action = "output"
	// ActionSave is a call to Save or SaveTo.
	ActionSave Action = "save"
	// ActionDownload is a response from Download.
	ActionDownload Action = "download"
	// ActionStream is a response from Stream.
	ActionStream Action = "stream"
)

// Record is one PDF a faked DomPDF was asked for.
type Record struct {
	// Action is what was done with it.
	Action Action
	// Document is what would have been rendered.
	Document *Document
	// Path and Disk are where Save would have written it. Disk is empty for
	// a file path.
	Path, Disk string
	// Filename is the name Download or Stream gave it.
	Filename string
}

// Recorder receives the PDFs a faked DomPDF is asked for, instead of them
// being rendered or saved. The dompdftest package's Fake is one.
type Recorder interface {
	Record(ctx context.Context, record Record)
}

type recorderSlot struct{ recorder Recorder }

// ErrAlreadyFaked is returned by [DomPDF.Fake] when a recorder is in place.
var ErrAlreadyFaked = errors.New("dompdf: a fake is already installed")

// Fake makes the DomPDF hand each PDF to r instead of rendering or saving
// it: Output returns [DummyPDF], Save writes nothing, and responses carry
// DummyPDF. Call stop to render again. Tests use dompdftest.New rather
// than calling Fake.
func (d *DomPDF) Fake(r Recorder) (stop func(), err error) {
	slot := &recorderSlot{recorder: r}
	if !d.recorder.CompareAndSwap(nil, slot) {
		return nil, ErrAlreadyFaked
	}

	return func() { d.recorder.CompareAndSwap(slot, nil) }, nil
}

func (d *DomPDF) faked() Recorder {
	if slot := d.recorder.Load(); slot != nil {
		return slot.recorder
	}

	return nil
}
