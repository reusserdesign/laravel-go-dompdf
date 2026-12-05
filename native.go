package dompdf

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"

	"github.com/benoitkugler/go-weasyprint/pdf"
	"github.com/benoitkugler/webrender/backend"
	pr "github.com/benoitkugler/webrender/css/properties"
	"github.com/benoitkugler/webrender/css/validation"
	"github.com/benoitkugler/webrender/html/document"
	"github.com/benoitkugler/webrender/html/tree"
	"github.com/benoitkugler/webrender/logger"
	"github.com/benoitkugler/webrender/text"
	"github.com/benoitkugler/webrender/utils"
	"github.com/go-text/typesetting/fontscan"
	"golang.org/x/image/font/gofont/gobold"
	"golang.org/x/image/font/gofont/gobolditalic"
	"golang.org/x/image/font/gofont/goitalic"
	"golang.org/x/image/font/gofont/gomono"
	"golang.org/x/image/font/gofont/gomonobold"
	"golang.org/x/image/font/gofont/goregular"
)

// NativeRenderer renders HTML and CSS to PDF in pure Go, with webrender, a
// Go port of WeasyPrint. It is the default [Renderer].
//
// It lays out documents as CSS print engines do: block and inline layout,
// floats, tables, flexbox, grid, columns, positioned elements, transforms,
// gradients, @page rules with margin boxes and page counters, page breaks,
// @font-face, images (PNG, JPEG, GIF, SVG) and links. It doesn't run
// JavaScript, and ignores box-shadow, text-shadow, filter and clip-path;
// see the README for its limits.
//
// Text uses the bundled Go fonts ("Go" and "Go Mono"), the fonts in
// FontDir, @font-face fonts, and, with SystemFonts, the machine's fonts.
type NativeRenderer struct{}

// NewNativeRenderer returns the pure Go renderer.
func NewNativeRenderer() *NativeRenderer {
	return &NativeRenderer{}
}

// webrender reports progress and warnings through two package-level loggers
// that write to stdout. They're pointed at warningSink once, so warnings can
// reach the render that asked for them and nothing reaches stdout.
var (
	quietLoggers sync.Once
	// renderLock lets renders run together, except one that collects
	// warnings: it runs alone, so the warnings it collects are its own.
	renderLock sync.RWMutex
	sinkMu     sync.Mutex
	sink       *bytes.Buffer
)

type warningSink struct{}

func (warningSink) Write(p []byte) (int, error) {
	sinkMu.Lock()
	defer sinkMu.Unlock()
	if sink != nil {
		sink.Write(p)
	}

	return len(p), nil
}

// WarningsError is the error a render that shows warnings returns when the
// renderer warned, as laravel-dompdf throws when show_warnings is on.
type WarningsError struct {
	// Warnings are the renderer's messages.
	Warnings []string
}

func (e *WarningsError) Error() string {
	return "dompdf: rendering warned: " + strings.Join(e.Warnings, "; ")
}

// Render returns the PDF of doc.
func (n *NativeRenderer) Render(ctx context.Context, doc *Document) (out []byte, err error) {
	quietLoggers.Do(func() {
		logger.ProgressLogger.SetOutput(io.Discard)
		logger.WarningLogger.SetOutput(warningSink{})
		logger.WarningLogger.SetPrefix("")
	})
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	var warnings *bytes.Buffer
	if doc.ShowWarnings {
		renderLock.Lock()
		defer renderLock.Unlock()
		warnings = &bytes.Buffer{}
		sinkMu.Lock()
		sink = warnings
		sinkMu.Unlock()
		defer func() {
			sinkMu.Lock()
			sink = nil
			sinkMu.Unlock()
		}()
	} else {
		renderLock.RLock()
		defer renderLock.RUnlock()
	}

	// webrender panics on some malformed input rather than returning an
	// error; a bad document shouldn't take the server down.
	defer func() {
		if recovered := recover(); recovered != nil {
			out, err = nil, fmt.Errorf("dompdf: the renderer failed: %v", recovered)
		}
	}()

	out, err = n.render(ctx, doc)
	if err != nil {
		return nil, err
	}
	if warnings != nil && warnings.Len() > 0 {
		var lines []string
		for line := range strings.SplitSeq(strings.TrimSpace(warnings.String()), "\n") {
			if line = strings.TrimSpace(line); line != "" {
				lines = append(lines, line)
			}
		}

		return nil, &WarningsError{Warnings: lines}
	}

	return out, nil
}

func (n *NativeRenderer) render(ctx context.Context, doc *Document) ([]byte, error) {
	fonts, err := fontConfig(doc)
	if err != nil {
		return nil, err
	}
	fetch := func(target string) (utils.RemoteRessource, error) {
		if err := ctx.Err(); err != nil {
			return utils.RemoteRessource{}, err
		}
		resource, err := doc.Fetch(ctx, target)
		if err != nil {
			return utils.RemoteRessource{}, err
		}

		return utils.RemoteRessource{Content: bytes.NewReader(resource.Content), MimeType: resource.MimeType, RedirectedUrl: resource.URL}, nil
	}

	html, err := tree.NewHTML(utils.InputString(doc.HTML), doc.BaseURL, fetch, mediaType(doc.Options.DefaultMediaType))
	if err != nil {
		return nil, fmt.Errorf("dompdf: parsing the HTML: %w", err)
	}
	defaults, err := tree.NewCSSExt(utils.InputString(defaultStylesheet(doc)), "", fonts)
	if err != nil {
		return nil, fmt.Errorf("dompdf: the default stylesheet: %w", err)
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	rendered := document.Render(html, []tree.CSS{defaults}, false, fonts)
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	attachments := make([]backend.Attachment, 0, len(doc.Attachments))
	for _, attachment := range doc.Attachments {
		resource, err := doc.Fetch(ctx, attachment.Path)
		if err != nil {
			return nil, fmt.Errorf("dompdf: embedding %s: %w", attachment.Path, err)
		}
		attachments = append(attachments, backend.Attachment{
			Title:       attachment.Name,
			Description: attachment.Description,
			Content:     resource.Content,
		})
	}

	output := pdf.NewOutput()
	rendered.Write(output, 1, attachments)
	final := output.Finalize()
	info := &final.Trailer.Info
	for key, value := range doc.Info {
		switch strings.ToLower(key) {
		case "title":
			info.Title = value
		case "author":
			info.Author = value
		case "subject":
			info.Subject = value
		case "keywords":
			info.Keywords = value
		case "creator":
			info.Creator = value
		case "producer":
			info.Producer = value
		}
	}

	var buf bytes.Buffer
	if err := final.Write(&buf, nil); err != nil {
		return nil, fmt.Errorf("dompdf: writing the PDF: %w", err)
	}

	return buf.Bytes(), nil
}

// mediaType is the media @media rules match. Dompdf matches "all" and its
// default_media_type; webrender matches its device type and "all".
func mediaType(configured string) string {
	if configured == "" {
		return "screen"
	}

	return strings.ToLower(configured)
}

// defaultStylesheet sets the paper and the default font, as dompdf does
// before the document's own CSS: a user stylesheet, so the document's
// @page rules and font-family win over it. Dompdf's own page margin is
// 1.2cm.
func defaultStylesheet(doc *Document) string {
	return fmt.Sprintf("@page { size: %spt %spt; margin: 1.2cm }\nhtml { font-family: %s }\n",
		strconv.FormatFloat(doc.Paper.Width, 'f', -1, 64),
		strconv.FormatFloat(doc.Paper.Height, 'f', -1, 64),
		fontFamily(doc.Options.DefaultFont))
}

// fontFamily writes family as a CSS font-family value: generic families as
// they are, and anything else quoted.
func fontFamily(family string) string {
	family = strings.TrimSpace(family)
	switch strings.ToLower(family) {
	case "serif", "sans-serif", "monospace", "cursive", "fantasy", "system-ui":
		return strings.ToLower(family)
	case "":
		return "serif"
	}

	return `"` + strings.NewReplacer(`\`, `\\`, `"`, `\"`, "\n", " ").Replace(family) + `", serif`
}

// bundledFonts are the Go fonts, BSD licensed, which every document has.
var bundledFonts = []struct {
	key, family, style string
	weight             int
	content            []byte
}{
	{"go-regular", "Go", "normal", 400, goregular.TTF},
	{"go-bold", "Go", "normal", 700, gobold.TTF},
	{"go-italic", "Go", "italic", 400, goitalic.TTF},
	{"go-bold-italic", "Go", "italic", 700, gobolditalic.TTF},
	{"go-mono", "Go Mono", "normal", 400, gomono.TTF},
	{"go-mono-bold", "Go Mono", "normal", 700, gomonobold.TTF},
}

// bundledScheme names the bundled fonts to webrender's font loader.
const bundledScheme = "laravel-dompdf-font:"

// fontConfig returns the fonts for one render: webrender's font
// configuration isn't safe for concurrent use, so each render has its own.
func fontConfig(doc *Document) (*text.FontConfigurationGotext, error) {
	fonts := fontscan.NewFontMap(nil)
	if doc.SystemFonts {
		if err := os.MkdirAll(doc.Options.FontCache, 0o755); err != nil {
			return nil, fmt.Errorf("dompdf: the font cache: %w", err)
		}
		if err := fonts.UseSystemFonts(doc.Options.FontCache); err != nil {
			return nil, fmt.Errorf("dompdf: loading the system fonts: %w", err)
		}
	}
	if err := addFontDir(fonts, doc.Options.FontDir); err != nil {
		return nil, err
	}
	config := text.NewFontConfigurationGotext(fonts)
	load := func(target string) (utils.RemoteRessource, error) {
		for _, font := range bundledFonts {
			if bundledScheme+font.key == target {
				return utils.RemoteRessource{Content: bytes.NewReader(font.content), MimeType: "font/ttf"}, nil
			}
		}

		return utils.RemoteRessource{}, fmt.Errorf("no bundled font %s", target)
	}
	for _, font := range bundledFonts {
		key := config.AddFontFace(validation.FontFaceDescriptors{
			Src:         []pr.TaggedString{{Tag: pr.External, S: bundledScheme + font.key}},
			FontFamily:  pr.String(font.family),
			FontStyle:   pr.String(font.style),
			FontWeight:  pr.IntString{Int: font.weight},
			FontStretch: "normal",
		}, load)
		if key == "" {
			return nil, fmt.Errorf("dompdf: the bundled font %s can't be loaded", font.key)
		}
	}

	return config, nil
}

// addFontDir adds the .ttf and .otf files in dir to fonts, under the family
// names they declare. A missing directory has no fonts.
func addFontDir(fonts *fontscan.FontMap, dir string) error {
	if dir == "" {
		return nil
	}
	entries, err := os.ReadDir(dir)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("dompdf: reading the font directory: %w", err)
	}
	for _, entry := range entries {
		switch strings.ToLower(filepath.Ext(entry.Name())) {
		case ".ttf", ".otf":
		default:
			continue
		}
		path := filepath.Join(dir, entry.Name())
		content, err := os.ReadFile(path)
		if err != nil {
			return fmt.Errorf("dompdf: reading the font %s: %w", path, err)
		}
		// The path is the font's ID, which webrender reads again to embed
		// the font in the PDF.
		if err := fonts.AddFont(bytes.NewReader(content), path, ""); err != nil {
			return fmt.Errorf("dompdf: the font %s: %w", path, err)
		}
	}

	return nil
}
