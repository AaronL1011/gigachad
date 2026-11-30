package ui

import (
	"context"
	"encoding/json"
	"io"
	"slices"
	"strings"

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
// the manifest's. The manifest has one theme_color, fixed at install, and
// Android paints an installed app's navigation bar with it in both schemes, so
// it's only sent when Light and Dark are the same colour. Otherwise the bar
// keeps the system's colour for the scheme, and theme-color colours the status
// bar once the page loads. Light is the splash screen's background either way.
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
	m := map[string]any{
		"name": b.Name, "short_name": b.ShortName, "start_url": "/", "scope": "/", "display": "standalone",
		"background_color": b.Colors.Light, "icons": icons,
	}
	if strings.EqualFold(b.Colors.Light, b.Colors.Dark) {
		m["theme_color"] = b.Colors.Light // one look in both schemes, so one colour is right in both
	}
	out, _ := json.MarshalIndent(m, "", "  ")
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

// HeaderItems are what modules add to the shell header, in order, less any named
// in skip (an app's shell that places those itself, with HeaderItem).
func HeaderItems(ctx context.Context, skip ...string) []templ.Component {
	var out []templ.Component
	for _, c := range EnvFrom(ctx).Header {
		if n, ok := c.(named); ok && slices.Contains(skip, n.name) {
			continue
		}
		out = append(out, c)
	}
	return out
}

// HeaderItem is the header item added under name (Named), or nil. The
// batteries name theirs: "tenant" (the switcher) and "account" (who's signed
// in, and signing out).
func HeaderItem(ctx context.Context, name string) templ.Component {
	for _, c := range EnvFrom(ctx).Header {
		if n, ok := c.(named); ok && n.name == name {
			return n
		}
	}
	return nil
}

// Named names a header item (k.AddHeader(50, ui.Named("tenant", c))), so an
// app's shell can put it somewhere of its own.
func Named(name string, c templ.Component) templ.Component { return named{name, c} }

type named struct {
	name string
	templ.Component
}

// pageTitle is a page's <title>: "Settings · Acme", or just the app's name.
func pageTitle(ctx context.Context, title string) string {
	name := BrandFrom(ctx).Name
	if title == "" || title == name {
		return name
	}
	return title + " · " + name
}
