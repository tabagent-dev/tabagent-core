package port

import (
	"context"
	"errors"
	"testing"

	"github.com/tabagent-dev/tabagent-core/core"
)

type noDeclCatalog struct {
	UnsupportedSessionCatalog
}

type declaredCatalog struct {
	UnsupportedSessionCatalog
	decl core.CapabilityDeclaration
}

func (d declaredCatalog) Declaration() core.CapabilityDeclaration { return d.decl }

type declaredHistory struct {
	UnsupportedHistoryReader
	decl core.CapabilityDeclaration
}

func (d declaredHistory) Declaration() core.CapabilityDeclaration { return d.decl }

type declaredModels struct {
	UnsupportedModelAndSettings
	decl core.CapabilityDeclaration
}

func (d declaredModels) Declaration() core.CapabilityDeclaration { return d.decl }

type declaredOps struct {
	UnsupportedSessionOperations
	decl core.CapabilityDeclaration
}

func (d declaredOps) Declaration() core.CapabilityDeclaration { return d.decl }

type declaredObs struct {
	UnsupportedObservability
	decl core.CapabilityDeclaration
}

func (d declaredObs) Declaration() core.CapabilityDeclaration { return d.decl }

type declaredQuota struct {
	UnsupportedUsageQuota
	decl core.CapabilityDeclaration
}

func (d declaredQuota) Declaration() core.CapabilityDeclaration { return d.decl }

type declaredExtensions struct {
	UnsupportedExtensionHook
	decl core.CapabilityDeclaration
}

func (d declaredExtensions) Declaration() core.CapabilityDeclaration { return d.decl }

type wrappedCatalog struct {
	SessionCatalog
	decl core.CapabilityDeclaration
}

func (w wrappedCatalog) Declaration() core.CapabilityDeclaration { return w.decl }

type wrappedHistory struct {
	HistoryReader
	decl core.CapabilityDeclaration
}

func (w wrappedHistory) Declaration() core.CapabilityDeclaration { return w.decl }

type wrappedModels struct {
	ModelAndSettings
	decl core.CapabilityDeclaration
}

func (w wrappedModels) Declaration() core.CapabilityDeclaration { return w.decl }

type wrappedOps struct {
	SessionOperations
	decl core.CapabilityDeclaration
}

func (w wrappedOps) Declaration() core.CapabilityDeclaration { return w.decl }

type wrappedObs struct {
	Observability
	decl core.CapabilityDeclaration
}

func (w wrappedObs) Declaration() core.CapabilityDeclaration { return w.decl }

type wrappedQuota struct {
	UsageQuota
	decl core.CapabilityDeclaration
}

func (w wrappedQuota) Declaration() core.CapabilityDeclaration { return w.decl }

type wrappedExtensions struct {
	ExtensionHook
	decl core.CapabilityDeclaration
}

func (w wrappedExtensions) Declaration() core.CapabilityDeclaration { return w.decl }

func assertUnsupported(t *testing.T, err error, operation string) {
	t.Helper()
	if err == nil {
		t.Fatalf("%s: expected error", operation)
	}
	if !errors.Is(err, core.ErrUnsupported) {
		t.Fatalf("%s: expected ErrUnsupported, got %v", operation, err)
	}
	if !errors.Is(err, core.KindNativeRejection) {
		t.Fatalf("%s: expected KindNativeRejection, got %v", operation, err)
	}
	var structured *core.Error
	if !errors.As(err, &structured) {
		t.Fatalf("%s: expected *core.Error, got %T", operation, err)
	}
	if structured.Operation != operation {
		t.Fatalf("%s: unexpected operation %q", operation, structured.Operation)
	}
}

func TestSessionCatalogProbe(t *testing.T) {
	ctx := context.Background()
	if _, ok := AsSessionCatalog(nil); ok {
		t.Fatal("nil must not probe as catalog")
	}
	var typedNil *declaredCatalog
	if _, ok := AsSessionCatalog(typedNil); ok {
		t.Fatal("typed nil must not probe as catalog")
	}
	noDecl := noDeclCatalog{UnsupportedSessionCatalog{Driver: "demo"}}
	if catalog, ok := AsSessionCatalog(noDecl); !ok || catalog == nil {
		t.Fatal("implementation without declaration should probe true")
	}
	declared := declaredCatalog{
		UnsupportedSessionCatalog: UnsupportedSessionCatalog{Driver: "demo"},
		decl:                      core.CapabilityDeclaration{Driver: "demo", Features: []core.Feature{core.FeatureSessionCatalog}},
	}
	if _, ok := AsSessionCatalog(declared); !ok {
		t.Fatal("declared catalog should probe true")
	}
	hidden := wrappedCatalog{SessionCatalog: declared, decl: core.CapabilityDeclaration{Driver: "demo"}}
	if _, ok := AsSessionCatalog(hidden); ok {
		t.Fatal("wrapper without declaration feature must not advertise catalog")
	}
	if _, ok := AsSessionCatalog(declaredCatalog{decl: core.CapabilityDeclaration{Features: []core.Feature{core.FeatureInterrupt}}}); ok {
		t.Fatal("unrelated feature must not advertise catalog")
	}
	if _, ok := AsSessionCatalog(struct{}{}); ok {
		t.Fatal("non-implementer must not probe as catalog")
	}

	defaults := UnsupportedSessionCatalog{Driver: "demo"}
	_, err := defaults.ListSessions(ctx, ListSessionsRequest{})
	assertUnsupported(t, err, "ListSessions")
	err = defaults.RenameSession(ctx, "s1", "title")
	assertUnsupported(t, err, "RenameSession")
	err = defaults.SetSessionArchived(ctx, "s1", true)
	assertUnsupported(t, err, "SetSessionArchived")
}

func TestHistoryReaderProbe(t *testing.T) {
	ctx := context.Background()
	if _, ok := AsHistoryReader(nil); ok {
		t.Fatal("nil must not probe as history reader")
	}
	declared := declaredHistory{
		UnsupportedHistoryReader: UnsupportedHistoryReader{Driver: "demo"},
		decl:                     core.CapabilityDeclaration{Driver: "demo", Features: []core.Feature{core.FeatureHistory}},
	}
	if _, ok := AsHistoryReader(declared); !ok {
		t.Fatal("declared history reader should probe true")
	}
	hidden := wrappedHistory{HistoryReader: declared, decl: core.CapabilityDeclaration{Driver: "demo"}}
	if _, ok := AsHistoryReader(hidden); ok {
		t.Fatal("wrapper without feature must not advertise history")
	}
	noDecl := struct{ HistoryReader }{HistoryReader: declared}
	if _, ok := AsHistoryReader(noDecl); !ok {
		t.Fatal("reader without declaration should probe true")
	}

	_, err := (UnsupportedHistoryReader{Driver: "demo"}).ReadHistory(ctx, HistoryRequest{})
	assertUnsupported(t, err, "ReadHistory")
}

func TestModelAndSettingsProbe(t *testing.T) {
	ctx := context.Background()
	if _, ok := AsModelAndSettings(nil); ok {
		t.Fatal("nil must not probe as model/settings")
	}
	for _, feature := range []core.Feature{core.FeatureModels, core.FeatureSkills, core.FeatureSettings} {
		declared := declaredModels{
			UnsupportedModelAndSettings: UnsupportedModelAndSettings{Driver: "demo"},
			decl:                        core.CapabilityDeclaration{Driver: "demo", Features: []core.Feature{feature}},
		}
		if _, ok := AsModelAndSettings(declared); !ok {
			t.Fatalf("declared feature %s should probe true", feature)
		}
	}
	declared := declaredModels{
		UnsupportedModelAndSettings: UnsupportedModelAndSettings{Driver: "demo"},
		decl:                        core.CapabilityDeclaration{Driver: "demo", Features: []core.Feature{core.FeatureModels}},
	}
	hidden := wrappedModels{ModelAndSettings: declared, decl: core.CapabilityDeclaration{Driver: "demo"}}
	if _, ok := AsModelAndSettings(hidden); ok {
		t.Fatal("wrapper without feature must not advertise model/settings")
	}
	noDecl := struct{ ModelAndSettings }{ModelAndSettings: declared}
	if _, ok := AsModelAndSettings(noDecl); !ok {
		t.Fatal("port without declaration should probe true")
	}

	defaults := UnsupportedModelAndSettings{Driver: "demo"}
	_, err := defaults.ListModels(ctx)
	assertUnsupported(t, err, "ListModels")
	_, err = defaults.ListSkills(ctx)
	assertUnsupported(t, err, "ListSkills")
	_, err = defaults.ReadSettings(ctx, SettingsScopeGlobal)
	assertUnsupported(t, err, "ReadSettings")
	_, err = defaults.UpdateSettings(ctx, SettingsScopeGlobal, nil)
	assertUnsupported(t, err, "UpdateSettings")
}

func TestSessionOperationsProbe(t *testing.T) {
	ctx := context.Background()
	if _, ok := AsSessionOperations(nil); ok {
		t.Fatal("nil must not probe as session operations")
	}
	for _, feature := range []core.Feature{core.FeatureRecall, core.FeatureFork, core.FeatureCompact} {
		declared := declaredOps{
			UnsupportedSessionOperations: UnsupportedSessionOperations{Driver: "demo"},
			decl:                         core.CapabilityDeclaration{Driver: "demo", Features: []core.Feature{feature}},
		}
		if _, ok := AsSessionOperations(declared); !ok {
			t.Fatalf("declared feature %s should probe true", feature)
		}
	}
	declared := declaredOps{
		UnsupportedSessionOperations: UnsupportedSessionOperations{Driver: "demo"},
		decl:                         core.CapabilityDeclaration{Driver: "demo", Features: []core.Feature{core.FeatureFork}},
	}
	hidden := wrappedOps{SessionOperations: declared, decl: core.CapabilityDeclaration{Driver: "demo"}}
	if _, ok := AsSessionOperations(hidden); ok {
		t.Fatal("wrapper without feature must not advertise session operations")
	}
	noDecl := struct{ SessionOperations }{SessionOperations: declared}
	if _, ok := AsSessionOperations(noDecl); !ok {
		t.Fatal("port without declaration should probe true")
	}

	defaults := UnsupportedSessionOperations{Driver: "demo"}
	_, err := defaults.RecallAndSend(ctx, RecallAndSendRequest{})
	assertUnsupported(t, err, "RecallAndSend")
	_, err = defaults.ForkSession(ctx, ForkSessionRequest{})
	assertUnsupported(t, err, "ForkSession")
	_, err = defaults.CompactSession(ctx, CompactSessionRequest{})
	assertUnsupported(t, err, "CompactSession")
}

func TestObservabilityProbe(t *testing.T) {
	ctx := context.Background()
	if _, ok := AsObservability(nil); ok {
		t.Fatal("nil must not probe as observability")
	}
	for _, feature := range []core.Feature{core.FeatureSubagents, core.FeatureBackgroundTasks} {
		declared := declaredObs{
			UnsupportedObservability: UnsupportedObservability{Driver: "demo"},
			decl:                     core.CapabilityDeclaration{Driver: "demo", Features: []core.Feature{feature}},
		}
		if _, ok := AsObservability(declared); !ok {
			t.Fatalf("declared feature %s should probe true", feature)
		}
	}
	declared := declaredObs{
		UnsupportedObservability: UnsupportedObservability{Driver: "demo"},
		decl:                     core.CapabilityDeclaration{Driver: "demo", Features: []core.Feature{core.FeatureSubagents}},
	}
	hidden := wrappedObs{Observability: declared, decl: core.CapabilityDeclaration{Driver: "demo"}}
	if _, ok := AsObservability(hidden); ok {
		t.Fatal("wrapper without feature must not advertise observability")
	}
	noDecl := struct{ Observability }{Observability: declared}
	if _, ok := AsObservability(noDecl); !ok {
		t.Fatal("port without declaration should probe true")
	}

	defaults := UnsupportedObservability{Driver: "demo"}
	_, err := defaults.ListSubagents(ctx, "s1")
	assertUnsupported(t, err, "ListSubagents")
	_, err = defaults.ReadSubagentHistory(ctx, SubagentHistoryRequest{})
	assertUnsupported(t, err, "ReadSubagentHistory")
	_, err = defaults.ListBackgroundTasks(ctx, "s1")
	assertUnsupported(t, err, "ListBackgroundTasks")
	err = defaults.StopBackgroundTask(ctx, "s1", "t1")
	assertUnsupported(t, err, "StopBackgroundTask")
}

func TestUsageQuotaProbe(t *testing.T) {
	ctx := context.Background()
	if _, ok := AsUsageQuota(nil); ok {
		t.Fatal("nil must not probe as usage quota")
	}
	declared := declaredQuota{
		UnsupportedUsageQuota: UnsupportedUsageQuota{Driver: "demo"},
		decl:                  core.CapabilityDeclaration{Driver: "demo", Features: []core.Feature{core.FeatureUsageQuota}},
	}
	if _, ok := AsUsageQuota(declared); !ok {
		t.Fatal("declared usage quota should probe true")
	}
	hidden := wrappedQuota{UsageQuota: declared, decl: core.CapabilityDeclaration{Driver: "demo"}}
	if _, ok := AsUsageQuota(hidden); ok {
		t.Fatal("wrapper without feature must not advertise usage quota")
	}
	noDecl := struct{ UsageQuota }{UsageQuota: declared}
	if _, ok := AsUsageQuota(noDecl); !ok {
		t.Fatal("port without declaration should probe true")
	}

	_, err := (UnsupportedUsageQuota{Driver: "demo"}).ReadUsageQuota(ctx)
	assertUnsupported(t, err, "ReadUsageQuota")
}

func TestExtensionHookProbe(t *testing.T) {
	ctx := context.Background()
	if _, ok := AsExtensionHook(nil); ok {
		t.Fatal("nil must not probe as extension hook")
	}
	declared := declaredExtensions{
		UnsupportedExtensionHook: UnsupportedExtensionHook{Driver: "demo"},
		decl:                     core.CapabilityDeclaration{Driver: "demo", Features: []core.Feature{core.FeatureExtensions}},
	}
	if _, ok := AsExtensionHook(declared); !ok {
		t.Fatal("declared extension hook should probe true")
	}
	hidden := wrappedExtensions{ExtensionHook: declared, decl: core.CapabilityDeclaration{Driver: "demo"}}
	if _, ok := AsExtensionHook(hidden); ok {
		t.Fatal("wrapper without feature must not advertise extension hook")
	}
	noDecl := struct{ ExtensionHook }{ExtensionHook: declared}
	if _, ok := AsExtensionHook(noDecl); !ok {
		t.Fatal("port without declaration should probe true")
	}

	defaults := UnsupportedExtensionHook{Driver: "demo"}
	_, err := defaults.ListExtensions(ctx)
	assertUnsupported(t, err, "ListExtensions")
	_, err = defaults.OperateExtension(ctx, ExtensionOperation{})
	assertUnsupported(t, err, "OperateExtension")
}
