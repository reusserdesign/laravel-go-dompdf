package dompdf

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

// Renderer turns a document's HTML into a PDF. [NativeRenderer] is the
// default; the chrome package has one that prints with headless Chrome.
// Write your own to use another engine, such as a Gotenberg service.
type Renderer interface {
	// Render returns the PDF of doc. Load images, stylesheets and fonts the
	// HTML refers to with doc.Fetch, so the document's chroot and remote
	// settings apply. A Renderer must be safe for concurrent use.
	Render(ctx context.Context, doc *Document) ([]byte, error)
}

// Document is what a [PDF] hands its renderer, and what dompdftest records.
type Document struct {
	// HTML is the markup to render.
	HTML string
	// View and Data are the view the HTML was rendered from and its data,
	// when it came from LoadView.
	View string
	Data any
	// File is the file the HTML was read from, when it came from LoadFile.
	File string
	// BaseURL is where relative URLs in the HTML resolve: a file:// URL of
	// the public path, or of File's directory.
	BaseURL string
	// Paper is the page size.
	Paper Paper
	// Options are the dompdf options for this document.
	Options Options
	// Info is the document information AddInfo set, such as Title and
	// Author.
	Info map[string]string
	// Attachments are the files AddEmbeddedFile embeds.
	Attachments []Attachment
	// ShowWarnings asks the renderer to fail on warnings.
	ShowWarnings bool
	// SystemFonts lets the renderer use the machine's fonts.
	SystemFonts bool

	// transport fetches remote resources, replaceable in tests.
	transport http.RoundTripper
}

// Attachment is a file embedded in the PDF.
type Attachment struct {
	// Path is the file's path; its contents are read when the PDF renders.
	Path string
	// Name is the file's name in the PDF, and Description its description.
	Name, Description string
	// MimeType is the file's type, such as text/xml.
	MimeType string
}

// Resource is a file a document refers to, such as an image.
type Resource struct {
	// Content is the file's bytes.
	Content []byte
	// MimeType is its type, from the response or the file's extension. It
	// may be empty.
	MimeType string
	// URL is where it was found, after any redirect.
	URL string
}

// ErrNotAllowed is returned by [Document.Fetch] for a resource the
// document's options don't allow: a protocol that isn't allowed, a remote
// URL without EnableRemote, a host that isn't allowed, or a file outside
// the chroot.
var ErrNotAllowed = errors.New("dompdf: resource not allowed")

// maxResource bounds what Fetch reads, so a document can't exhaust memory.
const maxResource = 64 << 20

// Fetch loads the resource at rawURL, applying dompdf's rules: data: URLs;
// local files (file:// URLs and paths) only inside the chroot; and http and
// https only with EnableRemote, from AllowedRemoteHosts when set. Each
// protocol must also be in AllowedProtocols. Relative URLs resolve against
// BaseURL.
func (d *Document) Fetch(ctx context.Context, rawURL string) (Resource, error) {
	target := strings.TrimSpace(rawURL)
	if strings.HasPrefix(strings.ToLower(target), "data:") {
		if !d.allows("data") {
			return Resource{}, fmt.Errorf("%w: the data protocol isn't in allowed_protocols", ErrNotAllowed)
		}

		return decodeDataURL(target)
	}

	resolved, err := d.resolve(target)
	if err != nil {
		return Resource{}, err
	}
	switch resolved.Scheme {
	case "file":
		if !d.allows("file") {
			return Resource{}, fmt.Errorf("%w: the file protocol isn't in allowed_protocols", ErrNotAllowed)
		}

		return d.readFile(resolved)
	case "http", "https":
		if !d.allows(resolved.Scheme) {
			return Resource{}, fmt.Errorf("%w: the %s protocol isn't in allowed_protocols", ErrNotAllowed, resolved.Scheme)
		}
		if !d.Options.EnableRemote {
			return Resource{}, fmt.Errorf("%w: remote file requested, but enable_remote is off: %s", ErrNotAllowed, resolved.Redacted())
		}
		if err := d.allowsHost(resolved); err != nil {
			return Resource{}, err
		}

		return d.download(ctx, resolved)
	}

	return Resource{}, fmt.Errorf("%w: the %q protocol isn't supported", ErrNotAllowed, resolved.Scheme)
}

// allowsHost checks u's host against AllowedRemoteHosts.
func (d *Document) allowsHost(u *url.URL) error {
	hosts := d.Options.AllowedRemoteHosts
	if len(hosts) == 0 || slices.ContainsFunc(hosts, func(host string) bool { return strings.EqualFold(host, u.Hostname()) }) {
		return nil
	}

	return fmt.Errorf("%w: the host %s isn't in allowed_remote_hosts", ErrNotAllowed, u.Hostname())
}

func (d *Document) allows(protocol string) bool {
	return slices.Contains(d.Options.AllowedProtocols, protocol)
}

// resolve makes target absolute against the base URL. A bare path is a
// local file, as it is to dompdf.
func (d *Document) resolve(target string) (*url.URL, error) {
	if filepath.IsAbs(target) && !strings.HasPrefix(target, "//") {
		return &url.URL{Scheme: "file", Path: filepath.ToSlash(target)}, nil
	}
	ref, err := url.Parse(target)
	if err != nil {
		return nil, fmt.Errorf("dompdf: the URL %q can't be parsed: %w", target, err)
	}
	if ref.IsAbs() {
		return ref, nil
	}
	base, err := url.Parse(d.BaseURL)
	if err != nil || d.BaseURL == "" {
		return nil, fmt.Errorf("dompdf: the relative URL %q has no base URL to resolve against", target)
	}

	return base.ResolveReference(ref), nil
}

func (d *Document) readFile(u *url.URL) (Resource, error) {
	path, err := url.PathUnescape(u.Path)
	if err != nil {
		path = u.Path
	}
	path = filepath.FromSlash(path)
	real, err := filepath.EvalSymlinks(path)
	if err != nil {
		return Resource{}, fmt.Errorf("dompdf: the file %s can't be read: %w", path, err)
	}
	if !d.inChroot(real) {
		return Resource{}, fmt.Errorf("%w: permission denied on %s, which isn't under the chroot", ErrNotAllowed, path)
	}
	content, err := readLimited(real)
	if err != nil {
		return Resource{}, err
	}

	return Resource{Content: content, MimeType: mime.TypeByExtension(filepath.Ext(real)), URL: u.String()}, nil
}

// inChroot reports whether the real path is inside one of the chroot's
// directories.
func (d *Document) inChroot(real string) bool {
	return slices.ContainsFunc(d.Options.Chroot, func(dir string) bool {
		root, err := filepath.EvalSymlinks(dir)
		if err != nil {
			return false
		}
		rel, err := filepath.Rel(root, real)

		return err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
	})
}

func readLimited(path string) ([]byte, error) {
	file, err := os.Open(path)
	if err != nil {
		return nil, fmt.Errorf("dompdf: the file %s can't be read: %w", path, err)
	}
	defer file.Close()
	content, err := io.ReadAll(io.LimitReader(file, maxResource+1))
	if err != nil {
		return nil, fmt.Errorf("dompdf: the file %s can't be read: %w", path, err)
	}
	if len(content) > maxResource {
		return nil, fmt.Errorf("dompdf: the file %s is larger than %d bytes", path, maxResource)
	}

	return content, nil
}

func (d *Document) download(ctx context.Context, u *url.URL) (Resource, error) {
	client := &http.Client{
		Transport: d.transport,
		Timeout:   30 * time.Second,
		// A redirect is held to the same rules as the URL it came from.
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if len(via) >= 10 {
				return errors.New("stopped after 10 redirects")
			}
			if !d.allows(req.URL.Scheme) || (req.URL.Scheme != "http" && req.URL.Scheme != "https") {
				return fmt.Errorf("%w: a redirect to the %s protocol", ErrNotAllowed, req.URL.Scheme)
			}

			return d.allowsHost(req.URL)
		},
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return Resource{}, fmt.Errorf("dompdf: fetching %s: %w", u.Redacted(), err)
	}
	res, err := client.Do(req)
	if err != nil {
		return Resource{}, fmt.Errorf("dompdf: fetching %s: %w", u.Redacted(), err)
	}
	defer res.Body.Close()
	if res.StatusCode < 200 || res.StatusCode > 299 {
		return Resource{}, fmt.Errorf("dompdf: fetching %s: the server answered %s", u.Redacted(), res.Status)
	}
	content, err := io.ReadAll(io.LimitReader(res.Body, maxResource+1))
	if err != nil {
		return Resource{}, fmt.Errorf("dompdf: fetching %s: %w", u.Redacted(), err)
	}
	if len(content) > maxResource {
		return Resource{}, fmt.Errorf("dompdf: %s is larger than %d bytes", u.Redacted(), maxResource)
	}
	contentType, _, _ := mime.ParseMediaType(res.Header.Get("Content-Type"))

	return Resource{Content: content, MimeType: contentType, URL: res.Request.URL.String()}, nil
}

// decodeDataURL decodes an RFC 2397 data: URL.
func decodeDataURL(raw string) (Resource, error) {
	header, data, ok := strings.Cut(raw[len("data:"):], ",")
	if !ok {
		return Resource{}, errors.New("dompdf: a data: URL has no comma")
	}
	params := strings.Split(header, ";")
	mediaType := strings.TrimSpace(params[0])
	isBase64 := false
	for _, param := range params[1:] {
		if strings.EqualFold(strings.TrimSpace(param), "base64") {
			isBase64 = true
		}
	}
	var content []byte
	if isBase64 {
		cleaned := strings.Map(func(r rune) rune {
			if r == ' ' || r == '\t' || r == '\n' || r == '\r' {
				return -1
			}

			return r
		}, data)
		if unescaped, err := url.PathUnescape(cleaned); err == nil {
			cleaned = unescaped
		}
		decoded, err := base64.StdEncoding.DecodeString(cleaned)
		if err != nil {
			decoded, err = base64.RawStdEncoding.DecodeString(strings.TrimRight(cleaned, "="))
			if err != nil {
				return Resource{}, fmt.Errorf("dompdf: a data: URL isn't valid base64: %w", err)
			}
		}
		content = decoded
	} else {
		unescaped, err := url.PathUnescape(data)
		if err != nil {
			return Resource{}, fmt.Errorf("dompdf: a data: URL can't be decoded: %w", err)
		}
		content = []byte(unescaped)
	}
	if mediaType == "" {
		mediaType = "text/plain"
	}

	return Resource{Content: bytes.Clone(content), MimeType: mediaType, URL: "data:"}, nil
}

// clone returns a copy of d that shares no slices or maps with it.
func (d *Document) clone() *Document {
	out := *d
	out.Options = d.Options.clone()
	if d.Info != nil {
		out.Info = make(map[string]string, len(d.Info))
		for key, value := range d.Info {
			out.Info[key] = value
		}
	}
	out.Attachments = slices.Clone(d.Attachments)

	return &out
}

// fileURL returns the file:// URL of the directory dir, ending in a slash so
// relative URLs resolve inside it.
func fileURL(dir string) string {
	path := filepath.ToSlash(dir)
	if !strings.HasPrefix(path, "/") {
		path = "/" + path
	}
	if !strings.HasSuffix(path, "/") {
		path += "/"
	}

	return (&url.URL{Scheme: "file", Path: path}).String()
}
