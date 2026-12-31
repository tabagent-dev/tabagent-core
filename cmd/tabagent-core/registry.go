package main

import (
	"fmt"

	"github.com/tabagent-dev/tabagent-core/core"
	"github.com/tabagent-dev/tabagent-core/driver/antigravity"
	"github.com/tabagent-dev/tabagent-core/driver/claude"
	"github.com/tabagent-dev/tabagent-core/driver/codex"
	"github.com/tabagent-dev/tabagent-core/driver/cursor"
	"github.com/tabagent-dev/tabagent-core/driver/goose"
	"github.com/tabagent-dev/tabagent-core/driver/grok"
	"github.com/tabagent-dev/tabagent-core/driver/kimi"
	"github.com/tabagent-dev/tabagent-core/driver/mimo"
	"github.com/tabagent-dev/tabagent-core/driver/minimax"
	"github.com/tabagent-dev/tabagent-core/driver/opencode"
	"github.com/tabagent-dev/tabagent-core/driver/pi"
	"github.com/tabagent-dev/tabagent-core/driver/qwen"
)

type commonOptions struct {
	Binary  string
	BaseURL string
	WorkDir string
	SDKPath string
}

type driverDefinition struct {
	Name      string
	Transport string
	New       func(commonOptions) core.Driver
}

func registeredDrivers() []driverDefinition {
	return []driverDefinition{
		{
			Name:      "codex",
			Transport: "JSON-RPC (app-server)",
			New: func(opts commonOptions) core.Driver {
				return codex.New(codex.Config{Binary: opts.Binary, WorkDir: opts.WorkDir})
			},
		},
		{
			Name:      "opencode",
			Transport: "HTTP REST + SSE (serve)",
			New: func(opts commonOptions) core.Driver {
				return opencode.New(opencode.Config{Binary: opts.Binary, BaseURL: opts.BaseURL, WorkDir: opts.WorkDir})
			},
		},
		{
			Name:      "grok",
			Transport: "ACP (stdio)",
			New: func(opts commonOptions) core.Driver {
				return grok.New(grok.Config{Binary: opts.Binary, WorkDir: opts.WorkDir})
			},
		},
		{
			Name:      "cursor",
			Transport: "ACP (stdio)",
			New: func(opts commonOptions) core.Driver {
				return cursor.New(cursor.Config{Binary: opts.Binary, WorkDir: opts.WorkDir})
			},
		},
		{
			Name:      "antigravity",
			Transport: "ACP + headless CLI",
			New: func(opts commonOptions) core.Driver {
				return antigravity.New(antigravity.Config{Binary: opts.Binary, WorkDir: opts.WorkDir})
			},
		},
		{
			Name:      "pi",
			Transport: "NDJSON RPC (stdio)",
			New: func(opts commonOptions) core.Driver {
				return pi.New(pi.Config{Binary: opts.Binary, WorkDir: opts.WorkDir})
			},
		},
		{
			Name:      "claude",
			Transport: "Node.js SDK bridge",
			New: func(opts commonOptions) core.Driver {
				return claude.New(claude.Config{
					SDKPath:   opts.SDKPath,
					CLIBinary: opts.Binary,
					WorkDir:   opts.WorkDir,
				})
			},
		},
		{
			Name:      "qwen",
			Transport: "ACP (stdio)",
			New: func(opts commonOptions) core.Driver {
				return qwen.New(qwen.Config{Binary: opts.Binary, WorkDir: opts.WorkDir})
			},
		},
		{
			Name:      "kimi",
			Transport: "ACP (stdio)",
			New: func(opts commonOptions) core.Driver {
				return kimi.New(kimi.Config{Binary: opts.Binary, WorkDir: opts.WorkDir})
			},
		},
		{
			Name:      "minimax",
			Transport: "ACP (stdio)",
			New: func(opts commonOptions) core.Driver {
				return minimax.New(minimax.Config{Binary: opts.Binary, WorkDir: opts.WorkDir})
			},
		},
		{
			Name:      "goose",
			Transport: "ACP (stdio)",
			New: func(opts commonOptions) core.Driver {
				return goose.New(goose.Config{Binary: opts.Binary, WorkDir: opts.WorkDir})
			},
		},
		{
			Name:      "mimo",
			Transport: "ACP (stdio)",
			New: func(opts commonOptions) core.Driver {
				return mimo.New(mimo.Config{Binary: opts.Binary, WorkDir: opts.WorkDir})
			},
		},
	}
}

func findDriver(name string) (driverDefinition, bool) {
	for _, def := range registeredDrivers() {
		if def.Name == name {
			return def, true
		}
	}
	return driverDefinition{}, false
}

func newDriver(cf commonFlags) (core.Driver, error) {
	if cf.driver == "" {
		return nil, fmt.Errorf("--driver is required")
	}
	def, ok := findDriver(cf.driver)
	if !ok {
		return nil, fmt.Errorf("unknown driver %q", cf.driver)
	}
	return def.New(commonOptions{
		Binary:  cf.binary,
		BaseURL: cf.baseURL,
		WorkDir: cf.workdir,
		SDKPath: cf.sdkPath,
	}), nil
}
