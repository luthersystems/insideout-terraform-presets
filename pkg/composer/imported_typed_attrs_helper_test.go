package composer

import (
	"encoding/json"
	"fmt"

	"github.com/luthersystems/insideout-terraform-presets/pkg/composer/imported"
)

// typedAttrs encodes plain attribute values (as JSON decodes them, with a
// RawExpr for an expression) as the typed Attrs wire shape of tfType's
// generated model: each leaf becomes {"literal": v}, {"expr": e} or
// {"null": true}, and objects and lists keep their shape. It panics when
// the payload does not decode or the model has no field for a top-level
// key, so a fixture cannot silently lose a value it means to test.
func typedAttrs(tfType string, plain map[string]any) json.RawMessage {
	raw, err := json.Marshal(wrapTypedValue(plain))
	if err != nil {
		panic(fmt.Sprintf("typedAttrs(%s): marshal: %v", tfType, err))
	}
	decoded, err := importedDesiredAttrs(imported.ImportedResource{
		Identity: imported.ResourceIdentity{Type: tfType},
		Attrs:    raw,
	})
	if err != nil {
		panic(fmt.Sprintf("typedAttrs(%s): decode: %v", tfType, err))
	}
	for k := range plain {
		if _, ok := decoded[k]; !ok {
			panic(fmt.Sprintf("typedAttrs(%s): the typed model has no field %q", tfType, k))
		}
	}
	return raw
}

func wrapTypedValue(v any) any {
	switch x := v.(type) {
	case nil:
		return map[string]any{"null": true}
	case RawExpr:
		return map[string]any{"expr": x.Expr}
	case map[string]any:
		out := make(map[string]any, len(x))
		for k, c := range x {
			out[k] = wrapTypedValue(c)
		}
		return out
	case map[string]string:
		out := make(map[string]any, len(x))
		for k, c := range x {
			out[k] = wrapTypedValue(c)
		}
		return out
	case []any:
		out := make([]any, 0, len(x))
		for _, c := range x {
			out = append(out, wrapTypedValue(c))
		}
		return out
	case []string:
		out := make([]any, 0, len(x))
		for _, c := range x {
			out = append(out, wrapTypedValue(c))
		}
		return out
	default:
		return map[string]any{"literal": x}
	}
}

// setTypedAttr sets one top-level attribute of ir's typed Attrs to the
// plain value v, encoded as typedAttrs encodes it.
func setTypedAttr(ir *imported.ImportedResource, key string, v any) {
	obj := map[string]json.RawMessage{}
	if len(ir.Attrs) > 0 {
		if err := json.Unmarshal(ir.Attrs, &obj); err != nil {
			panic(fmt.Sprintf("setTypedAttr: decode Attrs: %v", err))
		}
	}
	enc, err := json.Marshal(wrapTypedValue(v))
	if err != nil {
		panic(fmt.Sprintf("setTypedAttr: marshal %q: %v", key, err))
	}
	obj[key] = enc
	raw, err := json.Marshal(obj)
	if err != nil {
		panic(err)
	}
	decoded, err := importedDesiredAttrs(imported.ImportedResource{Identity: ir.Identity, Attrs: raw})
	if err != nil {
		panic(fmt.Sprintf("setTypedAttr(%s): decode: %v", ir.Identity.Type, err))
	}
	if _, ok := decoded[key]; !ok {
		panic(fmt.Sprintf("setTypedAttr(%s): the typed model has no field %q", ir.Identity.Type, key))
	}
	ir.Attrs = raw
}
