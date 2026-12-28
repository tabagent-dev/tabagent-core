package port

import (
	"context"

	"github.com/tabagent-dev/tabagent-core/core"
)

// ModelInfo describes a model exposed by a driver runtime.
type ModelInfo struct {
	ID            string
	Name          string
	Provider      string
	Description   string
	Default       bool
	Reasoning     bool
	ContextWindow int
	Metadata      map[string]string
}

// SkillInfo describes an available skill or reusable instruction set.
type SkillInfo struct {
	ID          string
	Name        string
	Description string
	Source      string
	Enabled     bool
}

// SettingsScope identifies the configuration layer being read or updated.
type SettingsScope string

const (
	SettingsScopeGlobal  SettingsScope = "global"
	SettingsScopeProject SettingsScope = "project"
	SettingsScopeSession SettingsScope = "session"
)

// Settings is a snapshot of runtime configuration values.
type Settings struct {
	Scope  SettingsScope
	Values map[string]any
}

// ModelAndSettings exposes model/skill catalogs and runtime settings.
type ModelAndSettings interface {
	ListModels(ctx context.Context) ([]ModelInfo, error)
	ListSkills(ctx context.Context) ([]SkillInfo, error)
	ReadSettings(ctx context.Context, scope SettingsScope) (Settings, error)
	UpdateSettings(ctx context.Context, scope SettingsScope, values map[string]any) (Settings, error)
}

// UnsupportedModelAndSettings provides explicit ErrUnsupported defaults.
type UnsupportedModelAndSettings struct {
	Driver string
}

func (u UnsupportedModelAndSettings) ListModels(ctx context.Context) ([]ModelInfo, error) {
	return nil, core.Unsupported(u.Driver, "ListModels")
}

func (u UnsupportedModelAndSettings) ListSkills(ctx context.Context) ([]SkillInfo, error) {
	return nil, core.Unsupported(u.Driver, "ListSkills")
}

func (u UnsupportedModelAndSettings) ReadSettings(ctx context.Context, scope SettingsScope) (Settings, error) {
	return Settings{}, core.Unsupported(u.Driver, "ReadSettings")
}

func (u UnsupportedModelAndSettings) UpdateSettings(ctx context.Context, scope SettingsScope, values map[string]any) (Settings, error) {
	return Settings{}, core.Unsupported(u.Driver, "UpdateSettings")
}

// AsModelAndSettings probes for the model/settings port with declaration
// checks.
func AsModelAndSettings(v any) (ModelAndSettings, bool) {
	if isNilValue(v) {
		return nil, false
	}
	port, ok := v.(ModelAndSettings)
	if !ok {
		return nil, false
	}
	if !declarationSupportsAny(v, core.FeatureModels, core.FeatureSkills, core.FeatureSettings) {
		return nil, false
	}
	return port, true
}
