// Command app is the composition root. Each line is a module. Delete a line (and its
// folder) to remove a feature.
package main

import (
	"github.com/aaronl1011/bootstrap-template/internal/app/example"
	"github.com/aaronl1011/bootstrap-template/internal/app/home"
	"github.com/aaronl1011/bootstrap-template/internal/platform/kernel"
)

func main() {
	kernel.Main(
		home.Module(),
		example.Module(), // reference module: delete freely
	)
}
