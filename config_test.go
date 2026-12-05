package dompdf_test

import (
	"path/filepath"
	"strings"
	"testing"

	laravel "go.laravel.com"
	"go.laravel.com/config"
	"go.laravel.com/laraveltest"

	dompdf "github.com/reusserdesign/laravel-go-dompdf"
)

func TestTheSettingsComeFromTheEnvironment(t *testing.T) {
	a := newApp(t, nil, laraveltest.Env(map[string]string{
		"DOMPDF_SHOW_WARNINGS":             "true",
		"DOMPDF_PUBLIC_PATH":               "web",
		"DOMPDF_FONT_DIR":                  "/fonts",
		"DOMPDF_FONT_CACHE":                "cache/fonts",
		"DOMPDF_TEMP_DIR":                  "/scratch",
		"DOMPDF_CHROOT":                    "/srv/app, resources",
		"DOMPDF_ALLOWED_PROTOCOLS":         "https://, data://",
		"DOMPDF_DEFAULT_MEDIA_TYPE":        "print",
		"DOMPDF_DEFAULT_PAPER_SIZE":        "Letter",
		"DOMPDF_DEFAULT_PAPER_ORIENTATION": "landscape",
		"DOMPDF_DEFAULT_FONT":              "DejaVu Sans",
		"DOMPDF_DPI":                       "150",
		"DOMPDF_ENABLE_REMOTE":             "true",
		"DOMPDF_ALLOWED_REMOTE_HOSTS":      "cdn.example.com,example.com",
		"DOMPDF_SYSTEM_FONTS":              "true",
	}))
	cfg := dompdf.From(a.Context()).Config()
	o := cfg.Options
	switch {
	case !cfg.ShowWarnings, !cfg.SystemFonts, cfg.PublicPath != filepath.Join(a.base, "web"):
		t.Fatalf("got %+v", cfg)
	case o.FontDir != "/fonts", o.FontCache != filepath.Join(a.base, "cache", "fonts"), o.TempDir != "/scratch":
		t.Fatalf("got paths %+v", o)
	case strings.Join(o.Chroot, "|") != "/srv/app|"+filepath.Join(a.base, "resources"):
		t.Fatalf("got chroot %q", o.Chroot)
	case strings.Join(o.AllowedProtocols, "|") != "https|data":
		t.Fatalf("got protocols %q", o.AllowedProtocols)
	case o.DefaultMediaType != "print", o.DefaultPaperSize != "Letter", o.DefaultPaperOrientation != "landscape":
		t.Fatalf("got %+v", o)
	case o.DefaultFont != "DejaVu Sans", o.DPI != 150, !o.EnableRemote:
		t.Fatalf("got %+v", o)
	case strings.Join(o.AllowedRemoteHosts, "|") != "cdn.example.com|example.com":
		t.Fatalf("got hosts %q", o.AllowedRemoteHosts)
	}
}

func TestTheDefaultsAreLaravelDompdfs(t *testing.T) {
	a := newApp(t, nil)
	cfg := dompdf.From(a.Context()).Config()
	o := cfg.Options
	switch {
	case cfg.ShowWarnings, cfg.SystemFonts, cfg.Disk != "", cfg.PublicPath != filepath.Join(a.base, "public"):
		t.Fatalf("got %+v", cfg)
	case o.FontDir != filepath.Join(a.base, "storage", "fonts"), o.FontCache != o.FontDir:
		t.Fatalf("got font paths %+v", o)
	case strings.Join(o.Chroot, "|") != a.base:
		t.Fatalf("got chroot %q", o.Chroot)
	case strings.Join(o.AllowedProtocols, "|") != "data|file|http|https":
		t.Fatalf("got protocols %q", o.AllowedProtocols)
	case o.DefaultMediaType != "screen", o.DefaultPaperSize != "a4", o.DefaultPaperOrientation != "portrait":
		t.Fatalf("got %+v", o)
	case o.DefaultFont != "serif", o.DPI != 96, o.EnableRemote, len(o.AllowedRemoteHosts) != 0:
		t.Fatalf("got %+v", o)
	}
	if _, ok := dompdf.From(a.Context()).Renderer().(*dompdf.NativeRenderer); !ok {
		t.Fatal("want the native renderer by default")
	}
}

func TestConfigureFunctionsChangeTheSettings(t *testing.T) {
	a := newApp(t, func(cfg *dompdf.Config) {
		cfg.Options.DefaultPaperSize = "a5"
		cfg.Options.Chroot = append(cfg.Options.Chroot, "templates")
	})
	cfg := dompdf.From(a.Context()).Config()
	if cfg.Options.DefaultPaperSize != "a5" || cfg.Options.Chroot[1] != filepath.Join(a.base, "templates") {
		t.Fatalf("got %+v", cfg.Options)
	}
	// Config returns a copy.
	cfg.Options.Chroot[0] = "/changed"
	if dompdf.From(a.Context()).Config().Options.Chroot[0] == "/changed" {
		t.Fatal("Config shares its chroot")
	}
}

func TestBadSettingsStopTheApplication(t *testing.T) {
	for _, tc := range []struct {
		env  map[string]string
		want string
	}{
		{map[string]string{"DOMPDF_DEFAULT_PAPER_SIZE": "a99"}, "DOMPDF_DEFAULT_PAPER_SIZE"},
		{map[string]string{"DOMPDF_DEFAULT_PAPER_ORIENTATION": "sideways"}, "DOMPDF_DEFAULT_PAPER_ORIENTATION"},
		{map[string]string{"DOMPDF_DPI": "0"}, "DOMPDF_DPI"},
		{map[string]string{"DOMPDF_DISK": "nope"}, "DOMPDF_DISK"},
		{map[string]string{"DOMPDF_DPI": "lots"}, "DOMPDF_DPI"},
	} {
		env := config.NewEnv(tc.env)
		_, err := laravel.New(laravel.Options{
			Config:   laraveltest.Config(),
			Env:      env,
			Packages: []laravel.Package{dompdf.New()},
		})
		if err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%v: want an error naming %s, got %v", tc.env, tc.want, err)
		}
	}
}
