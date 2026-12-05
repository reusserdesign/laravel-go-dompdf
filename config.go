package dompdf

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"go.laravel.com/config"
)

// Config is the package's settings, the keys of laravel-dompdf's
// config/dompdf.php. Register reads them from the environment, then hands
// them to each function given to [New]:
//
//	dompdf.New(func(cfg *dompdf.Config) {
//		cfg.Options.DefaultPaperSize = "letter"
//		cfg.Renderer = chrome.New()
//	})
type Config struct {
	// ShowWarnings makes Output fail when the renderer warns about the
	// document, such as an image it can't load or a CSS property it
	// ignores: dompdf.show_warnings. DOMPDF_SHOW_WARNINGS sets it; it is off
	// unless set.
	ShowWarnings bool
	// PublicPath is where relative URLs in loaded HTML resolve, such as
	// <img src="images/logo.png">: dompdf.public_path. DOMPDF_PUBLIC_PATH
	// sets it; the application's public directory unless set.
	PublicPath string
	// Disk is the storage disk Save writes to: dompdf.disk. DOMPDF_DISK sets
	// it; when empty, Save writes to a file path.
	Disk string
	// SystemFonts lets documents use the fonts installed on the machine as
	// well as the bundled Go fonts and FontDir's. DOMPDF_SYSTEM_FONTS sets
	// it; it is off unless set, so PDFs look the same on every server.
	// Dompdf has no such setting: it only uses fonts it was given.
	SystemFonts bool
	// Options are dompdf's own options: dompdf.options.
	Options Options
	// Renderer turns documents into PDFs. Nil uses [NativeRenderer], which is
	// pure Go. See the chrome package for a headless Chrome renderer.
	Renderer Renderer
}

// Options are dompdf's options (Dompdf\Options), as config/dompdf.php sets
// them. Each is read from its DOMPDF_* variable, the names laravel-dompdf's
// "defines" use, and [PDF.SetOption] changes one for a single PDF by its
// dompdf name, such as "enable_remote" or "isRemoteEnabled".
type Options struct {
	// FontDir holds font files (.ttf, .otf, .ttc) every document may use by
	// their family name: font_dir, from DOMPDF_FONT_DIR. storage/fonts
	// unless set.
	FontDir string
	// FontCache is where the system font index is kept when SystemFonts is
	// on: font_cache, from DOMPDF_FONT_CACHE. storage/fonts unless set.
	FontCache string
	// TempDir is where renderers that need files, such as the chrome
	// package's, write them: temp_dir, from DOMPDF_TEMP_DIR. The system's
	// temporary directory unless set.
	TempDir string
	// Chroot are the directories local files may be read from, for LoadFile,
	// images and stylesheets: chroot, from DOMPDF_CHROOT (separated by
	// commas). The application's base path unless set.
	Chroot []string
	// AllowedProtocols are the URL schemes resources may be loaded with:
	// allowed_protocols, from DOMPDF_ALLOWED_PROTOCOLS. data, file, http
	// and https unless set; http and https also need EnableRemote.
	AllowedProtocols []string
	// DefaultMediaType is the CSS media type @media rules match:
	// default_media_type, from DOMPDF_DEFAULT_MEDIA_TYPE. screen unless set,
	// as in laravel-dompdf.
	DefaultMediaType string
	// DefaultPaperSize is the paper of new PDFs, one of [PaperSizes]:
	// default_paper_size, from DOMPDF_DEFAULT_PAPER_SIZE. a4 unless set.
	DefaultPaperSize string
	// DefaultPaperOrientation is portrait or landscape:
	// default_paper_orientation, from DOMPDF_DEFAULT_PAPER_ORIENTATION.
	// portrait unless set.
	DefaultPaperOrientation string
	// DefaultFont is the font family of text whose CSS names none:
	// default_font, from DOMPDF_DEFAULT_FONT. serif unless set.
	DefaultFont string
	// DPI is how many CSS pixels make an inch: dpi, from DOMPDF_DPI. 96
	// unless set. The native renderer always lays out at 96, the CSS
	// standard and dompdf's default; renderers may read it.
	DPI int
	// EnableRemote lets documents load images, stylesheets and fonts over
	// http and https: enable_remote, from DOMPDF_ENABLE_REMOTE. Off unless
	// set. Turn it on only for HTML you trust, as it lets the HTML make
	// requests from your server.
	EnableRemote bool
	// AllowedRemoteHosts limits remote loading to these hosts when set:
	// allowed_remote_hosts, from DOMPDF_ALLOWED_REMOTE_HOSTS (separated by
	// commas). Any host unless set.
	AllowedRemoteHosts []string
}

func configFromEnv(env *config.Env, app config.App) Config {
	fonts := app.StoragePath("fonts")
	chroot := []string{app.BasePath}
	if value := env.List("DOMPDF_CHROOT"); len(value) > 0 {
		chroot = value
	}
	protocols := []string{"data", "file", "http", "https"}
	if value := env.List("DOMPDF_ALLOWED_PROTOCOLS"); len(value) > 0 {
		protocols = normalizeProtocols(value)
	}

	return Config{
		ShowWarnings: env.Bool("DOMPDF_SHOW_WARNINGS", false),
		PublicPath:   env.String("DOMPDF_PUBLIC_PATH", app.PublicPath()),
		Disk:         env.String("DOMPDF_DISK", ""),
		SystemFonts:  env.Bool("DOMPDF_SYSTEM_FONTS", false),
		Options: Options{
			FontDir:                 env.String("DOMPDF_FONT_DIR", fonts),
			FontCache:               env.String("DOMPDF_FONT_CACHE", fonts),
			TempDir:                 env.String("DOMPDF_TEMP_DIR", os.TempDir()),
			Chroot:                  chroot,
			AllowedProtocols:        protocols,
			DefaultMediaType:        env.String("DOMPDF_DEFAULT_MEDIA_TYPE", "screen"),
			DefaultPaperSize:        env.String("DOMPDF_DEFAULT_PAPER_SIZE", "a4"),
			DefaultPaperOrientation: env.String("DOMPDF_DEFAULT_PAPER_ORIENTATION", "portrait"),
			DefaultFont:             env.String("DOMPDF_DEFAULT_FONT", "serif"),
			DPI:                     env.Int("DOMPDF_DPI", 96),
			EnableRemote:            env.Bool("DOMPDF_ENABLE_REMOTE", false),
			AllowedRemoteHosts:      env.List("DOMPDF_ALLOWED_REMOTE_HOSTS"),
		},
	}
}

// check reports a setting the package can't work with, so the application
// refuses to start rather than failing on its first PDF.
func (c *Config) check(app *config.Config) error {
	if _, ok := PaperSizes[strings.ToLower(c.Options.DefaultPaperSize)]; !ok {
		return fmt.Errorf("dompdf: the default paper size %q isn't one dompdf knows, such as a4 or letter: fix DOMPDF_DEFAULT_PAPER_SIZE", c.Options.DefaultPaperSize)
	}
	switch strings.ToLower(c.Options.DefaultPaperOrientation) {
	case "portrait", "landscape":
	default:
		return fmt.Errorf("dompdf: the default paper orientation %q is neither portrait nor landscape: fix DOMPDF_DEFAULT_PAPER_ORIENTATION", c.Options.DefaultPaperOrientation)
	}
	if c.Options.DPI <= 0 {
		return fmt.Errorf("dompdf: DOMPDF_DPI must be above zero, not %d", c.Options.DPI)
	}
	if c.Disk != "" {
		if _, ok := app.Filesystems.Disks[c.Disk]; !ok {
			return fmt.Errorf("dompdf: there's no disk named %q for DOMPDF_DISK in config.Filesystems.Disks", c.Disk)
		}
	}

	return nil
}

// resolve makes the paths absolute against the application's base path.
func (c *Config) resolve(base string) {
	abs := func(path string) string {
		if path == "" || filepath.IsAbs(path) {
			return path
		}

		return filepath.Join(base, path)
	}
	c.PublicPath = abs(c.PublicPath)
	c.Options.FontDir = abs(c.Options.FontDir)
	c.Options.FontCache = abs(c.Options.FontCache)
	c.Options.Chroot = slices.Clone(c.Options.Chroot)
	for i, dir := range c.Options.Chroot {
		c.Options.Chroot[i] = abs(dir)
	}
	c.Options.AllowedProtocols = normalizeProtocols(c.Options.AllowedProtocols)
}

// clone returns a copy of o that shares no slices with it.
func (o Options) clone() Options {
	o.Chroot = slices.Clone(o.Chroot)
	o.AllowedProtocols = slices.Clone(o.AllowedProtocols)
	o.AllowedRemoteHosts = slices.Clone(o.AllowedRemoteHosts)

	return o
}

// normalizeProtocols turns dompdf's "https://" keys into bare schemes.
func normalizeProtocols(protocols []string) []string {
	out := make([]string, 0, len(protocols))
	for _, protocol := range protocols {
		protocol = strings.ToLower(strings.TrimSuffix(strings.TrimSpace(protocol), "://"))
		if protocol != "" && !slices.Contains(out, protocol) {
			out = append(out, protocol)
		}
	}

	return out
}

// Set changes the option named name, as Dompdf\Options::set does: name may
// be the option's config key ("enable_remote") or its dompdf property
// ("isRemoteEnabled", "enableRemote"). Like dompdf, Set ignores names it
// doesn't know, such as options of dompdf's that don't apply here
// (enable_php, pdf_backend). It returns an error for a value of the wrong
// type.
func (o *Options) Set(name string, value any) error {
	key := strings.ToLower(strings.NewReplacer("_", "", " ", "", "-", "").Replace(name))
	key = strings.TrimPrefix(key, "is")
	var err error
	switch key {
	case "fontdir":
		o.FontDir, err = stringOption(name, value)
	case "fontcache":
		o.FontCache, err = stringOption(name, value)
	case "tempdir":
		o.TempDir, err = stringOption(name, value)
	case "chroot":
		o.Chroot, err = listOption(name, value)
	case "allowedprotocols":
		var protocols []string
		if protocols, err = listOption(name, value); err == nil {
			o.AllowedProtocols = normalizeProtocols(protocols)
		}
	case "defaultmediatype":
		o.DefaultMediaType, err = stringOption(name, value)
	case "defaultpapersize":
		o.DefaultPaperSize, err = stringOption(name, value)
	case "defaultpaperorientation":
		o.DefaultPaperOrientation, err = stringOption(name, value)
	case "defaultfont":
		o.DefaultFont, err = stringOption(name, value)
	case "dpi":
		o.DPI, err = intOption(name, value)
	case "enableremote", "remoteenabled":
		o.EnableRemote, err = boolOption(name, value)
	case "allowedremotehosts":
		o.AllowedRemoteHosts, err = listOption(name, value)
	}

	return err
}

func stringOption(name string, value any) (string, error) {
	switch v := value.(type) {
	case string:
		return v, nil
	case nil:
		return "", nil
	}

	return "", fmt.Errorf("dompdf: the option %s takes a string, not %T", name, value)
}

func boolOption(name string, value any) (bool, error) {
	switch v := value.(type) {
	case bool:
		return v, nil
	case int:
		return v != 0, nil
	case string:
		b, err := strconv.ParseBool(v)
		if err == nil {
			return b, nil
		}
	}

	return false, fmt.Errorf("dompdf: the option %s takes a bool, not %#v", name, value)
}

func intOption(name string, value any) (int, error) {
	switch v := value.(type) {
	case int:
		return v, nil
	case int64:
		return int(v), nil
	case float64:
		return int(v), nil
	case string:
		n, err := strconv.Atoi(v)
		if err == nil {
			return n, nil
		}
	}

	return 0, fmt.Errorf("dompdf: the option %s takes an integer, not %#v", name, value)
}

// listOption takes a []string, a string separated by commas, a single
// string, or a map of dompdf's allowed_protocols shape ({"https://": ...}).
func listOption(name string, value any) ([]string, error) {
	switch v := value.(type) {
	case nil:
		return nil, nil
	case []string:
		return slices.Clone(v), nil
	case string:
		var items []string
		for item := range strings.SplitSeq(v, ",") {
			if item = strings.TrimSpace(item); item != "" {
				items = append(items, item)
			}
		}

		return items, nil
	case []any:
		items := make([]string, 0, len(v))
		for _, item := range v {
			s, ok := item.(string)
			if !ok {
				return nil, fmt.Errorf("dompdf: the option %s takes strings, not %T", name, item)
			}
			items = append(items, s)
		}

		return items, nil
	case map[string]any:
		items := make([]string, 0, len(v))
		for key := range v {
			items = append(items, key)
		}
		slices.Sort(items)

		return items, nil
	}

	return nil, fmt.Errorf("dompdf: the option %s takes a list of strings, not %T", name, value)
}
