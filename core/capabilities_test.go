package core

import "testing"

func TestCapabilityDeclarationSupports(t *testing.T) {
	decl := CapabilityDeclaration{
		Driver:               "demo",
		Version:              "1.2.3",
		Features:             []Feature{FeatureStreaming, FeatureHistory},
		RuntimePrerequisites: []string{"node >= 18"},
	}
	if !decl.Supports(FeatureStreaming) {
		t.Fatal("expected streaming support")
	}
	if !decl.Supports(FeatureHistory) {
		t.Fatal("expected history support")
	}
	if decl.Supports(FeatureApprovalAlways) {
		t.Fatal("unexpected approval-always support")
	}
	if decl.Supports(Feature("")) {
		t.Fatal("empty feature should not be supported")
	}
}

func TestCapabilityDeclarationCloneIsDeep(t *testing.T) {
	decl := CapabilityDeclaration{
		Driver:               "demo",
		Version:              "1.0.0",
		Features:             []Feature{FeatureStreaming},
		RuntimePrerequisites: []string{"binary"},
	}
	clone := decl.Clone()
	clone.Features[0] = FeatureInterrupt
	clone.RuntimePrerequisites[0] = "changed"
	if decl.Features[0] != FeatureStreaming {
		t.Fatal("features slice was aliased")
	}
	if decl.RuntimePrerequisites[0] != "binary" {
		t.Fatal("prerequisites slice was aliased")
	}

	nilClone := (CapabilityDeclaration{Driver: "demo"}).Clone()
	if nilClone.Features != nil || nilClone.RuntimePrerequisites != nil {
		t.Fatal("nil slices should remain nil on clone")
	}
}
