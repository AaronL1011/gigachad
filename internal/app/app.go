// Package app is the composition root: the list of modules this app is made of.
// cmd/app runs it, and end-to-end tests boot the same list.
//
// Each line is a module. To remove a battery or feature, delete its line and its
// folder. Order matters only where a module builds on a port another one sets.
package app

import (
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
)

// Modules returns the app's modules.
func Modules() []kernel.Module {
	return []kernel.Module{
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
		example.Module(), // reference module: delete freely
		// make new adds modules here.
	}
}
