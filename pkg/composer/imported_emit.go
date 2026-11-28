package composer

import (
	"bytes"
	"encoding/json"
	"fmt"
	"reflect"
	"sort"
	"strings"
	"time"

	"github.com/hashicorp/hcl/v2"
	"github.com/hashicorp/hcl/v2/hclwrite"
	"github.com/zclconf/go-cty/cty"

	"github.com/luthersystems/insideout-terraform-presets/pkg/composer/imported"
	"github.com/luthersystems/insideout-terraform-presets/pkg/composer/imported/generated"
	"github.com/luthersystems/insideout-terraform-presets/pkg/composer/imported/importid"
)

// EmitImportedOpts bundles the provenance inputs threaded into EmitImportedTF
// (issue #153). Zero-valued opts disables provenance injection entirely; the
// composer surfaces this via imported_resource_provenance_skipped_no_project_id
// from ValidateProvenanceConflicts so callers know they're running in
// pre-#153 mode.
type EmitImportedOpts struct {
	ImportProjectID string
	ImportSessionID string
	ImportedAt      time.Time
}

// shouldInject reports whether the opts carry enough state for the injector
// to produce a merge() wrapper. Empty ProjectID disables; everything else
// (including a zero ImportedAt) is treated as "go" — the injector will use
// time.Time zero, which the caller can replace with time.Now() before
// passing.
func (o EmitImportedOpts) shouldInject() bool {
	return strings.TrimSpace(o.ImportProjectID) != ""
}

// emitMode classifies how a single ImportedResource is rendered.
type emitMode int

const (
	emitModeSkip           emitMode = iota // not rendered (External tiers, Missing without remediation)
	emitModeResourceImport                 // resource block + import block (Flat / Conformant / Missing+Reclaim)
	emitModeResourceOnly                   // resource block, no import (Missing+Recreate)
	emitModeRemovedBlock                   // `removed { from = ... lifecycle { destroy = false } }` only
)

// ProvidersUsedKey* are the keys EmitImportedTF flips in the
// providersUsed map to signal which alias blocks generateProvidersTF
// must emit. AWS and GCP map 1:1 to Identity.Cloud; GCPBeta is a
// synthetic key set when at least one emitted resource carries
// `provider = google-beta.imported` (the API Gateway family). Keep
// these constants as the single source of truth for the EmitImportedTF
// ↔ generateProvidersTF wire format — both sides reference them by
// name so a rename ripples through the type checker rather than
// silently failing.
const (
	ProvidersUsedKeyAWS     = "aws"
	ProvidersUsedKeyGCP     = "gcp"
	ProvidersUsedKeyGCPBeta = "gcp-beta"
)

// EmitImportedTF emits the contents of /imported.tf for the supplied imported
// resources, restricted to those that match the compose cloud. The returned
// providersUsed map signals which imported provider aliases the caller must
// declare in providers.tf. Keys are:
//
//   - ProvidersUsedKeyAWS ("aws"): emit `aws.imported` alias
//   - ProvidersUsedKeyGCP ("gcp"): emit `google.imported` alias
//   - ProvidersUsedKeyGCPBeta ("gcp-beta"): emit `google-beta.imported`
//     alias (set when at least one rendered resource carries
//     `provider = google-beta.imported`, i.e. its typed registry
//     entry recorded GoogleBetaProviderSource)
//
// generateProvidersTF in compose.go consumes the same constants — both
// sides reference the package-level names so a rename ripples through
// the type checker.
//
// Resources whose tier is not emit-eligible are silently skipped — the
// validator (ValidateImportedResources) is responsible for reporting blocking
// issues separately. EmitImportedTF returns nil bytes when no resource
// emits.
//
// opts threads provenance state into the per-resource body via
// injectProvenance (issue #153). When opts.ImportProjectID is empty
// provenance is disabled and bodies emit unchanged for backwards
// compatibility. EmitImportedTF mutates ir.WeakLocked in irs to record the
// provenance decision per resource — callers that need the original slice
// untouched should pass a copy.
//
// EmitImportedTF is a thin backwards-compatible wrapper over
// EmitImportedTFWithIssues that discards the surfaced issues. Direct callers
// (e.g. ui-core's proxy) that want the fail-open signal — a resource that
// fails body emission or provenance injection and would otherwise vanish
// silently from the archive — should call EmitImportedTFWithIssues instead.
func EmitImportedTF(cloud string, irs []imported.ImportedResource, opts EmitImportedOpts) (out []byte, providersUsed map[string]bool) {
	out, providersUsed, _ = EmitImportedTFWithIssues(cloud, irs, opts)
	return out, providersUsed
}

// CodeImportedResourceEmitFailed is raised by EmitImportedTFWithIssues when an
// emit-eligible imported resource fails to render — either its typed Attrs fail
// to marshal into an HCL body (emitImportedResourceBody) or provenance
// injection fails (injectProvenance). Historically both failures hit a bare
// `continue` in the per-resource loop, so the resource silently vanished from
// /imported.tf with NO signal: the subsequent `terraform apply` landed nothing
// for it and no validator caught the gap. This is the "apply silently lands
// nothing" fail-open family (reliable #1922).
//
// The compose-time pre-validators only partially cover this: ValidateImportedResources
// catches Attrs DECODE failures (imported_resource_decode_failed), but emit-time
// marshal errors and provenance-injection errors fall through, and direct callers
// of EmitImportedTF get no validation at all.
//
// Surfacing the failure as a structured issue makes the disposition the
// downstream caller's severity policy, not a silent drop. reliable treats
// unknown issue codes as fatal, so this code fails closed there (the desired
// behaviour) — an emit failure aborts the compose instead of shipping an archive
// that is missing a resource the operator asked to import.
const CodeImportedResourceEmitFailed = "imported_resource_emit_failed"

// EmitImportedTFWithIssues is EmitImportedTF plus a slice of ValidationIssues
// describing resources that failed to emit. See EmitImportedTF for the base
// contract and CodeImportedResourceEmitFailed for the fail-open history the
// issues close.
func EmitImportedTFWithIssues(cloud string, irs []imported.ImportedResource, opts EmitImportedOpts) (out []byte, providersUsed map[string]bool, issues []ValidationIssue) {
	if len(irs) == 0 {
		return nil, nil, nil
	}
	wantCloud := strings.ToLower(strings.TrimSpace(cloud))
	providersUsed = map[string]bool{}

	type entry struct {
		address  string
		resource []byte // resource "..." "..." { ... } including provider attr
		imported []byte // import { to = ...; id = "..." } block
		removed  []byte // removed { from = ...; lifecycle { destroy = false } }
	}

	// Compute the distinct AWS region set once. len > 1 ⇒ multi-region:
	// providerAliasForResource routes each AWS resource through a
	// region-suffixed `aws.imported_<region>` alias. Single-region keeps
	// the plain `aws.imported` alias (byte-identical to prior output).
	awsRegions := ImportedAWSRegions(irs)

	// Dedup by Terraform address. Two IRs that share an Address are the
	// same logical resource — GenerateAddress's `_<8hex>` collision suffix
	// is a slice of identityHash (Cloud|AccountID|ProjectID|Region|Location|
	// Type|ImportID|ProviderIdentity), so an identical suffixed address
	// implies an identical identity tuple. Emitting both would write two
	// `import { to = <addr> }` blocks (and two `resource` blocks) for one
	// address, which Terraform rejects with
	//   Error: Duplicate import configuration for "<addr>"
	// — the prod reverse-import failure in sess_v2_Jok8JjJhzJER, where the
	// same aws_iam_role_policy_attachment (AdministratorAccess on
	// platform-test-admin) reached the emitter twice after the
	// closure/genconfig/depchase pipeline (whose resourceKey-based dedup
	// keys on identity, not address). This is the final HCL gate, so it is
	// the right place to guarantee the invariant regardless of upstream
	// duplication. First occurrence wins (entries are address-sorted below,
	// so the choice is deterministic).
	seenAddr := make(map[string]struct{}, len(irs))
	var entries []entry
	for i := range irs {
		ir := &irs[i]
		got := strings.ToLower(strings.TrimSpace(ir.Identity.Cloud))
		if got != "aws" && got != "gcp" {
			continue
		}
		if wantCloud != "" && got != wantCloud {
			continue
		}
		mode := classifyEmitMode(*ir)
		if mode == emitModeSkip {
			continue
		}
		addr := strings.TrimSpace(ir.Identity.Address)
		if addr == "" {
			continue
		}
		if _, dup := seenAddr[addr]; dup {
			continue
		}
		seenAddr[addr] = struct{}{}

		e := entry{address: addr}
		switch mode {
		case emitModeResourceImport, emitModeResourceOnly:
			resource, alias, err := renderImportedResourceBlock(ir, got, awsRegions, opts)
			if err != nil {
				issues = append(issues, ValidationIssue{
					Field:  "imported." + addr,
					Value:  ir.Identity.Type,
					Code:   CodeImportedResourceEmitFailed,
					Reason: err.Error(),
				})
				continue
			}
			e.resource = resource
			if mode == emitModeResourceImport {
				e.imported = renderImportBlock(addr, importid.ForResource(*ir))
			}
			providersUsed[got] = true
			if alias == "google-beta.imported" {
				// Signal the providers.tf generator to emit the google-beta
				// alias by recording the synthetic ProvidersUsedKeyGCPBeta
				// key alongside the plain cloud key. generateProvidersTF
				// consults this map via the ImportedClouds input.
				providersUsed[ProvidersUsedKeyGCPBeta] = true
			}
		case emitModeRemovedBlock:
			e.removed = renderRemovedBlock(addr)
		}
		entries = append(entries, e)
	}

	if len(entries) == 0 {
		return nil, providersUsed, issues
	}

	sort.Slice(entries, func(i, j int) bool { return entries[i].address < entries[j].address })

	var doc bytes.Buffer
	// Imports first (sorted), then resources (sorted), then removed blocks
	// (sorted). Each section separated by a blank line.
	for _, e := range entries {
		if len(e.imported) == 0 {
			continue
		}
		doc.Write(e.imported)
		doc.WriteString("\n\n")
	}
	for _, e := range entries {
		if len(e.resource) == 0 {
			continue
		}
		doc.Write(e.resource)
		doc.WriteString("\n\n")
	}
	for _, e := range entries {
		if len(e.removed) == 0 {
			continue
		}
		doc.Write(e.removed)
		doc.WriteString("\n\n")
	}

	// Round-trip through hclwrite for canonical formatting (mirrors
	// normalizeTfBytes for module bodies).
	formatted, diags := hclwrite.ParseConfig(doc.Bytes(), "imported.tf", hcl.InitialPos)
	if diags.HasErrors() {
		// Fall back to the raw concatenation if parse failed; ValidateComposedRoot
		// will surface the parse error so the caller still sees the failure.
		return doc.Bytes(), providersUsed, issues
	}
	return formatted.Bytes(), providersUsed, issues
}

// renderImportedResourceBlock renders the `resource` block for ir: its body,
// provenance, lifecycle pins and provider alias. cloud is the lower-cased
// Identity.Cloud. It is the one per-resource renderer, shared by
// EmitImportedTFWithIssues and EmitImportedResource, so the equivalence
// check sees exactly what compose writes. It may set ir.WeakLocked (see
// injectProvenance).
func renderImportedResourceBlock(ir *imported.ImportedResource, cloud string, awsRegions []string, opts EmitImportedOpts) (resource []byte, alias string, err error) {
	body, err := emitImportedResourceBody(*ir)
	if err != nil {
		return nil, "", fmt.Errorf("emit resource body: %w", err)
	}
	if opts.shouldInject() {
		body, err = injectProvenance(body, ir, opts.ImportProjectID, opts.ImportSessionID, opts.ImportedAt)
		if err != nil {
			return nil, "", fmt.Errorf("inject provenance: %w", err)
		}
	}
	body = appendImportedLifecycle(body, ir.Identity.Type)
	alias = providerAliasForResource(cloud, ir.Identity, awsRegions)
	addr := strings.TrimSpace(ir.Identity.Address)
	return wrapResourceBlock(ir.Identity.Type, addressLabel(addr), alias, body), alias, nil
}

// classifyEmitMode decides what artifact(s) to emit for ir.
func classifyEmitMode(ir imported.ImportedResource) emitMode {
	switch ir.Tier {
	case imported.TierImportedFlat, imported.TierImportedConformant:
		return emitModeResourceImport
	case imported.TierImportedMissing:
		switch ir.Remediation {
		case imported.ActionReclaimExisting:
			return emitModeResourceImport
		case imported.ActionRecreateFromLastImport:
			return emitModeResourceOnly
		case imported.ActionRemoveFromInsideOut:
			return emitModeRemovedBlock
		}
	}
	return emitModeSkip
}

// computedResourceIDAttr is Terraform's synthetic per-resource
// identifier attribute. It is exported by every provider's resource
// schema as Optional+Computed (the historical "id == name" quirk on
// some types means the provider technically marks it Optional), but it
// is NEVER valid as an argument inside a `resource {}` block — supplying
// it makes `terraform plan` fail with "Invalid or unknown key". The
// discovered import id belongs in the sibling `import {}` block
// (renderImportBlock), not in the resource body. EmitImportedTF strips
// this key from every emitted resource body regardless of what the
// discovery payload or the generated schema says — see stripResourceIDAttr.
const computedResourceIDAttr = "id"

// emitImportedResourceBody returns the HCL body bytes (no surrounding
// `resource "..." "..." { ... }` wrapper) for ir. Branches on whether the
// carrier carries typed Attrs or only opaque Attributes.
//
// The `id` attribute is stripped from both paths: discovery (e.g. the
// Cloud Control enricher) can land the computed `id` into the typed
// Attrs / opaque Attributes bag, but `id` is never a legal resource
// argument — it must only ever appear in the `import {}` block. Emitting
// it produces the malformed-HCL "Invalid or unknown key" plan failure.
//
// Computed-only attributes (e.g. a resource's synthesized `arn`) are
// likewise dropped from both paths: the opaque path filters them in
// emitOpaqueAttrsBody, and the typed path passes the registered
// <Type>Schema to generated.MarshalHCLConfigurable so the marshaler skips
// any field whose FieldSchema is not Configurable(). An enricher may stamp
// a computed value (e.g. the S3 enricher synthesizes ARN for identity
// use); emitting it inside a `resource {}` block fails terraform plan with
// "Value for unconfigurable attribute" (#669).
func emitImportedResourceBody(ir imported.ImportedResource) ([]byte, error) {
	if len(ir.Attrs) > 0 {
		attrs, err := stripResourceIDAttr(ir.Attrs)
		if err != nil {
			return nil, fmt.Errorf("strip id from typed Attrs for %q: %w", ir.Identity.Type, err)
		}
		typed, err := generated.UnmarshalAttrs(ir.Identity.Type, attrs)
		if err != nil {
			return nil, fmt.Errorf("decode typed Attrs for %q: %w", ir.Identity.Type, err)
		}
		ensureLambdaPlaceholderSource(typed)
		ensureKeyPairPlaceholder(typed)
		// Pass the registered schema so computed-only attributes are
		// dropped. Lookup returns a nil schema for unregistered types,
		// which makes MarshalHCLConfigurable byte-identical to MarshalHCL.
		_, schema, _ := generated.Lookup(ir.Identity.Type)
		dropUneditedComputedNestedObjectAttrs(typed, schema, ir.FieldEdits)
		body, err := generated.MarshalHCLConfigurable(typed, schema)
		if err != nil {
			return nil, fmt.Errorf("marshal typed body for %q: %w", ir.Identity.Type, err)
		}
		return body, nil
	}
	return emitOpaqueAttrsBody(ir)
}

// dropUneditedComputedNestedObjectAttrs nils every Optional+Computed
// nested-object ATTRIBUTE (a `tf:"name"`-tagged field whose element is a
// nested struct, emitted as an object literal `name = [{...}]` / `name =
// {...}`) on an imported resource's typed model before emission — unless the
// resource carries a FieldEdit targeting that attribute.
//
// Why (the odb_network_arn class): terraform type-checks each object-literal
// element against the provider's FULL nested schema, so the moment a provider
// release widens the nested object with a new Required sub-attribute the
// generated model doesn't know about, every emitted element fails plan with
// `Inappropriate value for attribute "<attr>": element 0: attribute "<x>" is
// required`. AWS provider v6.52.0 did exactly this to aws_route_table.route
// (added the Required `odb_network_arn`), breaking every whole-account
// reverse-import apply that discovered a route table with inline routes. A
// live schema scan (cmd/driftscan) found 10 more attrs one provider bump away
// from the same failure: aws_security_group / aws_network_acl ingress+egress,
// aws_bedrockagent_agent memory/prompt_override configuration,
// aws_bedrockagent_agent_alias routing_configuration,
// aws_opensearchserverless_collection encryption_config, and aws_s3vectors_*
// encryption_configuration.
//
// Because these attributes are Computed, terraform reads their real values
// from the imported resource's refreshed state — omitting them from the
// generated config is a plan no-op, and it immunizes the emitter against the
// whole drift class instead of hand-patching one resource at a time (this
// generalizes and retires the earlier ensureSecurityGroupRuleLists and
// dropRouteTableComputedRoutes point fixes).
//
// Edits are preserved: if ir.FieldEdits contains a path rooted at the
// attribute (exact, dotted, or indexed — "ingress", "ingress[0].from_port"),
// the literal is kept so the operator's change still materializes in HCL.
// Optional-only (non-Computed) nested attrs are never dropped — they are real
// configuration with no state to fall back on.
func dropUneditedComputedNestedObjectAttrs(typed any, schema map[string]generated.FieldSchema, edits map[string]imported.FieldEdit) {
	if typed == nil || schema == nil {
		return
	}
	v := reflect.ValueOf(typed)
	if v.Kind() == reflect.Pointer {
		v = v.Elem()
	}
	if v.Kind() != reflect.Struct {
		return
	}
	t := v.Type()
	for i := 0; i < t.NumField(); i++ {
		fld := t.Field(i)
		parts := strings.Split(fld.Tag.Get("tf"), ",")
		tag := parts[0]
		if tag == "" || len(parts) > 1 {
			continue // untagged, or a block/blocks field (validated per-attribute)
		}
		fs, ok := schema[tag]
		if !ok || !fs.Optional || !fs.Computed {
			continue // only Optional+Computed attrs are safe plan no-ops to omit
		}
		if !isNestedObjectAttrField(fld.Type) {
			continue // scalar Value[T] / lists / maps of scalars are not the class
		}
		if fieldEditTargets(edits, tag) {
			continue // operator edited it — the literal must materialize
		}
		v.Field(i).SetZero()
	}
}

// isNestedObjectAttrField reports whether an attr-tagged field's element is a
// nested-object struct (emitted as an object literal) rather than a scalar
// Value[T] carrier. Pointer/slice layers are unwrapped to the element type.
func isNestedObjectAttrField(t reflect.Type) bool {
	for t.Kind() == reflect.Pointer || t.Kind() == reflect.Slice {
		t = t.Elem()
	}
	if t.Kind() != reflect.Struct {
		return false
	}
	_, isValueCarrier := t.FieldByName("Literal")
	return !isValueCarrier
}

// fieldEditTargets reports whether any FieldEdit path is rooted at attr:
// exact ("ingress"), dotted ("ingress.0.from_port"), or indexed
// ("ingress[0].from_port").
func fieldEditTargets(edits map[string]imported.FieldEdit, attr string) bool {
	for path := range edits {
		if path == attr ||
			strings.HasPrefix(path, attr+".") ||
			strings.HasPrefix(path, attr+"[") {
			return true
		}
	}
	return false
}

// stripResourceIDAttr removes the top-level `id` key from a typed-Attrs
// JSON object before it is unmarshalled into a generated Layer-1 struct.
// Returns the input unchanged when `id` is absent or the payload is not a
// JSON object (defensive — UnmarshalAttrs will surface a non-object
// payload as its own error). Operates only on the top level: a nested
// block legitimately named `id` (none exist in the current schemas, but
// the carve-out keeps the transform conservative) is untouched.
func stripResourceIDAttr(raw json.RawMessage) (json.RawMessage, error) {
	if len(raw) == 0 {
		return raw, nil
	}
	var obj map[string]json.RawMessage
	if err := json.Unmarshal(raw, &obj); err != nil {
		// Not a JSON object — leave it for UnmarshalAttrs to reject.
		return raw, nil //nolint:nilerr // intentional passthrough
	}
	if _, ok := obj[computedResourceIDAttr]; !ok {
		return raw, nil
	}
	delete(obj, computedResourceIDAttr)
	out, err := json.Marshal(obj)
	if err != nil {
		return nil, err
	}
	return out, nil
}

// emitOpaqueAttrsBody renders ir.Attributes as HCL body. Skips computed-only
// fields when a generated schema is registered for ir.Identity.Type;
// otherwise emits every key (Phase 1 wire-compat fallback).
func emitOpaqueAttrsBody(ir imported.ImportedResource) ([]byte, error) {
	if len(ir.Attributes) == 0 {
		return nil, nil
	}
	goType, schema, hasSchema := generated.Lookup(ir.Identity.Type)
	var blockTypes map[string]reflect.Type
	if hasSchema {
		blockTypes = nestedBlockTypes(goType)
	}

	keys := make([]string, 0, len(ir.Attributes))
	for k := range ir.Attributes {
		keys = append(keys, k)
	}
	sort.Strings(keys)

	f := hclwrite.NewEmptyFile()
	body := f.Body()

	for _, k := range keys {
		// `id` is never a legal resource argument — it belongs in the
		// `import {}` block only. Skip it in the opaque path too: the
		// generated schema marks `id` Optional+Computed, so the
		// Configurable() gate below would otherwise let it through.
		if k == computedResourceIDAttr {
			continue
		}
		if hasSchema {
			if fs, ok := schema[k]; ok && !fs.Configurable() {
				continue
			}
		}
		v := ir.Attributes[k]
		if elemType, isBlock := blockTypes[k]; isBlock {
			ok, err := writeOpaqueBlocks(body, k, v, elemType)
			if err != nil {
				return nil, fmt.Errorf("block %q: %w", k, err)
			}
			if ok {
				continue
			}
		}
		// Same empty-collection rule as the typed path (#951). Without a
		// schema there is no typed path to disagree with, so the value is
		// written as before.
		if hasSchema && isEmptyOpaqueCollection(v) && !generated.KeepEmptyCollection(schema, k) {
			continue
		}
		if err := writeOpaqueAttr(body, k, v); err != nil {
			return nil, fmt.Errorf("attr %q: %w", k, err)
		}
	}
	return bytes.TrimRight(f.Bytes(), "\n"), nil
}

// tfFieldNames returns the tf tag names of a generated model struct. The
// typed path decodes a block into that struct, so a key it does not name is
// dropped there; the opaque path drops it too, or it would write an argument
// terraform does not know.
func tfFieldNames(t reflect.Type) map[string]bool {
	for t.Kind() == reflect.Pointer {
		t = t.Elem()
	}
	if t.Kind() != reflect.Struct {
		return nil
	}
	out := map[string]bool{}
	for i := 0; i < t.NumField(); i++ {
		if name, _, _ := strings.Cut(t.Field(i).Tag.Get("tf"), ","); name != "" && name != "-" {
			out[name] = true
		}
	}
	return out
}

// nestedBlockTypes maps each nested-block name of a generated model struct
// (fields tagged `,block` or `,blocks`) to its element struct type.
func nestedBlockTypes(t reflect.Type) map[string]reflect.Type {
	for t.Kind() == reflect.Pointer {
		t = t.Elem()
	}
	if t.Kind() != reflect.Struct {
		return nil
	}
	out := map[string]reflect.Type{}
	for i := 0; i < t.NumField(); i++ {
		parts := strings.Split(t.Field(i).Tag.Get("tf"), ",")
		if parts[0] == "" || len(parts) < 2 || (parts[1] != "block" && parts[1] != "blocks") {
			continue
		}
		elem := t.Field(i).Type
		for elem.Kind() == reflect.Pointer || elem.Kind() == reflect.Slice {
			elem = elem.Elem()
		}
		out[parts[0]] = elem
	}
	return out
}

// writeOpaqueBlocks writes an opaque value for a provider nested block as
// HCL blocks. Discovery stores a block as a list of objects (or one
// object), and writing that as `name = [{...}]` is invalid: terraform
// rejects it with "Unsupported argument ... Did you mean to define a block
// of type "name"?" (#942). An empty list writes no block, as on the typed
// path. It returns false, writing nothing, for a value of any other shape,
// which the caller then writes as an attribute as before.
func writeOpaqueBlocks(body *hclwrite.Body, name string, v any, elemType reflect.Type) (bool, error) {
	var elems []map[string]any
	switch x := v.(type) {
	case map[string]any:
		elems = []map[string]any{x}
	case []any:
		for _, it := range x {
			if it == nil {
				// A null element is no block; writing the list as an
				// attribute instead would be invalid HCL (#942).
				continue
			}
			m, ok := it.(map[string]any)
			if !ok {
				return false, nil
			}
			elems = append(elems, m)
		}
	default:
		return false, nil
	}
	for _, m := range elems {
		if err := writeOpaqueBlockBody(body.AppendNewBlock(name, nil).Body(), m, elemType); err != nil {
			return true, err
		}
	}
	return true, nil
}

// writeOpaqueBlockBody writes the contents of one nested block. It follows
// the typed marshaler inside blocks, which has no per-field schema there:
// a key the element struct does not name is dropped, nested blocks recurse
// (an empty object is one empty block, as at the top level), and a null or
// empty collection attribute is left out (null and absent mean the same to
// terraform).
func writeOpaqueBlockBody(body *hclwrite.Body, m map[string]any, t reflect.Type) error {
	blockTypes := nestedBlockTypes(t)
	known := tfFieldNames(t)
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		v := m[k]
		if v == nil || (known != nil && !known[k]) {
			continue
		}
		if elemType, isBlock := blockTypes[k]; isBlock {
			ok, err := writeOpaqueBlocks(body, k, v, elemType)
			if err != nil {
				return fmt.Errorf("block %q: %w", k, err)
			}
			if ok {
				continue
			}
		}
		if isEmptyOpaqueCollection(v) {
			continue
		}
		if err := writeOpaqueAttr(body, k, v); err != nil {
			return fmt.Errorf("attr %q: %w", k, err)
		}
	}
	return nil
}

// isEmptyOpaqueCollection reports whether v is an empty list or map in the
// shapes toCty accepts.
func isEmptyOpaqueCollection(v any) bool {
	switch x := v.(type) {
	case []any:
		return len(x) == 0
	case []int:
		return len(x) == 0
	case map[string]any:
		return len(x) == 0
	}
	return false
}

// writeOpaqueAttr emits one attribute. RawExpr values pass through as raw
// tokens; everything else converts via toCty.
func writeOpaqueAttr(body *hclwrite.Body, name string, v any) error {
	if re, ok := v.(RawExpr); ok {
		toks, ok := extractExprTokens(name, re.Expr)
		if !ok {
			return fmt.Errorf("could not tokenize raw expression %q", re.Expr)
		}
		body.SetAttributeRaw(name, toks)
		return nil
	}
	if v == nil {
		body.SetAttributeValue(name, cty.NullVal(cty.DynamicPseudoType))
		return nil
	}
	cv, err := toCty(v)
	if err != nil {
		return err
	}
	body.SetAttributeValue(name, cv)
	return nil
}

// wrapResourceBlock builds `resource "<type>" "<label>" { provider = <alias>;
// <body> }` as a byte slice for downstream concatenation. Body bytes are
// inserted verbatim; the outer hclwrite.ParseConfig pass canonicalises
// formatting.
// importedLifecycleIgnoreChanges maps a Terraform type to the attributes
// an imported instance of it must pin under `lifecycle.ignore_changes`.
//
// aws_lambda_function: the discovery pipeline injects a placeholder
// `filename` so the block satisfies the provider's "one of filename /
// image_uri / s3_bucket" schema rule (an imported function's code lives
// in AWS, not on disk). Without pinning the code attributes, the first
// `terraform apply` after import either fails reading the nonexistent
// placeholder file or re-uploads the placeholder over the live
// function's real code (#652). The genconfig fixup adds the same pin to
// generated.tf, but the composer re-emits imported.tf from the IR — and
// the IR does not carry meta-blocks — so the emitter must re-add it.
var importedLifecycleIgnoreChanges = map[string][]string{
	// It also pins publish, which the provider never reads back, so an
	// import plans `publish: null -> false` without the pin (#967).
	"aws_lambda_function": imported.LambdaIgnoreChangesAttrs,
	// aws_key_pair: public_key is unrecoverable from the API (EC2 never
	// returns key material) and is ForceNew — pinning it under
	// ignore_changes keeps the placeholder from force-replacing the
	// live key pair. See ensureKeyPairPlaceholder and #665.
	"aws_key_pair": imported.KeyPairPublicKeyAttr,
	// aws_secretsmanager_secret: the provider plans schema defaults for
	// these write-only/default-rich arguments even when AWS reads them
	// back as null, producing a spurious post-import update. Terraform's
	// generate-config path pins them; the IR emitter must preserve that
	// adoption behavior because lifecycle blocks are not stored in Attrs.
	"aws_secretsmanager_secret": {"force_overwrite_replica_secret", "recovery_window_in_days"},
	// aws_route53_zone: force_destroy is a Terraform-only destroy-time
	// sentinel. AWS readback has no durable value for it, so first-import
	// plans can surface false/null churn even when no hosted-zone setting
	// would change.
	"aws_route53_zone": {"force_destroy"},
}

// appendImportedLifecycle appends a `lifecycle { ignore_changes = [...] }`
// block to an imported resource body when tfType is in
// importedLifecycleIgnoreChanges. body is hclwrite-emitted attribute
// text; the block is appended as raw HCL (ignore_changes items are bare
// attribute references, not strings) and re-formatted by the caller's
// outer parse. Types with no entry are returned unchanged.
func appendImportedLifecycle(body []byte, tfType string) []byte {
	attrs, ok := importedLifecycleIgnoreChanges[tfType]
	if !ok || len(attrs) == 0 {
		return body
	}
	var b bytes.Buffer
	b.Write(body)
	if len(body) > 0 && !bytes.HasSuffix(body, []byte("\n")) {
		b.WriteByte('\n')
	}
	b.WriteString("\nlifecycle {\n  ignore_changes = [")
	b.WriteString(strings.Join(attrs, ", "))
	b.WriteString("]\n}\n")
	return b.Bytes()
}

// ensureLambdaPlaceholderSource injects a placeholder `filename` onto an
// imported aws_lambda_function whose typed payload carries no usable
// code source.
//
// The provider's schema rule requires exactly one of filename /
// image_uri / s3_bucket. The SDK attribute enricher recovers image_uri
// for container-image functions (lambda:GetFunction → Code.ImageUri),
// but a zip-package function's filename / s3_bucket are genuinely
// unrecoverable from the API — so without this injection the emitted
// block fails `terraform plan` provider-side validation. The genconfig
// fixup (fixupLambdaSource) does the equivalent on the terraform-driven
// path; this is the SDK-enrich-path parity.
//
// The placeholder is always paired with the
// `lifecycle { ignore_changes = LambdaIgnoreChangesAttrs }` block that
// appendImportedLifecycle adds for aws_lambda_function, so terraform
// never reads the nonexistent file nor re-uploads it over the live
// function's code (#652).
//
// A container-image function (package_type == "Image") never gets a
// placeholder filename — filename and image_uri are mutually exclusive,
// so injecting one would itself break the plan. A non-pointer / wrong
// type is a no-op (defensive: only *generated.AWSLambdaFunction is
// touched).
func ensureLambdaPlaceholderSource(typed any) {
	lf, ok := typed.(*generated.AWSLambdaFunction)
	if !ok {
		return
	}
	if lf.PackageType != nil && lf.PackageType.Literal != nil &&
		strings.EqualFold(*lf.PackageType.Literal, "Image") {
		return
	}
	if lf.Filename != nil || lf.ImageURI != nil || lf.S3Bucket != nil {
		return
	}
	lf.Filename = generated.LiteralOf(imported.LambdaPlaceholderFilename)
}

// ensureKeyPairPlaceholder injects a placeholder `public_key` onto an
// imported aws_key_pair whose typed payload carries none.
//
// `public_key` is REQUIRED and ForceNew, and ec2:DescribeKeyPairs never
// returns the key material — so the enricher cannot recover it (#665).
// Without a value the composed block fails the composer's required-
// argument check; with a guessed value that did not match, the first
// apply would force-replace (destroy) the live key pair. The fix is the
// Lambda-code adoption pattern: a syntactically valid placeholder,
// always paired with the `lifecycle { ignore_changes = ["public_key"] }`
// block appendImportedLifecycle adds for aws_key_pair, so terraform
// never acts on the placeholder.
//
// A non-pointer / wrong type is a no-op.
func ensureKeyPairPlaceholder(typed any) {
	kp, ok := typed.(*generated.AWSKeyPair)
	if !ok {
		return
	}
	if kp.PublicKey != nil {
		return
	}
	kp.PublicKey = generated.LiteralOf(imported.KeyPairPlaceholderPublicKey)
}

func wrapResourceBlock(tfType, label, providerAlias string, body []byte) []byte {
	var b bytes.Buffer
	fmt.Fprintf(&b, "resource %q %q {\n", tfType, label)
	fmt.Fprintf(&b, "  provider = %s\n", providerAlias)
	if len(body) > 0 {
		// Indent each body line by 2 spaces. hclwrite-emitted bodies don't
		// carry leading indent because they are rooted at column 0; the
		// outer ParseConfig will re-format anyway, but indenting now keeps
		// the pre-format intermediate readable in fallback paths.
		lines := strings.Split(strings.TrimRight(string(body), "\n"), "\n")
		for _, line := range lines {
			if line == "" {
				b.WriteString("\n")
				continue
			}
			b.WriteString("  ")
			b.WriteString(line)
			b.WriteString("\n")
		}
	}
	b.WriteString("}")
	return b.Bytes()
}

// renderImportBlock emits `import { to = <address>; id = "<importID>" }`.
// The id is always quoted as a string literal (Terraform's import block
// accepts this for every provider).
func renderImportBlock(address, importID string) []byte {
	return fmt.Appendf(nil, "import {\n  to = %s\n  id = %q\n}", address, importID)
}

// renderRemovedBlock emits the Terraform `removed {}` block used when an
// imported resource is being detached from InsideOut without being deleted.
func renderRemovedBlock(address string) []byte {
	return fmt.Appendf(nil, "removed {\n  from = %s\n  lifecycle {\n    destroy = false\n  }\n}", address)
}

// providerAliasFor returns the imported provider alias for cloud. Cloud is
// expected to be lower-cased ("aws" or "gcp"); other inputs fall back to
// "aws.imported" so the caller still produces valid HCL while the validator
// surfaces the cloud mismatch.
func providerAliasFor(cloud string) string {
	switch cloud {
	case "gcp":
		return "google.imported"
	default:
		return "aws.imported"
	}
}

// providerAliasForResource picks the provider alias for an individual
// imported resource. Most GCP resources route through the GA
// `google.imported` alias, but resources whose schema lives in the
// google-beta provider (e.g. the API Gateway family) must use
// `google-beta.imported` so the import / plan steps invoke the same
// provider that originally created them. The decision is keyed off the
// typed registry's recorded provider source — types that aren't
// registered (the long tail still using the opaque-attr fallback) fall
// back to the cloud's default alias, preserving historical behavior.
//
// awsRegions is the sorted set of distinct AWS regions in the emitted
// batch (see ImportedAWSRegions). When it holds more than one region the
// batch is multi-region: each AWS resource routes through a
// region-suffixed alias (`aws.imported_us_west_2`) so terraform import /
// plan hits the correct regional endpoint. A region-less AWS resource
// (global services like IAM, after reliable's region backfill this is
// rare) falls back to the first region's alias — that block is always
// declared. Single-region batches keep the plain `aws.imported` alias so
// the emitted HCL is byte-identical to the pre-multi-region output.
func providerAliasForResource(cloud string, id imported.ResourceIdentity, awsRegions []string) string {
	if cloud == "gcp" {
		if source, ok := generated.LookupProviderSource(id.Type); ok && source == generated.GoogleBetaProviderSource {
			return "google-beta.imported"
		}
		return providerAliasFor(cloud)
	}
	if cloud == "aws" && len(awsRegions) > 1 {
		region := strings.TrimSpace(id.Region)
		if region == "" {
			region = awsRegions[0]
		}
		return "aws.imported_" + RegionAlias(region)
	}
	return providerAliasFor(cloud)
}

// RegionAlias converts a cloud region id into a Terraform provider-alias
// label: hyphens become underscores ("us-west-2" → "us_west_2"). This
// matches the existing `us_east_1` WAF alias convention in the composed
// root (see generateProvidersFiles), so the multi-region imported aliases
// read consistently alongside it.
func RegionAlias(region string) string {
	return strings.ReplaceAll(strings.ToLower(strings.TrimSpace(region)), "-", "_")
}

// ImportedAWSRegions returns the sorted, de-duplicated set of non-empty
// AWS regions across the imported resource set. It is the single source
// of truth for "is this batch multi-region?" — both EmitImportedTF (which
// picks per-resource aliases) and the provider-block generators (which
// declare the matching alias blocks) call it on the SAME resource slice,
// so the references and declarations can never drift. GCP resources are
// ignored: multi-region GCP import is a separate follow-up.
func ImportedAWSRegions(irs []imported.ImportedResource) []string {
	seen := map[string]struct{}{}
	var out []string
	for i := range irs {
		if !strings.EqualFold(strings.TrimSpace(irs[i].Identity.Cloud), "aws") {
			continue
		}
		region := strings.TrimSpace(irs[i].Identity.Region)
		if region == "" {
			continue
		}
		if _, ok := seen[region]; ok {
			continue
		}
		seen[region] = struct{}{}
		out = append(out, region)
	}
	sort.Strings(out)
	return out
}

// addressLabel extracts the Terraform label part of a fully-qualified address
// like "aws_sqs_queue.orders_dlq" → "orders_dlq". Returns the original input
// if no separator is found (defensive — the validator rejects empty/malformed
// addresses).
func addressLabel(address string) string {
	if _, label, ok := strings.Cut(address, "."); ok {
		return label
	}
	return address
}
