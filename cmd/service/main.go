package main

import (
	"os"

	"github.com/standards-lab/go-core/process"

	"github.com/JaimeStill/spike-spicedb/internal/service"
	"github.com/JaimeStill/spike-spicedb/internal/settings"
)

func main() {
	os.Exit(run())
}

func run() int {
	ctx, stop := process.SignalContext()
	defer stop()
	cfg, err := settings.LoadService("serve")
	if err != nil {
		return process.Fail(os.Stderr, "service: load the configuration", err)
	}
	return service.New(&cfg, os.Stdout).Run(ctx, os.Stderr)
}
