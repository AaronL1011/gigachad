// Package app is the composition root: the list of modules this app is made of.
// cmd/app runs it, and end-to-end tests boot the same list.
//
// Each line is a module. To remove a battery or feature, delete its line and its
// folder. Order doesn't matter for ports (they're read when used); it orders what
// modules add in turn, such as middleware.
package app

import (
	"embed"

	"github.com/aaronl1011/bootstrap-template/internal/app/example"
	"github.com/aaronl1011/bootstrap-template/internal/app/home"
	"github.com/aaronl1011/bootstrap-template/internal/modules/agent"
	"github.com/aaronl1011/bootstrap-template/internal/modules/auth"
	"github.com/aaronl1011/bootstrap-template/internal/modules/email"
	"github.com/aaronl1011/bootstrap-template/internal/modules/ratelimit"
	"github.com/aaronl1011/bootstrap-template/internal/modules/telemetry"
	"github.com/aaronl1011/bootstrap-template/internal/modules/tenancy"
	"github.com/aaronl1011/bootstrap-template/internal/modules/uploads"
	"github.com/aaronl1011/bootstrap-template/internal/platform/kernel"
	"github.com/aaronl1011/bootstrap-template/internal/ui"
)

// overrides/<locale>.json rewords platform messages for this app, by full key
// ("tenancy.workspaces": "Teams"); see kernel.Messages.
//
//go:embed overrides/*.json
var overrides embed.FS

// Modules returns the app's modules.
func Modules() []kernel.Module {
	return []kernel.Module{
		// The app's look: its name and colours, its wording, and (kernel.Shell) its
		// page frame. Its styles are web/theme/. See docs/guides/new-app.md.
		kernel.Brand(ui.DefaultBrand),
		kernel.Messages(overrides, "overrides"),

		// Batteries.
		telemetry.Module(), // OpenTelemetry traces and metrics; /_dev/traces in development
		email.Module(),     // Mailer: SMTP, or the dev mailbox at /_dev/mail
		ratelimit.Module(), // Limiter: per-IP and per-action limits
		auth.Module(),      // Identify: passkeys and magic links
		tenancy.Module(),   // Scope: workspaces, roles and invites
		uploads.Module(),   // Files: uploads in actions, stored in NATS, a directory or S3
		agent.Module(),     // an assistant on any model, and MCP for your own agents

		// Features.
		home.Module(),
		example.Module(), // reference module: remove this line freely (tests keep it as their fixture)
		// make new adds modules here.
	}
}
