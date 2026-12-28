package port

import (
	"context"

	"github.com/tabagent-dev/tabagent-core/core"
)

// ExtensionInfo describes an installed extension or MCP server.
type ExtensionInfo struct {
	ID          string
	Name        string
	Version     string
	Kind        string
	Description string
	Enabled     bool
	Metadata    map[string]string
}

// ExtensionOperation requests a generic extension action.
type ExtensionOperation struct {
	ExtensionID string
	Action      string
	Parameters  map[string]any
}

// ExtensionHook exposes extension discovery and generic operations.
type ExtensionHook interface {
	ListExtensions(ctx context.Context) ([]ExtensionInfo, error)
	OperateExtension(ctx context.Context, op ExtensionOperation) (map[string]any, error)
}

// UnsupportedExtensionHook provides explicit ErrUnsupported defaults.
type UnsupportedExtensionHook struct {
	Driver string
}

func (u UnsupportedExtensionHook) ListExtensions(ctx context.Context) ([]ExtensionInfo, error) {
	return nil, core.Unsupported(u.Driver, "ListExtensions")
}

func (u UnsupportedExtensionHook) OperateExtension(ctx context.Context, op ExtensionOperation) (map[string]any, error) {
	return nil, core.Unsupported(u.Driver, "OperateExtension")
}

// AsExtensionHook probes for extension hooks with declaration checks.
func AsExtensionHook(v any) (ExtensionHook, bool) {
	if isNilValue(v) {
		return nil, false
	}
	hook, ok := v.(ExtensionHook)
	if !ok {
		return nil, false
	}
	if !declarationSupportsAny(v, core.FeatureExtensions) {
		return nil, false
	}
	return hook, true
}
