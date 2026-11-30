package ui

import (
	"context"
	"encoding/json"
	"io"

	"github.com/a-h/templ"
)

// Brand is the app's name and look, as far as the platform needs it: the shell,
// page titles, theme-color, the web app manifest, emails and passkey prompts
// all read it. An app sets it once, in internal/app/app.go (kernel.Brand).
type Brand struct {
	Name      string // "Acme": the shell, titles, emails, passkey prompts
	ShortName string // under the home-screen icon (default Name)
	// Mark is drawn before the name in the default shell (default: root/icon.svg).
	Mark   templ.Component
	Colors BrandColors
}

// BrandColors are the browser chrome's colours: theme-color in each scheme, and
// the manifest's (the splash screen and title bar of an installed app).
type BrandColors struct {
	Light, Dark string // theme-color per prefers-color-scheme, e.g. "#f7f7f8"
}

// DefaultBrand is the template's own.
var DefaultBrand = Brand{Name: "bootstrap", Colors: BrandColors{Light: "#f7f7f8", Dark: "#111114"}}

// BrandFrom returns the request's brand (DefaultBrand's values where it's unset).
func BrandFrom(ctx context.Context) Brand { return EnvFrom(ctx).Brand.withDefaults() }

// BrandOf is b with DefaultBrand's values where it's unset.
func BrandOf(b Brand) Brand { return b.withDefaults() }

func (b Brand) withDefaults() Brand {
	if b.Name == "" {
		b.Name = DefaultBrand.Name
	}
	if b.ShortName == "" {
		b.ShortName = b.Name
	}
	if b.Colors.Light == "" {
		b.Colors.Light = DefaultBrand.Colors.Light
	}
	if b.Colors.Dark == "" {
		b.Colors.Dark = DefaultBrand.Colors.Dark
	}
	return b
}

// ManifestPath is where the web app manifest is served, built from the brand.
const ManifestPath = "/app.webmanifest"

// Manifest is the web app manifest for b. Icons are the root files the app
// ships (root/icon.svg, and PNGs beside it when it has them: has reports which).
func Manifest(b Brand, has func(name string) bool) []byte {
	b = b.withDefaults()
	type icon struct {
		Src     string `json:"src"`
		Sizes   string `json:"sizes"`
		Type    string `json:"type"`
		Purpose string `json:"purpose,omitempty"`
	}
	icons := []icon{{Src: "/icon.svg", Sizes: "any", Type: "image/svg+xml", Purpose: "any"}}
	for _, s := range []string{"192", "512"} {
		if has("root/icon-" + s + ".png") {
			icons = append(icons, icon{Src: "/icon-" + s + ".png", Sizes: s + "x" + s, Type: "image/png", Purpose: "any"})
		}
	}
	if has("root/icon-maskable.png") {
		icons = append(icons, icon{Src: "/icon-maskable.png", Sizes: "512x512", Type: "image/png", Purpose: "maskable"})
	}
	out, _ := json.MarshalIndent(map[string]any{
		"name": b.Name, "short_name": b.ShortName, "start_url": "/", "scope": "/", "display": "standalone",
		"background_color": b.Colors.Light, "theme_color": b.Colors.Light, "icons": icons,
	}, "", "  ")
	return out
}

// Layout is a page frame: it renders its children (templ.GetChildren) inside
// ui.Page. Env.Shell is the app's; Shell renders through it.
type Layout func(title string) templ.Component

// Shell frames a page in the app's shell (Env.Shell), or DefaultShell when the
// app has none. Every page, the template's included, renders through it, so an
// app that replaces the shell restyles sign-in, settings and error pages too.
func Shell(title string) templ.Component {
	return templ.ComponentFunc(func(ctx context.Context, w io.Writer) error {
		if s := EnvFrom(ctx).Shell; s != nil {
			return s(title).Render(ctx, w)
		}
		return DefaultShell(title).Render(ctx, w)
	})
}

// HeaderItems are what modules add to the shell header (the account menu, the
// tenant switcher). An app's shell renders them where it likes.
func HeaderItems(ctx context.Context) []templ.Component { return EnvFrom(ctx).Header }

// pageTitle is a page's <title>: "Settings · Acme", or just the app's name.
func pageTitle(ctx context.Context, title string) string {
	name := BrandFrom(ctx).Name
	if title == "" || title == name {
		return name
	}
	return title + " · " + name
}
