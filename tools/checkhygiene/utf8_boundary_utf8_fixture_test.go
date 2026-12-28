package main

import "testing"

// This allowlisted UTF-8 boundary fixture intentionally contains non-Latin
// script samples to exercise the filename-based English-only exemption.

var utf8BoundaryFixtureSamples = []string{
	"boundary sample: 你好",
	"boundary sample: こんにちは",
	"boundary sample: 안녕하세요",
	"boundary sample: Привет",
}

func TestUTF8BoundaryFixtureAllowlist(t *testing.T) {
	if len(utf8BoundaryFixtureSamples) == 0 {
		t.Fatal("fixture samples must not be empty")
	}
	const fixtureName = "tools/checkhygiene/utf8_boundary_utf8_fixture_test.go"
	if len(checkFile(fixtureName, utf8BoundaryFixtureSamples[0])) != 0 {
		t.Fatal("allowlisted UTF-8 fixture should not produce findings")
	}
}
