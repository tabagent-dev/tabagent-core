// Package port defines optional, domain-neutral capability interfaces that
// drivers may implement in addition to core.Driver.
package port

import (
	"reflect"

	"github.com/tabagent-dev/tabagent-core/core"
)

type capabilityDeclarer interface {
	Declaration() core.CapabilityDeclaration
}

func isNilValue(v any) bool {
	if v == nil {
		return true
	}
	rv := reflect.ValueOf(v)
	switch rv.Kind() {
	case reflect.Chan, reflect.Func, reflect.Interface, reflect.Map, reflect.Pointer, reflect.Slice:
		return rv.IsNil()
	default:
		return false
	}
}

func declarationSupportsAny(v any, features ...core.Feature) bool {
	declarer, ok := v.(capabilityDeclarer)
	if !ok {
		return true
	}
	decl := declarer.Declaration()
	for _, feature := range features {
		if decl.Supports(feature) {
			return true
		}
	}
	return false
}
