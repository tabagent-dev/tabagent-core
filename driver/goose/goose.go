// Package goose implements a core.Driver for the Goose ACP runtime.
package goose

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/tabagent-dev/tabagent-core/core"
	"github.com/tabagent-dev/tabagent-core/internal/driverutil/acpdriver"
	"github.com/tabagent-dev/tabagent-core/internal/transport/jsonrpc"
)

const (
	driverName             = "goose"
	methodSessionRename    = "_goose/unstable/session/rename"
	methodSessionArchive   = "_goose/unstable/session/archive"
	methodSessionUnarchive = "_goose/unstable/session/unarchive"
)

// Config configures how the Goose ACP process is launched.
type Config struct {
	Binary         string
	Args           []string
	WorkDir        string
	Env            []string
	GracePeriod    time.Duration
	MaxStderrBytes int
}

// Driver implements core.Driver and the optional ports for Goose.
type Driver struct {
	*acpdriver.Driver
}

// New creates a Goose ACP driver.
func New(cfg Config) *Driver {
	binary := cfg.Binary
	if binary == "" {
		binary = "goose-acp"
	}
	return &Driver{Driver: acpdriver.New(acpdriver.Config{
		Name:           driverName,
		Version:        "0.1.0",
		Binary:         binary,
		Args:           cfg.Args,
		WorkDir:        cfg.WorkDir,
		Env:            cfg.Env,
		GracePeriod:    cfg.GracePeriod,
		MaxStderrBytes: cfg.MaxStderrBytes,
		Features: []core.Feature{
			core.FeatureStreaming,
			core.FeatureReasoningSummary,
			core.FeatureToolEvents,
			core.FeatureApprovals,
			core.FeatureInterrupt,
			core.FeatureSessionCatalog,
			core.FeatureSessionRename,
			core.FeatureSessionArchive,
			core.FeatureHistory,
			core.FeatureModels,
			core.FeatureSettings,
		},
		RuntimePrerequisites: []string{
			"Goose CLI (goose-acp)",
			"Linux glibc >= 2.28 (musl unsupported)",
		},
		ExplicitSessionConfig: true,
		NoPromptOptions:       true,
		EffortConfigID:        "thinking_effort",
		AuthError:             isGooseAuthenticationError,
	})}
}

// RenameSession renames a Goose session through the native ACP extension.
func (d *Driver) RenameSession(ctx context.Context, sessionID, title string) error {
	return d.CallExtension(ctx, "RenameSession", methodSessionRename, map[string]any{
		"sessionId": sessionID,
		"title":     title,
	}, nil)
}

// SetSessionArchived archives or unarchives a Goose session through the native
// ACP extension.
func (d *Driver) SetSessionArchived(ctx context.Context, sessionID string, archived bool) error {
	method := methodSessionArchive
	if !archived {
		method = methodSessionUnarchive
	}
	return d.CallExtension(ctx, "SetSessionArchived", method, map[string]any{
		"sessionId": sessionID,
	}, nil)
}

func isGooseAuthenticationError(err error) bool {
	var rpcErr *jsonrpc.RPCError
	if !errors.As(err, &rpcErr) || rpcErr.Code != -32603 {
		return false
	}
	combined := rpcErr.Message + "\n" + string(rpcErr.Data)
	if !strings.Contains(combined, "Configuration value not found:") {
		return false
	}
	// A missing GOOSE_MODEL reports an incomplete default selection rather than
	// missing provider authentication.
	return !strings.Contains(combined, "Configuration value not found: GOOSE_MODEL")
}
