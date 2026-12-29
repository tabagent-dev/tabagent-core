package acpdriver

import (
	"context"
	"strings"

	"github.com/tabagent-dev/tabagent-core/core"
	"github.com/tabagent-dev/tabagent-core/internal/driverutil"
	"github.com/tabagent-dev/tabagent-core/internal/transport/acp"
)

type sessionConfigState struct {
	model  string
	effort string
}

func extractConfigOptionValues(options []acp.ConfigOption) (model, effort string) {
	for _, option := range options {
		value := strings.TrimSpace(option.CurrentValue)
		if value == "" {
			continue
		}
		if option.ID == "model" || option.Category == "model" {
			model = value
		}
		if option.ID == "reasoning_effort" || option.Category == "thought_level" {
			effort = value
		}
	}
	return model, effort
}

func (d *Driver) seedSessionConfig(sessionID string, options []acp.ConfigOption) {
	if !d.cfg.ExplicitSessionConfig || sessionID == "" || len(options) == 0 {
		return
	}
	model, effort := extractConfigOptionValues(options)
	if model == "" && effort == "" {
		return
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	current := d.sessionConfig[sessionID]
	if current.model == "" && model != "" {
		current.model = model
	}
	if current.effort == "" && effort != "" {
		current.effort = effort
	}
	d.sessionConfig[sessionID] = current
}

func (d *Driver) applySendSessionConfig(ctx context.Context, client *acp.Client, req core.SendRequest, options map[string]any) error {
	if !d.cfg.ExplicitSessionConfig || client == nil {
		return nil
	}
	targetModel := strings.TrimSpace(optionString(options, "model"))
	targetEffort := strings.TrimSpace(optionString(options, "effort"))
	if targetModel == "" && targetEffort == "" {
		return nil
	}
	d.mu.Lock()
	current := d.sessionConfig[req.SessionID]
	d.mu.Unlock()
	applyModel := targetModel != "" && targetModel != current.model
	applyEffort := targetEffort != "" && targetEffort != current.effort
	if !applyModel && !applyEffort {
		return nil
	}
	if applyModel {
		if _, err := client.SetConfigOption(ctx, req.SessionID, "model", targetModel); err != nil {
			return driverutil.SettingsUpdateError(d.cfg.Name, "Send", err)
		}
	}
	if applyEffort {
		if _, err := client.SetConfigOption(ctx, req.SessionID, "reasoning_effort", targetEffort); err != nil {
			return driverutil.SettingsUpdateError(d.cfg.Name, "Send", err)
		}
	}
	d.mu.Lock()
	updated := d.sessionConfig[req.SessionID]
	if applyModel {
		updated.model = targetModel
	}
	if applyEffort {
		updated.effort = targetEffort
	}
	d.sessionConfig[req.SessionID] = updated
	d.mu.Unlock()
	return nil
}
