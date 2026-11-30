package genconfig

import (
	"encoding/json"
	"fmt"
	"io"
	"reflect"
	"sort"
	"strings"

	"github.com/hashicorp/hcl/v2"
	"github.com/hashicorp/hcl/v2/hclsyntax"

	"github.com/luthersystems/insideout-terraform-presets/pkg/composer/imported"
	"github.com/luthersystems/insideout-terraform-presets/pkg/composer/imported/generated"
)

// extractAttributes parses the cleaned generated.tf and returns a copy of
// the input slice with each resource's typed Attrs populated from its
// matching `resource "TYPE" "NAME"` block.
//
// Only a type with a generated typed model gets desired state. A type with
// no model gets none: ImportedResource has no untyped attribute bag since
// luthersystems/insideout-terraform-presets#921 removed Attributes. Every
// discoverable type has a model (registry
// TestEveryDiscoverableTypeHasTypedModel), and reportUntypedAttrs warns
// about a resource that has none.
//
// Resources whose blocks are missing from the HCL are returned with their
// existing Attrs preserved, so an empty/error case never silently blanks
// the manifest.
func extractAttributes(cleaned []byte, resources []imported.ImportedResource) ([]imported.ImportedResource, error) {
	syntaxByAddr, err := syntaxResourceBodies(cleaned)
	if err != nil {
		return nil, err
	}

	out := make([]imported.ImportedResource, len(resources))
	copy(out, resources)
	for i := range out {
		body, ok := syntaxByAddr[out[i].Identity.Address]
		if !ok {
			continue
		}
		tfType := out[i].Identity.Type
		if tfType == "" {
			tfType, _, _ = strings.Cut(out[i].Identity.Address, ".")
		}
		if _, _, modeled := generated.Lookup(tfType); !modeled {
			continue
		}
		typedAttrs, err := decodeTypedAttrs(cleaned, tfType, body)
		if err != nil {
			return nil, fmt.Errorf("resource %q: typed attrs: %w", out[i].Identity.Address, err)
		}
		if len(typedAttrs) > 0 {
			out[i].Attrs = typedAttrs
		}
	}
	return out, nil
}

func syntaxResourceBodies(src []byte) (map[string]*hclsyntax.Body, error) {
	file, diags := hclsyntax.ParseConfig(src, generatedFile, hcl.Pos{Line: 1, Column: 1})
	if diags.HasErrors() {
		return nil, fmt.Errorf("parse cleaned generated.tf for typed attrs: %s", diags.Error())
	}
	body, ok := file.Body.(*hclsyntax.Body)
	if !ok {
		return nil, fmt.Errorf("parse cleaned generated.tf for typed attrs: unexpected body type %T", file.Body)
	}
	out := map[string]*hclsyntax.Body{}
	for _, blk := range body.Blocks {
		if blk.Type != "resource" || len(blk.Labels) != 2 {
			continue
		}
		out[blk.Labels[0]+"."+blk.Labels[1]] = blk.Body
	}
	return out, nil
}

func decodeTypedAttrs(src []byte, tfType string, body *hclsyntax.Body) (json.RawMessage, error) {
	goType, _, ok := generated.Lookup(tfType)
	if !ok {
		return nil, nil
	}
	ptr := reflect.New(goType)
	if err := generated.UnmarshalHCL(src, body, ptr.Interface()); err != nil {
		return nil, err
	}
	raw, err := json.Marshal(ptr.Interface())
	if err != nil {
		return nil, err
	}
	if string(raw) == "{}" {
		return nil, nil
	}
	return raw, nil
}

// reportUntypedAttrs writes a warning line to w for each attribute or block
// in the cleaned generated.tf that the resource's typed model has no field
// for. extractAttributes writes only typed Attrs for a modeled type, so such
// a value is not carried into the manifest; the warning keeps that from
// happening silently (#921). A resource whose type has no model gets one
// warning: extractAttributes keeps none of its values.
func reportUntypedAttrs(w io.Writer, cleaned []byte, resources []imported.ImportedResource) {
	bodies, err := syntaxResourceBodies(cleaned)
	if err != nil {
		return
	}
	for _, r := range resources {
		body, ok := bodies[r.Identity.Address]
		if !ok {
			continue
		}
		tfType := r.Identity.Type
		if tfType == "" {
			tfType, _, _ = strings.Cut(r.Identity.Address, ".")
		}
		goType, _, ok := generated.Lookup(tfType)
		if !ok {
			_, _ = fmt.Fprintf(w, "genconfig: WARN: %s: %s has no typed model; its values in generated.tf are not kept\n", r.Identity.Address, tfType)
			continue
		}
		for _, path := range untypedPaths(goType, body, "") {
			_, _ = fmt.Fprintf(w, "genconfig: WARN: %s: %s is in generated.tf but not in the typed model for %s; the value is not kept\n", r.Identity.Address, path, tfType)
		}
	}
}

// untypedPaths returns the dotted paths of body's attributes and blocks that
// goType has no `tf` field for, walking nested blocks.
func untypedPaths(goType reflect.Type, body *hclsyntax.Body, prefix string) []string {
	for goType.Kind() == reflect.Pointer || goType.Kind() == reflect.Slice {
		goType = goType.Elem()
	}
	if goType.Kind() != reflect.Struct {
		return nil
	}
	fields := map[string]reflect.Type{}
	for i := 0; i < goType.NumField(); i++ {
		fld := goType.Field(i)
		name, _, _ := strings.Cut(fld.Tag.Get("tf"), ",")
		if name != "" {
			fields[name] = fld.Type
		}
	}
	var out []string
	names := make([]string, 0, len(body.Attributes))
	for name := range body.Attributes {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		if _, ok := fields[name]; !ok {
			out = append(out, prefix+name)
		}
	}
	for _, blk := range body.Blocks {
		ft, ok := fields[blk.Type]
		if !ok {
			out = append(out, prefix+blk.Type)
			continue
		}
		out = append(out, untypedPaths(ft, blk.Body, prefix+blk.Type+".")...)
	}
	return out
}
