// Command app runs the app. Its modules are listed in internal/app.
package main

import (
	"github.com/aaronl1011/bootstrap-template/internal/app"
	"github.com/aaronl1011/bootstrap-template/internal/platform/kernel"
)

func main() { kernel.Main(app.Modules()...) }
