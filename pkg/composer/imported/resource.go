package imported

import (
	"bytes"
	"encoding/json"
	"time"
)

// ImportedResource is the IR carrier for one cloud resource that lives outside
// the preset module call space — either imported via reverse-Terraform or
// observed by the inspector. It rides alongside composer.Components in the
// stack snapshot. See docs/managed-resource-tiers.md lines 477-500.
//
// The desired provider state is in Attrs. The deprecated untyped
// Attributes map was removed in
// luthersystems/insideout-terraform-presets#921. A stored row that still has
// an "attributes" key keeps its bytes, unread, in LegacyAttributes; when the
// row has no "attrs", HasLegacyAttributesOnly reports it so compose can flag
// the row instead of emitting it with no desired state.
type ImportedResource struct {
	// Identity carries the immutable Terraform address and cloud-side
	// correlation identifiers.
	Identity ResourceIdentity `json:"identity"`

	// Tier classifies how InsideOut treats the resource. See Tier consts.
	Tier Tier `json:"tier,omitempty"`

	// Source records who created the resource record (composer | importer
	// | inspector).
	Source Source `json:"source,omitempty"`

	// FieldEdits is audit/conflict metadata for changes made via the model
	// write path since the last successful `terraform apply`. The edited
	// values are already reflected in Attrs; this map exists to detect
	// conflicts between the interactive agent's pending edits and independent
	// cloud changes at re-import time. Cleared when an apply succeeds.
	FieldEdits map[string]FieldEdit `json:"field_edits,omitempty"`

	// Attrs is the typed Layer 1 attribute payload for this resource: the
	// desired provider state. It is stored as raw JSON to keep the carrier
	// free of any dependency on pkg/composer/imported/generated (and of
	// import cycles). Decode via generated.UnmarshalAttrs(Identity.Type,
	// Attrs).
	Attrs json.RawMessage `json:"attrs,omitempty"`

	// GraduationCandidate is populated by the shape-matcher when the
	// imported graph could be wrapped in a preset module call. Phase 3+;
	// see decision #16 in the design doc.
	GraduationCandidate *PresetMatch `json:"graduation_candidate,omitempty"`

	// Remediation is the operator-chosen action for a TierImportedMissing
	// resource. Empty for non-Missing tiers; the composer blocks emission
	// of a TierImportedMissing resource until Remediation is set. See
	// docs/managed-resource-tiers.md "ImportedMissing operator actions".
	Remediation MissingAction `json:"remediation,omitempty"`

	// ForceTakeover is the audited operator override for a provenance
	// conflict — i.e. the composer observed an InsideOutImportProject /
	// insideout-import-project tag on this resource that names a different
	// import project than the current compose pass. Setting this field
	// suppresses imported_resource_provenance_conflict for this resource and
	// instructs the provenance injector to overwrite the existing tag value.
	// All four sub-fields are required. See docs/managed-resource-tiers.md
	// "Provenance tagging policy" decision #45.
	ForceTakeover *ForceTakeover `json:"force_takeover,omitempty"`

	// WeakLocked is set by the provenance injector to true when this
	// resource's Terraform type does not support tags/labels. Mutual
	// exclusion is then a best-effort check based on ResourceIdentity alone
	// (see imported_resource_address_collision); the four-key provenance
	// schema is not emitted. Read-only metadata; callers should not set it.
	WeakLocked bool `json:"weak_locked,omitempty"`

	// PulledInBy records why a resource is in the import set even though the
	// operator did not directly select it: the reverse-import pipeline
	// auto-included it because an already-in-set resource referenced it (the
	// dependency-chase phase) or because it is a scoped child of a selected
	// parent (the selection-closure phase). Nil for operator-selected
	// resources.
	//
	// This is the machine-readable provenance the reverse-import closure
	// contract (presets#864, reliable#2234) threads onto every auto-adopted
	// resource so reliable's disclosure surface can render *why* each
	// auto-included resource is present without re-deriving it from graph.json
	// or the dependency edges. Additive per the snapshot envelope rules
	// (pkg/imported/snapshot): an omitempty pointer round-trips through the
	// versioned "resources" array via encoding/json without a version bump.
	PulledInBy *PulledInBy `json:"pulled_in_by,omitempty"`

	// LegacyAttributes holds, unread, the JSON a row written before #921
	// stored under the removed "attributes" key. It is never desired state:
	// nothing decodes or emits it. It is kept only so HasLegacyAttributesOnly
	// can flag a row whose desired state is there and not in Attrs, and so
	// a re-encoded row does not lose those bytes. Do not set it.
	//
	// It is a plain field, not a custom UnmarshalJSON on ImportedResource,
	// because such a method would be promoted to every struct that embeds
	// ImportedResource (reliable's ImportedEntry does) and would decode the
	// whole object into the embedded value, dropping the outer fields.
	LegacyAttributes json.RawMessage `json:"attributes,omitempty"`
}

// HasLegacyAttributesOnly reports whether the resource carries a non-empty
// legacy "attributes" object and no typed Attrs (absent or null). Such a
// row predates typed Attrs (#921): its desired state was not decoded and
// it must be re-imported before it can be emitted.
func (r ImportedResource) HasLegacyAttributesOnly() bool {
	if t := bytes.TrimSpace(r.Attrs); len(t) != 0 && string(t) != "null" {
		return false
	}
	var legacy map[string]json.RawMessage
	return json.Unmarshal(r.LegacyAttributes, &legacy) == nil && len(legacy) > 0
}

// PulledInBy is the provenance stamp for an auto-included imported resource —
// the reverse-import counterpart of "the operator picked this row." Reason is a
// stable machine-readable code (one of the PulledInReason* consts); Consumers
// are the Terraform addresses of the already-in-set resources whose presence
// caused this resource to be pulled in (the referencing resources for a
// dependency chase, or the selected parent for a selection-closure child),
// sorted and de-duplicated. See presets#864.
type PulledInBy struct {
	// Reason is the stable pull-in mechanism code (PulledInReason*).
	Reason string `json:"reason"`
	// Consumers are the in-set addresses that caused the pull-in, sorted.
	Consumers []string `json:"consumers,omitempty"`
}

const (
	// PulledInReasonDependencyChase marks a resource the dependency-chase phase
	// (cmd/insideout-import/depchase) adopted because an in-set resource's
	// generated HCL referenced its ARN / identifier literal.
	PulledInReasonDependencyChase = "dependency_chase"
	// PulledInReasonSelectionClosure marks a resource the selection-closure
	// phase (pkg/reverseimport/closure.go) adopted because it is a registered
	// scoped child of a selected parent.
	PulledInReasonSelectionClosure = "selection_closure"
)

// ForceTakeover is the audited operator override for a cross-session
// provenance conflict. Every field is required: a takeover with missing
// metadata is rejected by ValidateProvenanceConflicts as
// imported_resource_force_takeover_invalid. ApprovedAt is always serialized
// as RFC3339Nano UTC regardless of the caller-supplied time.Location;
// see MarshalJSON.
type ForceTakeover struct {
	Actor         string    `json:"actor"`
	Reason        string    `json:"reason"`
	PreviousOwner string    `json:"previous_owner"`
	ApprovedAt    time.Time `json:"approved_at"`
}

// MarshalJSON enforces RFC3339Nano UTC on ApprovedAt. Mirrors FieldEdit's
// MarshalJSON — without this, a caller passing a non-UTC time.Time would
// serialize with a numeric offset (e.g. "-07:00"), which the design contract
// forbids. The zero value is left untouched so the canonical
// "0001-01-01T00:00:00Z" form is preserved.
func (f ForceTakeover) MarshalJSON() ([]byte, error) {
	type alias ForceTakeover
	if !f.ApprovedAt.IsZero() {
		f.ApprovedAt = f.ApprovedAt.UTC()
	}
	return json.Marshal(alias(f))
}

// FieldEdit is audit/conflict metadata for one model-side edit to a single
// attribute. EditedAt is always serialized as RFC3339Nano UTC regardless of
// the caller-supplied time.Location; see MarshalJSON.
//
// Approval is the optional plan-tied operator confirmation required for edits
// against fields whose curated FieldPolicy is Edit=RequiresApproval, or whose
// ChangeRiskPolicy implies a destroy/replace plan (MayReplace, AlwaysReplace,
// Unknown). Absent for the common Edit=ChatSafe / ChangeInPlace path. See
// docs/managed-resource-tiers.md decision #42.
type FieldEdit struct {
	Source   Source             `json:"source,omitempty"`
	EditedAt time.Time          `json:"edited_at"`
	OldValue any                `json:"old_value,omitempty"`
	NewValue any                `json:"new_value,omitempty"`
	Approval *FieldEditApproval `json:"approval,omitempty"`
}

// MarshalJSON enforces RFC3339Nano UTC on EditedAt. Without this, a caller
// passing a non-UTC time.Time would serialize with a numeric offset (e.g.
// "-07:00"), which the design contract forbids. The zero value is left
// untouched so the canonical "0001-01-01T00:00:00Z" form is preserved.
func (f FieldEdit) MarshalJSON() ([]byte, error) {
	type alias FieldEdit
	if !f.EditedAt.IsZero() {
		f.EditedAt = f.EditedAt.UTC()
	}
	return json.Marshal(alias(f))
}

// FieldEditApproval is the plan-tied operator confirmation that authorizes a
// FieldEdit against an Edit=RequiresApproval policy or a ChangeRisk in
// {MayReplace, AlwaysReplace, Unknown}. All four required fields must be
// populated; partial approvals are rejected by the authorization validator
// (imported_resource_field_edit_approval_invalid). PlanHash binds the
// approval to a specific Terraform plan run so an approval cannot be
// silently reused against a different plan output.
//
// ApprovedAt is always serialized as RFC3339Nano UTC regardless of the
// caller-supplied time.Location; see MarshalJSON.
type FieldEditApproval struct {
	Approver   string    `json:"approver"`
	ApprovedAt time.Time `json:"approved_at"`
	PlanHash   string    `json:"plan_hash"`
	Note       string    `json:"note,omitempty"`
}

// MarshalJSON enforces RFC3339Nano UTC on ApprovedAt. Mirrors FieldEdit's
// MarshalJSON.
func (a FieldEditApproval) MarshalJSON() ([]byte, error) {
	type alias FieldEditApproval
	if !a.ApprovedAt.IsZero() {
		a.ApprovedAt = a.ApprovedAt.UTC()
	}
	return json.Marshal(alias(a))
}

// PresetMatch is a forward-declared graduation hint. It is populated by the
// shape-matcher (Phase 3+) when an imported resource could be wrapped in a
// preset module call. Composer never reads this field today.
//
// PresetKey and BlockingDeltas use plain types (string and FieldDelta) rather
// than composer.ComponentKey / composer.FieldDiff so this package does not
// import composer. That keeps the dependency direction one-way (composer →
// imported) and lets the composer call into emission/validation helpers
// without import cycles. The JSON shape matches composer.FieldDiff exactly,
// so callers reading or writing JSON across the boundary need no change.
type PresetMatch struct {
	// PresetKey identifies the candidate preset module. Wire format matches
	// composer.ComponentKey (which is type ComponentKey string).
	PresetKey string `json:"preset_key,omitempty"`
	// Confidence is a 0.0-1.0 score from the matcher.
	Confidence float64 `json:"confidence,omitempty"`
	// MovedBlocks are the proposed `moved {}` blocks for promotion.
	MovedBlocks []MovedBlock `json:"moved_blocks,omitempty"`
	// BlockingDeltas are attributes that would have to change to fit the
	// preset shape. JSON shape matches composer.FieldDiff.
	BlockingDeltas []FieldDelta `json:"blocking_deltas,omitempty"`
}

// FieldDelta is a per-attribute before/after pair for graduation diffs. Its
// JSON shape matches composer.FieldDiff so consumers that already read those
// fields by name see no change.
type FieldDelta struct {
	Field string `json:"field"`
	From  string `json:"from"`
	To    string `json:"to"`
}

// MovedBlock is the minimal shape of a Terraform `moved {}` block: a from /
// to address pair. Declared locally because pkg/composer does not yet expose
// an equivalent type (only an unexported test helper). When #147 lands the
// composer-side emission, it can promote this to pkg/composer if useful.
type MovedBlock struct {
	From string `json:"from"`
	To   string `json:"to"`
}
