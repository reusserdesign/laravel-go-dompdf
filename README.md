# DomPDF for Laravel for Go

PDFs from HTML and views for [Laravel for Go](https://go.laravel.com), after [barryvdh/laravel-dompdf](https://github.com/barryvdh/laravel-dompdf): load HTML, a view or a file, set the paper, then output, save, download or stream the PDF.

PDFs are rendered in pure Go, with no cgo, PHP or browser, by [webrender](https://github.com/benoitkugler/webrender), a Go port of [WeasyPrint](https://weasyprint.org). An optional renderer prints with headless Chrome instead, and any other engine can be plugged in.

## Install

```shell
go get github.com/reusserdesign/laravel-go-dompdf
```

In `bootstrap/app.go`:

```go
import dompdf "github.com/reusserdesign/laravel-go-dompdf"

Packages: []laravel.Package{
	dompdf.New(),
},
```

Settings can also be changed in code, after they're read from the environment:

```go
dompdf.New(func(cfg *dompdf.Config) {
	cfg.Options.DefaultPaperSize = "letter"
})
```

## Making PDFs

The package functions are laravel-dompdf's `Pdf` facade. They take the request, or the `ctx` of a job or command:

```go
func Download(r *web.Request) *web.Response {
	invoice := ... // load the invoice

	pdf, err := dompdf.LoadView(r, "pdf.invoice", invoice)
	if err != nil {
		return web.Fail(err)
	}

	return pdf.SetPaper("a4", "landscape").Download("invoice.pdf")
}
```

| Go | PHP |
| --- | --- |
| `dompdf.LoadView(ctx, view, data)` | `Pdf::loadView($view, $data)` |
| `dompdf.LoadHTML(ctx, html)` | `Pdf::loadHTML($html)` |
| `dompdf.LoadFile(ctx, path)` | `Pdf::loadFile($path)`: only inside `chroot`; a URL needs `enable_remote` |
| `dompdf.From(ctx).Make()` | `app('dompdf.wrapper')`: an empty PDF |
| `.SetPaper("a4", "portrait")` | `setPaper('a4', 'portrait')`, with every size in dompdf's `CPDF::$PAPER_SIZES` (`dompdf.PaperSizes`) |
| `.SetCustomPaper([4]float64{0, 0, w, h}, "portrait")` | `setPaper([0, 0, $w, $h])`, in points |
| `.SetOption("enable_remote", true)` | `setOption('enable_remote', true)`; dompdf's camelCase names work too |
| `.SetOptions(map[string]any{...}, merge)` | `setOptions($options, $mergeWithDefaults)` |
| `.SetWarnings(true)` | `setWarnings(true)` |
| `.SetBasePath(dir)` | `setBasePath($dir)` |
| `.AddInfo(map[string]string{"Title": ...})` | `addInfo([...])`: `Title`, `Author`, `Subject`, `Keywords`, `Creator`, `Producer` |
| `.AddEmbeddedFile(path, name, description, mime)` | `addEmbeddedFile(...)`, for ZUGFeRD and Factur-X XML |
| `.Render(ctx)`, `.Output(ctx)` | `render()`, `output()`: the bytes |
| `.Save(ctx, path)` | `save($path)`: to `DOMPDF_DISK` when set, or else a file under the base path |
| `.SaveTo(ctx, path, "s3")` | `save($path, 's3')` |
| `.Download(name)` | `download($name)`: `Content-Disposition: attachment` and `Content-Length` |
| `.Stream(name)` | `stream($name)`: shown in the browser |

Each setter returns the PDF, so calls chain. A PDF renders once, when its bytes are first needed, and again only after it changes. `Download` and `Stream` render when the response is sent, and an error there becomes an error page. The file name defaults to `document.pdf` and is written as Symfony's `HeaderUtils::makeDisposition` writes it: `attachment; filename=invoice.pdf`, quoted only when it isn't a token, with an ASCII fallback and `filename*` for other names. A name with `/` or `\` fails, as in PHP.

Relative URLs in loaded HTML, such as `<img src="images/logo.png">`, resolve against the public path; in a loaded file, against the file's directory.

## Configuration

The settings are the keys of laravel-dompdf's `config/dompdf.php`. Its `options` are read from the `DOMPDF_*` names its `defines` use:

| Variable | Default | |
| --- | --- | --- |
| `DOMPDF_DEFAULT_PAPER_SIZE` | `a4` | Any of `dompdf.PaperSizes`; an unknown size stops the application |
| `DOMPDF_DEFAULT_PAPER_ORIENTATION` | `portrait` | Or `landscape` |
| `DOMPDF_DEFAULT_FONT` | `serif` | The font of text whose CSS names none |
| `DOMPDF_DPI` | `96` | Passed to renderers; the native renderer always lays out at 96, the CSS standard |
| `DOMPDF_DEFAULT_MEDIA_TYPE` | `screen` | The media `@media` rules match, as in laravel-dompdf. Set `print` for print stylesheets |
| `DOMPDF_ENABLE_REMOTE` | `false` | Load images, CSS and fonts over http and https. Only for HTML you trust |
| `DOMPDF_ALLOWED_REMOTE_HOSTS` | any | Hosts remote loading is limited to, separated by commas |
| `DOMPDF_ALLOWED_PROTOCOLS` | `data,file,http,https` | `https://` as dompdf writes it works too |
| `DOMPDF_CHROOT` | the base path | Directories local files may be read from, separated by commas |
| `DOMPDF_FONT_DIR` | `storage/fonts` | `.ttf` and `.otf` files every PDF may use by family name |
| `DOMPDF_FONT_CACHE` | `storage/fonts` | Where the system font index is kept |
| `DOMPDF_TEMP_DIR` | the system's | Where the Chrome renderer writes its files |
| `DOMPDF_SHOW_WARNINGS` | `false` | `show_warnings`: rendering fails with `*dompdf.WarningsError` when the renderer warns, such as about a missing image or an unknown CSS property |
| `DOMPDF_PUBLIC_PATH` | `public` | `public_path`: where relative URLs resolve |
| `DOMPDF_DISK` | none | `disk`: where `Save` writes. A disk that isn't configured stops the application |
| `DOMPDF_SYSTEM_FONTS` | `false` | Also use the machine's installed fonts. Not in laravel-dompdf |

Relative paths are relative to the application's base path.

## Fonts

Every PDF has the Go fonts, which are bundled: **Go** (regular, bold, italic, bold italic) and **Go Mono** (regular, bold). They cover Latin, Greek and Cyrillic. Text in a family the PDF doesn't have, such as `serif` or `Helvetica`, falls back to them, so dompdf's default `serif` comes out in Go unless you add a serif font.

To use your own fonts, drop `.ttf` or `.otf` files in `storage/fonts` and name their family in CSS, or load them with `@font-face`:

```css
@font-face { font-family: "Inter"; src: url("fonts/Inter-Regular.ttf"); }
body { font-family: "Inter", sans-serif; }
```

dompdf's bundled DejaVu fonts aren't included; drop them in `storage/fonts` to keep using `font-family: DejaVu Sans`. With `DOMPDF_SYSTEM_FONTS=true`, the machine's fonts are used too, so output may differ between machines. Fonts are subset into each PDF.

## What HTML and CSS the native renderer supports

The native renderer is webrender, a Go port of WeasyPrint. It follows the CSS print specs, and supports more modern CSS than dompdf:

- Block and inline layout, floats, tables (including `border-collapse`, `colspan`, `rowspan` and table headers repeated on each page), lists, and absolute, relative and fixed positioning (fixed elements repeat on every page).
- Flexbox, grid, and multiple columns.
- Borders with `border-radius`, backgrounds with images and linear and radial gradients, `opacity`, `transform`, `overflow`, and `visibility`.
- `@page` rules with `size`, margins and margin boxes (`@top-center`, `@bottom-right`...), named pages, `counter(page)` and `counter(pages)` for page numbers, and `page-break-*`, `break-*`, `orphans` and `widows`.
- `@font-face`, OpenType features, and hyphenation with `hyphens: auto` and `lang`.
- PNG, JPEG, GIF and SVG images, as `<img>`, CSS backgrounds and inline `<svg>`.
- Links, anchors and PDF bookmarks from headings.

It doesn't support:

- JavaScript, which dompdf can run inline, or `<script type="text/php">`, which laravel-dompdf turns off by default.
- `box-shadow`, `text-shadow`, `filter` and `clip-path`: they're ignored, with a warning when warnings are on.
- Interactive form fields: form controls are drawn, but not fillable.
- dompdf's `{PAGE_NUM}` and `{PAGE_COUNT}` placeholders. Use `counter(page)` and `counter(pages)` in a margin box instead.

Layout can differ from dompdf's, and webrender is younger than WeasyPrint, which its author says to keep in mind for production. Check your templates, and keep PDF views self-contained as you would for dompdf.

## Renderers

`Config.Renderer` sets the engine. The default is `dompdf.NewNativeRenderer()`. Package `chrome` prints with headless Chrome or Chromium, for layouts webrender can't draw:

```go
import "github.com/reusserdesign/laravel-go-dompdf/chrome"

dompdf.New(func(cfg *dompdf.Config) {
	cfg.Renderer = &chrome.Renderer{Args: []string{"--no-sandbox"}}
})
```

It runs the browser's `--print-to-pdf`, so the browser must be installed where the application runs (`CHROME_PATH`, the `PATH`, or the usual install locations). It uses no cgo and no extra modules. Chrome loads the files the HTML refers to itself, so `chroot` isn't enforced for `file://` URLs: render only HTML you trust. Without `enable_remote`, Chrome resolves no host names. Document information and embedded files aren't supported, and warnings aren't reported.

For another engine, such as a Gotenberg service, implement `dompdf.Renderer`:

```go
type Renderer interface {
	Render(ctx context.Context, doc *dompdf.Document) ([]byte, error)
}
```

`doc.Fetch` loads what the HTML refers to under the document's `chroot`, protocol and remote rules.

## Testing an application

Package `dompdftest` fakes PDFs: while its fake is installed, nothing is rendered or saved, and every PDF is recorded for assertions. `Output` and responses return `dompdf.DummyPDF()`, a valid blank PDF.

```go
import "github.com/reusserdesign/laravel-go-dompdf/dompdftest"

func TestInvoicesDownload(t *testing.T) {
	client := tests.New(t)
	pdfs := dompdftest.New(t, client)

	client.Get("/invoices/1/download").AssertOK().AssertDownload("invoice.pdf")

	pdfs.AssertViewIs("pdf.invoice")
	pdfs.AssertViewHas("Number", "1")
	pdfs.AssertSee("Invoice #1")
	pdfs.AssertPaper("a4", "landscape")
	pdfs.AssertDownloaded("invoice.pdf")
}
```

There's also `AssertRendered` with match functions, `AssertRenderedTimes`, `AssertNothingRendered`, `AssertDontSee`, `AssertSaved`, `AssertNotSaved`, `AssertStreamed`, and `Records` for anything else. laravel-dompdf has no fake; this one follows spatie/laravel-pdf's.

## Differences from laravel-dompdf

- **The engine.** webrender replaces dompdf, so layouts can differ; see what it supports above. `getDomPDF()` and calls passed through to the `Dompdf` object don't exist.
- **Errors are returned**, not thrown: `LoadView`, `LoadFile`, `Output` and `Save` return them, and `Download` and `Stream` turn them into error pages.
- **Fonts**: the Go fonts are bundled instead of the PDF core fonts and DejaVu, and fonts are TTF or OTF files in `font_dir` rather than ones installed with dompdf's `load_font.php`.
- **Paper**: until `SetPaper` is called, the paper follows the `default_paper_size` and `default_paper_orientation` options, including ones `SetOption` changes. `setPaper` with an array is `SetCustomPaper`.
- **Not available**: `setEncryption`, PDF/A (`setPdfA`, `pdfa.enabled`) and `setAdditionalXmpRdf`. `AddEmbeddedFile` works without PDF/A. `output()` takes no options.
- **Options that don't apply** are accepted by `SetOption` and ignored, as dompdf ignores names it doesn't know: `enable_php`, `enable_javascript`, `enable_html5_parser`, `enable_font_subsetting` (fonts are always subset), `pdf_backend`, `font_height_ratio`, `log_output_file`, `artifactPathValidation` and the debug options.
- **`convert_entities`** isn't needed: HTML is UTF-8 throughout, so `€` and `£` render as they are.
- **Warnings**: with `show_warnings`, the native renderer reports webrender's warnings. A render that collects warnings runs alone, as webrender reports them process-wide.
- `Save` with a relative path writes under the application's base path, not the working directory.

## Testing this package

```shell
go test ./...
```

The tests render real PDFs with the native renderer and read them back. The Chrome renderer's tests use a stand-in for the browser; to print with the installed browser too:

```shell
DOMPDF_TEST_CHROME=1 go test ./chrome
```

## License

MIT. laravel-dompdf is © Barry vd. Heuvel, under the MIT license; this port follows its API and adds no code of it. webrender and go-weasyprint are © Benoit Kugler under the BSD 3-Clause license, and the bundled Go fonts are © the Go Authors under a BSD license.
