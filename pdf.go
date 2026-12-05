package dompdf

import (
	"context"
	"fmt"
	"maps"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strconv"

	"go.laravel.com/config"
	"go.laravel.com/storage"
	"go.laravel.com/view"
	"go.laravel.com/web"
)

// PDF is one document: Barryvdh\DomPDF\PDF, which the Pdf facade returns.
// Its setters return the PDF so calls chain, as in PHP:
//
//	pdf := dompdf.LoadHTML(r, html).SetPaper("a4", "landscape")
//
// A PDF renders once, when its bytes are first needed; changing it after
// that renders it again. A PDF is not safe for concurrent use.
type PDF struct {
	service  *DomPDF
	doc      Document
	paperSet bool
	warnings bool
	// err is the first error a setter met, returned when the PDF renders.
	err    error
	output []byte
}

// changed forgets the rendered output, as dompdf's $rendered flag does.
func (p *PDF) changed() *PDF {
	p.output = nil

	return p
}

// LoadHTML loads html, replacing anything loaded before: loadHTML($html).
// Relative URLs in it resolve against the public path.
func (p *PDF) LoadHTML(html string) *PDF {
	p.doc.HTML = html
	p.doc.View, p.doc.Data, p.doc.File = "", nil, ""
	p.doc.BaseURL = fileURL(p.service.config.PublicPath)

	return p.changed()
}

// LoadView renders the view name with data and loads its HTML:
// loadView($view, $data).
func (p *PDF) LoadView(ctx context.Context, name string, data any) (*PDF, error) {
	html, err := view.Render(ctx, name, data)
	if err != nil {
		return nil, err
	}
	p.LoadHTML(string(html))
	p.doc.View, p.doc.Data = name, data

	return p, nil
}

// LoadFile loads the HTML file at path: loadFile($file). A relative path is
// relative to the application's base path. As in dompdf, a local file must
// be inside the chroot, a URL needs enable_remote, and relative URLs in the
// HTML resolve against the file's directory.
func (p *PDF) LoadFile(ctx context.Context, path string) (*PDF, error) {
	probe := p.doc.clone()
	probe.BaseURL = fileURL(p.service.basePath)
	resource, err := probe.Fetch(ctx, path)
	if err != nil {
		return nil, err
	}
	p.LoadHTML(string(resource.Content))
	p.doc.File = path
	if u, err := url.Parse(resource.URL); err == nil {
		if u.Scheme == "file" {
			p.doc.BaseURL = fileURL(filepath.Dir(filepath.FromSlash(u.Path)))
		} else {
			p.doc.BaseURL = u.String()
		}
	}

	return p, nil
}

// SetPaper sets the paper size and orientation: setPaper('a4', 'landscape').
// The size is one of [PaperSizes], matched ignoring case; as in dompdf, an
// unknown size is letter. The orientation is portrait or landscape.
func (p *PDF) SetPaper(size, orientation string) *PDF {
	p.doc.Paper = namedPaper(size, orientation)
	p.paperSet = true

	return p.changed()
}

// SetCustomPaper sets a paper size in PDF points (72 to the inch), as
// setPaper([0, 0, $width, $height], $orientation) does.
func (p *PDF) SetCustomPaper(box [4]float64, orientation string) *PDF {
	p.doc.Paper = orient(Paper{Width: box[2] - box[0], Height: box[3] - box[1]}, orientation)
	p.paperSet = true

	return p.changed()
}

// Paper returns the paper the PDF renders on: the one SetPaper set, or the
// default_paper_size and default_paper_orientation options.
func (p *PDF) Paper() Paper {
	if p.paperSet {
		return p.doc.Paper
	}

	return namedPaper(p.doc.Options.DefaultPaperSize, p.doc.Options.DefaultPaperOrientation)
}

// SetOption changes one of dompdf's options for this PDF by its dompdf
// name: setOption('enable_remote', true). See [Options.Set] for the names.
// A value of the wrong type makes the PDF fail to render.
func (p *PDF) SetOption(name string, value any) *PDF {
	if err := p.doc.Options.Set(name, value); err != nil && p.err == nil {
		p.err = err
	}

	return p.changed()
}

// SetOptions replaces the PDF's options: setOptions($options,
// $mergeWithDefaults). Without merging, options not in the map return to
// dompdf's own defaults (letter paper, no remote loading); with it, to the
// configured ones.
func (p *PDF) SetOptions(options map[string]any, mergeWithDefaults bool) *PDF {
	if mergeWithDefaults {
		p.doc.Options = p.service.config.Options.clone()
	} else {
		p.doc.Options = p.service.dompdfDefaults()
	}
	for _, name := range slices.Sorted(maps.Keys(options)) {
		p.SetOption(name, options[name])
	}

	return p.changed()
}

// Options returns a copy of the PDF's options.
func (p *PDF) Options() Options {
	return p.doc.Options.clone()
}

// SetWarnings makes rendering fail when the renderer warns about the
// document, or stops it: setWarnings(true). DOMPDF_SHOW_WARNINGS sets the
// default.
func (p *PDF) SetWarnings(warnings bool) *PDF {
	p.warnings = warnings

	return p.changed()
}

// SetBasePath sets the directory relative URLs in the HTML resolve against:
// setBasePath($path).
func (p *PDF) SetBasePath(path string) *PDF {
	if !filepath.IsAbs(path) {
		path = filepath.Join(p.service.basePath, path)
	}
	p.doc.BaseURL = fileURL(path)

	return p.changed()
}

// AddInfo adds document information: addInfo(['Title' => ...]). The native
// renderer writes Title, Author, Subject, Keywords, Creator and Producer.
func (p *PDF) AddInfo(info map[string]string) *PDF {
	if p.doc.Info == nil {
		p.doc.Info = map[string]string{}
	}
	maps.Copy(p.doc.Info, info)

	return p.changed()
}

// AddEmbeddedFile embeds the file at path in the PDF as name, such as a
// ZUGFeRD or Factur-X invoice's XML: addEmbeddedFile($path, $name,
// $description, $mimeType). The file is read, inside the chroot, when the
// PDF renders. Unlike dompdf, it doesn't need PDF/A.
func (p *PDF) AddEmbeddedFile(path, name, description, mimeType string) *PDF {
	if mimeType == "" {
		mimeType = "text/xml"
	}
	p.doc.Attachments = append(p.doc.Attachments, Attachment{Path: path, Name: name, Description: description, MimeType: mimeType})

	return p.changed()
}

// HTML returns the loaded HTML.
func (p *PDF) HTML() string {
	return p.doc.HTML
}

// Document returns a copy of what the PDF hands its renderer.
func (p *PDF) Document() *Document {
	doc := p.doc.clone()
	doc.Paper = p.Paper()
	doc.ShowWarnings = p.warnings

	return doc
}

// Render renders the PDF, if it hasn't been since it last changed: render().
func (p *PDF) Render(ctx context.Context) error {
	_, err := p.render(ctx, Record{Action: ActionOutput})

	return err
}

// Output returns the PDF's bytes: output().
func (p *PDF) Output(ctx context.Context) ([]byte, error) {
	return p.render(ctx, Record{Action: ActionOutput})
}

func (p *PDF) render(ctx context.Context, record Record) ([]byte, error) {
	if p.err != nil {
		return nil, p.err
	}
	doc := p.Document()
	if recorder := p.service.faked(); recorder != nil {
		record.Document = doc
		recorder.Record(ctx, record)

		return DummyPDF(), nil
	}
	if p.output != nil {
		return p.output, nil
	}
	pdf, err := p.service.renderer.Render(ctx, doc)
	if err != nil {
		return nil, err
	}
	p.output = pdf

	return pdf, nil
}

// Save writes the PDF to filename: save($filename). It writes to the disk
// DOMPDF_DISK names when set, and otherwise to a file, relative to the
// application's base path.
func (p *PDF) Save(ctx context.Context, filename string) error {
	return p.SaveTo(ctx, filename, "")
}

// SaveTo writes the PDF to filename on the storage disk named disk:
// save($filename, $disk). An empty disk is DOMPDF_DISK's, or a file when
// that's empty too.
func (p *PDF) SaveTo(ctx context.Context, filename, disk string) error {
	if disk == "" {
		disk = p.service.config.Disk
	}
	if disk != "" {
		if _, ok := config.From(ctx).Filesystems.Disks[disk]; !ok {
			return fmt.Errorf("dompdf: there's no disk named %q in config.Filesystems.Disks", disk)
		}
	}
	pdf, err := p.render(ctx, Record{Action: ActionSave, Path: filename, Disk: disk})
	if err != nil || p.service.faked() != nil {
		return err
	}
	if disk != "" {
		return storage.From(ctx).Disk(disk).Put(ctx, filename, pdf)
	}
	if !filepath.IsAbs(filename) {
		filename = filepath.Join(p.service.basePath, filename)
	}

	return os.WriteFile(filename, pdf, 0o644)
}

// Download returns a response that downloads the PDF as filename:
// download($filename). An empty filename is document.pdf, as in PHP. The PDF
// renders when the response is sent; if it can't, the response is an
// error page.
func (p *PDF) Download(filename string) *web.Response {
	return p.respond(ActionDownload, "attachment", filename)
}

// Stream returns a response that shows the PDF in the browser as filename:
// stream($filename). An empty filename is document.pdf.
func (p *PDF) Stream(filename string) *web.Response {
	return p.respond(ActionStream, "inline", filename)
}

func (p *PDF) respond(action Action, kind, filename string) *web.Response {
	if filename == "" {
		filename = "document.pdf"
	}
	res := &web.Response{Status: http.StatusOK, Header: http.Header{}}

	return res.Then(func(r *web.Request, res *web.Response) error {
		value, err := disposition(kind, filename)
		if err != nil {
			return err
		}
		pdf, err := p.render(r, Record{Action: action, Filename: filename})
		if err != nil {
			return err
		}
		res.Body = pdf
		res.Header.Set("Content-Type", "application/pdf")
		res.Header.Set("Content-Disposition", value)
		if action == ActionDownload {
			res.Header.Set("Content-Length", strconv.Itoa(len(pdf)))
		}

		return nil
	})
}

// dompdfDefaults are Dompdf\Options' own defaults, with the paths dompdf
// keeps in its install directory moved to the application's.
func (d *DomPDF) dompdfDefaults() Options {
	return Options{
		FontDir:                 d.config.Options.FontDir,
		FontCache:               d.config.Options.FontCache,
		TempDir:                 os.TempDir(),
		Chroot:                  []string{d.basePath},
		AllowedProtocols:        []string{"data", "file", "http", "https"},
		DefaultMediaType:        "screen",
		DefaultPaperSize:        "letter",
		DefaultPaperOrientation: "portrait",
		DefaultFont:             "serif",
		DPI:                     96,
	}
}
