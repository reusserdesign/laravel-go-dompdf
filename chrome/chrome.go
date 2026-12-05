// Package chrome renders dompdf documents with headless Chrome or Chromium,
// for layouts the pure Go renderer can't draw, such as CSS grid:
//
//	Packages: []laravel.Package{
//		dompdf.New(func(cfg *dompdf.Config) {
//			cfg.Renderer = chrome.New()
//		}),
//	},
//
// It runs the browser's --print-to-pdf for each document, so the browser
// must be installed where the application runs. It uses no cgo and no
// network protocol, only the browser's command line.
//
// Chrome loads what the HTML refers to itself, so the document's chroot
// isn't enforced for file:// URLs: render only HTML you trust. Without
// enable_remote, Chrome resolves no host names, so it can't load remote
// resources.
package chrome

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"time"

	dompdf "github.com/reusserdesign/laravel-go-dompdf"
)

// Renderer prints documents to PDF with headless Chrome. Its zero value
// finds the browser on the PATH or in the usual install locations.
type Renderer struct {
	// Path is the browser's executable. When empty, CHROME_PATH is used,
	// then the first of google-chrome, google-chrome-stable, chromium,
	// chromium-browser, chrome and msedge on the PATH, then the macOS and
	// Windows install locations.
	Path string
	// Args are extra command line flags, such as --no-sandbox, which Chrome
	// needs when it runs as root in a container.
	Args []string
	// Timeout bounds each render. Zero is a minute.
	Timeout time.Duration
}

// New returns a Renderer that finds the browser itself.
func New() *Renderer {
	return &Renderer{}
}

// ErrNotFound is returned when no browser can be found.
var ErrNotFound = errors.New("chrome: no Chrome or Chromium executable found: install one or set Renderer.Path or CHROME_PATH")

// Render prints doc to PDF. The paper and default font are set with a
// stylesheet ahead of the document's own, so its @page rules win, as with
// dompdf. Document information and embedded files aren't supported, and
// the browser doesn't report warnings.
func (r *Renderer) Render(ctx context.Context, doc *dompdf.Document) ([]byte, error) {
	if len(doc.Attachments) > 0 {
		return nil, errors.New("chrome: embedded files aren't supported by the chrome renderer")
	}
	executable, err := r.executable()
	if err != nil {
		return nil, err
	}
	timeout := r.Timeout
	if timeout <= 0 {
		timeout = time.Minute
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	dir, err := os.MkdirTemp(doc.Options.TempDir, "dompdf-chrome-")
	if err != nil {
		return nil, fmt.Errorf("chrome: making a temporary directory: %w", err)
	}
	defer os.RemoveAll(dir)
	page := filepath.Join(dir, "document.html")
	if err := os.WriteFile(page, []byte(prepare(doc)), 0o600); err != nil {
		return nil, fmt.Errorf("chrome: writing the document: %w", err)
	}
	output := filepath.Join(dir, "document.pdf")

	args := []string{
		"--headless",
		"--disable-gpu",
		"--no-first-run",
		"--no-default-browser-check",
		"--disable-extensions",
		"--no-pdf-header-footer",
		"--user-data-dir=" + filepath.Join(dir, "profile"),
		"--print-to-pdf=" + output,
	}
	if !doc.Options.EnableRemote {
		args = append(args, "--host-resolver-rules=MAP * ~NOTFOUND")
	}
	args = append(args, r.Args...)
	args = append(args, fileURL(page))

	cmd := exec.CommandContext(ctx, executable, args...)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	cmd.WaitDelay = 5 * time.Second
	if err := cmd.Run(); err != nil {
		if ctx.Err() != nil {
			return nil, fmt.Errorf("chrome: printing the document: %w", ctx.Err())
		}

		return nil, fmt.Errorf("chrome: printing the document: %w: %s", err, tail(stderr.String()))
	}
	pdf, err := os.ReadFile(output)
	if err != nil || !bytes.HasPrefix(pdf, []byte("%PDF")) {
		return nil, fmt.Errorf("chrome: the browser wrote no PDF: %s", tail(stderr.String()))
	}

	return pdf, nil
}

func (r *Renderer) executable() (string, error) {
	if r.Path != "" {
		return r.Path, nil
	}
	if path := os.Getenv("CHROME_PATH"); path != "" {
		return path, nil
	}
	for _, name := range []string{"google-chrome", "google-chrome-stable", "chromium", "chromium-browser", "chrome", "msedge"} {
		if path, err := exec.LookPath(name); err == nil {
			return path, nil
		}
	}
	var candidates []string
	switch runtime.GOOS {
	case "darwin":
		candidates = []string{
			"/Applications/Google Chrome.app/Contents/MacOS/Google Chrome",
			"/Applications/Chromium.app/Contents/MacOS/Chromium",
			"/Applications/Microsoft Edge.app/Contents/MacOS/Microsoft Edge",
		}
	case "windows":
		for _, root := range []string{os.Getenv("ProgramFiles"), os.Getenv("ProgramFiles(x86)"), os.Getenv("LocalAppData")} {
			if root != "" {
				candidates = append(candidates,
					filepath.Join(root, "Google", "Chrome", "Application", "chrome.exe"),
					filepath.Join(root, "Microsoft", "Edge", "Application", "msedge.exe"))
			}
		}
	}
	for _, path := range candidates {
		if info, err := os.Stat(path); err == nil && !info.IsDir() {
			return path, nil
		}
	}

	return "", ErrNotFound
}

var (
	headTag = regexp.MustCompile(`(?i)<head(\s[^>]*)?>`)
	htmlTag = regexp.MustCompile(`(?i)<html(\s[^>]*)?>`)
)

// prepare adds a <base> for the document's base URL and the default
// stylesheet at the start of the head, so the document's own CSS overrides
// it.
func prepare(doc *dompdf.Document) string {
	inject := fmt.Sprintf(`<base href="%s"><style>@page { size: %spt %spt; margin: 1.2cm } html { font-family: %s }</style>`,
		escapeAttribute(doc.BaseURL),
		strconv.FormatFloat(doc.Paper.Width, 'f', -1, 64),
		strconv.FormatFloat(doc.Paper.Height, 'f', -1, 64),
		fontFamily(doc.Options.DefaultFont))
	html := doc.HTML
	if loc := headTag.FindStringIndex(html); loc != nil {
		return html[:loc[1]] + inject + html[loc[1]:]
	}
	if loc := htmlTag.FindStringIndex(html); loc != nil {
		return html[:loc[1]] + "<head>" + inject + "</head>" + html[loc[1]:]
	}

	return "<head>" + inject + "</head>" + html
}

func fontFamily(family string) string {
	family = strings.TrimSpace(family)
	switch strings.ToLower(family) {
	case "serif", "sans-serif", "monospace", "cursive", "fantasy", "system-ui":
		return strings.ToLower(family)
	case "":
		return "serif"
	}

	return `"` + strings.NewReplacer(`\`, `\\`, `"`, `\"`, "<", "", ">", "", "\n", " ").Replace(family) + `", serif`
}

func escapeAttribute(value string) string {
	return strings.NewReplacer("&", "&amp;", `"`, "&quot;", "<", "&lt;", ">", "&gt;").Replace(value)
}

func fileURL(path string) string {
	path = filepath.ToSlash(path)
	if !strings.HasPrefix(path, "/") {
		path = "/" + path
	}

	return (&url.URL{Scheme: "file", Path: path}).String()
}

// tail returns the end of the browser's output, which says why it failed.
func tail(output string) string {
	output = strings.TrimSpace(output)
	if len(output) > 2000 {
		output = output[len(output)-2000:]
	}
	if output == "" {
		return "the browser printed nothing"
	}

	return output
}
