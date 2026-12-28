package core

import "slices"

// Feature identifies a mandatory or optional SDK capability.
type Feature string

const (
	FeatureStreaming        Feature = "streaming"
	FeatureReasoningSummary Feature = "reasoning_summary"
	FeatureToolEvents       Feature = "tool_events"
	FeatureApprovals        Feature = "approvals"
	FeatureApprovalAlways   Feature = "approval_always"
	FeatureQuestions        Feature = "questions"
	FeatureInterrupt        Feature = "interrupt"
	FeatureSessionCatalog   Feature = "session_catalog"
	FeatureSessionRename    Feature = "session_rename"
	FeatureSessionArchive   Feature = "session_archive"
	FeatureHistory          Feature = "history"
	FeatureModels           Feature = "models"
	FeatureSkills           Feature = "skills"
	FeatureSettings         Feature = "settings"
	FeatureRecall           Feature = "recall"
	FeatureFork             Feature = "fork"
	FeatureCompact          Feature = "compact"
	FeatureSubagents        Feature = "subagents"
	FeatureBackgroundTasks  Feature = "background_tasks"
	FeatureUsageQuota       Feature = "usage_quota"
	FeatureExtensions       Feature = "extensions"
)

// CapabilityDeclaration truthfully reports what a driver implements.
type CapabilityDeclaration struct {
	Driver               string
	Version              string
	Features             []Feature
	RuntimePrerequisites []string
}

// Supports reports whether feature is declared by the driver.
func (d CapabilityDeclaration) Supports(feature Feature) bool {
	return slices.Contains(d.Features, feature)
}

// Clone returns a deep copy of the declaration.
func (d CapabilityDeclaration) Clone() CapabilityDeclaration {
	clone := CapabilityDeclaration{
		Driver:  d.Driver,
		Version: d.Version,
	}
	if d.Features != nil {
		clone.Features = append(make([]Feature, 0, len(d.Features)), d.Features...)
	}
	if d.RuntimePrerequisites != nil {
		clone.RuntimePrerequisites = append(make([]string, 0, len(d.RuntimePrerequisites)), d.RuntimePrerequisites...)
	}
	return clone
}
