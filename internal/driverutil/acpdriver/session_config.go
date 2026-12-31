package acpdriver

import (
	"context"
	"strings"

	"github.com/tabagent-dev/tabagent-core/core"
	"github.com/tabagent-dev/tabagent-core/internal/transport/acp"
)

type sessionConfigState struct {
	model          string
	effort         string
	needsModelSync bool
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
		if option.ID == "reasoning_effort" || option.ID == "thinking_effort" || option.Category == "thought_level" || option.Category == "reasoning" {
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
	applyModel := targetModel != "" && (targetModel != current.model || current.needsModelSync)
	applyEffort := targetEffort != "" && targetEffort != current.effort
	if !applyModel && !applyEffort {
		return nil
	}
	if err := d.applyConfigSelection(ctx, client, req.SessionID, targetModel, targetEffort, applyModel, applyEffort); err != nil {
		return err
	}
	d.recordSessionConfig(req.SessionID, targetModel, targetEffort, applyModel, applyEffort)
	return nil
}

func (d *Driver) applyConfigSelection(ctx context.Context, client *acp.Client, sessionID, targetModel, targetEffort string, applyModel, applyEffort bool) error {
	if applyModel {
		if err := d.applyModelChange(ctx, client, sessionID, targetModel); err != nil {
			return err
		}
	}
	if !applyEffort {
		return nil
	}
	if _, err := client.SetConfigOption(ctx, sessionID, d.effortConfigID(), targetEffort); err != nil {
		return d.settingsUpdateError("Send", err)
	}
	return nil
}

func (d *Driver) recordSessionConfig(sessionID, targetModel, targetEffort string, applyModel, applyEffort bool) {
	d.mu.Lock()
	defer d.mu.Unlock()
	updated := d.sessionConfig[sessionID]
	if applyModel {
		updated.model = targetModel
		updated.needsModelSync = false
	}
	if applyEffort {
		updated.effort = targetEffort
	}
	d.sessionConfig[sessionID] = updated
}

func (d *Driver) applyModelChange(ctx context.Context, client *acp.Client, sessionID, model string) error {
	if d.cfg.UseSetModel {
		if err := client.SetModel(ctx, sessionID, model); err != nil {
			return d.settingsUpdateError("Send", err)
		}
		return nil
	}
	if _, err := client.SetConfigOption(ctx, sessionID, "model", model); err != nil {
		return d.settingsUpdateError("Send", err)
	}
	return nil
}

// markModelSync requests one explicit model synchronization before the next
// prompt for sessionID when the runtime uses session/set_model.
func (d *Driver) markModelSync(sessionID string) {
	if !d.cfg.UseSetModel || sessionID == "" {
		return
	}
	d.mu.Lock()
	state := d.sessionConfig[sessionID]
	state.needsModelSync = true
	d.sessionConfig[sessionID] = state
	d.mu.Unlock()
}

func (d *Driver) effortConfigID() string {
	if strings.TrimSpace(d.cfg.EffortConfigID) != "" {
		return strings.TrimSpace(d.cfg.EffortConfigID)
	}
	return "reasoning_effort"
}
