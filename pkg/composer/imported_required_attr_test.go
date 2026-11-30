package composer

import (
	"encoding/json"
	"testing"

	"github.com/luthersystems/insideout-terraform-presets/pkg/composer/imported"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestValidateImportedEmitReadiness_MissingRequiredAttr_Lambda locks the
// fix for bugs 2 & 3 from reliable #1621 / staging session
// sess_v2_CnqUJ6NRJnLC: the imported aws_lambda_function had Attrs=null
// (Cloud Control enrichment captured nothing), so the composed resource
// block was missing the REQUIRED `role` and `function_name` arguments
// and `terraform plan` failed with "Missing required arguments". The
// validator must surface this as a blocking
// imported_resource_missing_required_attr issue at compose time, naming
// the exact missing keys, rather than letting the malformed HCL reach
// terraform plan.
func TestValidateImportedEmitReadiness_MissingRequiredAttr_Lambda(t *testing.T) {
	t.Parallel()
	ir := imported.ImportedResource{
		Identity: imported.ResourceIdentity{
			Cloud:    "aws",
			Type:     "aws_lambda_function",
			Address:  "aws_lambda_function.io_lambdaa0ca",
			ImportID: "io-cnquj6nrjnlc-prod-luthersystems-insideout-lambda-lambdaa0ca",
		},
		Tier: imported.TierImportedFlat,
		// Attrs deliberately nil — mirrors the production payload where
		// discovery returned nothing for the Lambda.
	}
	issues := ValidateImportedEmitReadiness("aws", []imported.ImportedResource{ir})
	require.Equal(t, 1, countCode(issues, "imported_resource_missing_required_attr"),
		"expected exactly one missing-required-attr issue, got: %v", issueCodes(issues))

	var found ValidationIssue
	for _, i := range issues {
		if i.Code == "imported_resource_missing_required_attr" {
			found = i
		}
	}
	// The reason must name BOTH missing required arguments so the
	// operator/agent gets an actionable error.
	assert.Contains(t, found.Reason, "function_name")
	assert.Contains(t, found.Reason, "role")
	assert.Equal(t, "imported.aws_lambda_function.io_lambdaa0ca", found.Field)
}

// TestValidateImportedEmitReadiness_MissingRequiredAttr_IAMPolicy locks bug
// 2: an aws_iam_policy whose discovery payload omits the required
// `policy` argument (the pre-fix behavior — CFN's PolicyDocument was
// never renamed to `policy`) must be flagged.
func TestValidateImportedEmitReadiness_MissingRequiredAttr_IAMPolicy(t *testing.T) {
	t.Parallel()
	ir := imported.ImportedResource{
		Identity: imported.ResourceIdentity{
			Cloud:    "aws",
			Type:     "aws_iam_policy",
			Address:  "aws_iam_policy.example",
			ImportID: "arn:aws:iam::123456789012:policy/example",
		},
		Tier: imported.TierImportedFlat,
		// Only path + description — `policy` (Required) absent. Verbatim
		// shape of the broken production payload.
		Attrs: []byte(`{"path":{"literal":"/"},"description":{"literal":"x"}}`),
	}
	issues := ValidateImportedEmitReadiness("aws", []imported.ImportedResource{ir})
	require.Equal(t, 1, countCode(issues, "imported_resource_missing_required_attr"),
		"expected one missing-required-attr issue, got: %v", issueCodes(issues))
	for _, i := range issues {
		if i.Code == "imported_resource_missing_required_attr" {
			assert.Contains(t, i.Reason, "policy")
		}
	}
}

// TestValidateImportedEmitReadiness_RequiredAttrPresent asserts NO
// missing-required issue is raised when the discovery payload carries
// every required argument — the post-fix happy path.
func TestValidateImportedEmitReadiness_RequiredAttrPresent(t *testing.T) {
	t.Parallel()
	lambda := imported.ImportedResource{
		Identity: imported.ResourceIdentity{
			Cloud:    "aws",
			Type:     "aws_lambda_function",
			Address:  "aws_lambda_function.ok",
			ImportID: "ok-fn",
		},
		Tier: imported.TierImportedFlat,
		Attrs: []byte(`{
			"function_name":{"literal":"ok-fn"},
			"role":{"literal":"arn:aws:iam::123456789012:role/ok"},
			"runtime":{"literal":"go1.x"}
		}`),
	}
	policy := imported.ImportedResource{
		Identity: imported.ResourceIdentity{
			Cloud:    "aws",
			Type:     "aws_iam_policy",
			Address:  "aws_iam_policy.ok",
			ImportID: "arn:aws:iam::123456789012:policy/ok",
		},
		Tier: imported.TierImportedFlat,
		Attrs: []byte(`{
			"path":{"literal":"/"},
			"policy":{"literal":"{}"}
		}`),
	}
	issues := ValidateImportedEmitReadiness("aws", []imported.ImportedResource{lambda, policy})
	assert.Equal(t, 0, countCode(issues, "imported_resource_missing_required_attr"),
		"no missing-required issue expected, got: %v", issueCodes(issues))
}

// TestValidateImportedEmitReadiness_RemovedBlockExempt asserts a
// removal-pending resource (emitted as a `removed {}` block, no resource
// body) is NOT subjected to the required-argument check — a removed
// block carries no arguments to be missing.
func TestValidateImportedEmitReadiness_RemovedBlockExempt(t *testing.T) {
	t.Parallel()
	ir := imported.ImportedResource{
		Identity: imported.ResourceIdentity{
			Cloud:    "aws",
			Type:     "aws_lambda_function",
			Address:  "aws_lambda_function.gone",
			ImportID: "gone-fn",
		},
		Tier:        imported.TierImportedMissing,
		Remediation: imported.ActionRemoveFromInsideOut,
	}
	issues := ValidateImportedEmitReadiness("aws", []imported.ImportedResource{ir})
	assert.Equal(t, 0, countCode(issues, "imported_resource_missing_required_attr"),
		"removed-block resources are exempt, got: %v", issueCodes(issues))
}

// TestValidateImportedResources_DoesNotFlagMissingRequired locks the
// separation of concerns the discovery pipeline depends on: the
// structural validator ValidateImportedResources runs on the
// INTERMEDIATE discovery manifest (resources still being enriched by
// dep-chase / drift-fix / Cloud Control passes), so it must NOT raise
// imported_resource_missing_required_attr — that emit-readiness check
// belongs to ValidateImportedEmitReadiness. Regressing this conflates
// "manifest snapshot" with "ready to emit" and breaks the
// cmd/insideout-import manifest writer.
func TestValidateImportedResources_DoesNotFlagMissingRequired(t *testing.T) {
	t.Parallel()
	// A perfectly valid mid-pipeline snapshot: no typed Attrs yet.
	ir := imported.ImportedResource{
		Identity: imported.ResourceIdentity{
			Cloud:    "aws",
			Type:     "aws_lambda_function",
			Address:  "aws_lambda_function.midpipeline",
			ImportID: "midpipeline-fn",
		},
		Tier: imported.TierImportedFlat,
	}
	issues := ValidateImportedResources("aws", []imported.ImportedResource{ir})
	assert.Equal(t, 0, countCode(issues, "imported_resource_missing_required_attr"),
		"manifest-path validator must not flag missing-required, got: %v", issueCodes(issues))
}

// TestMissingRequiredAttrs_UnregisteredTypeFailOpen asserts the helper
// is fail-open for types with no registered generated schema — a type
// with no typed model must not trip the check.
func TestMissingRequiredAttrs_UnregisteredTypeFailOpen(t *testing.T) {
	t.Parallel()
	ir := imported.ImportedResource{
		Identity: imported.ResourceIdentity{
			Cloud:    "aws",
			Type:     "aws_totally_made_up_type",
			Address:  "aws_totally_made_up_type.x",
			ImportID: "x",
		},
		Tier: imported.TierImportedFlat,
	}
	assert.Nil(t, missingRequiredAttrs(ir),
		"unregistered type must fail-open (nil missing list)")
}

// TestValidateImportedEmitReadiness_LegacyAttributesOnly pins that a row
// stored before #921 with only the legacy "attributes" key is flagged at
// compose time instead of being emitted with an empty body, and that a row
// with typed "attrs" (with or without the legacy key) is not.
func TestValidateImportedEmitReadiness_LegacyAttributesOnly(t *testing.T) {
	t.Parallel()
	const id = `"identity":{"cloud":"aws","type":"aws_sqs_queue","address":"aws_sqs_queue.q","import_id":"https://sqs/q"},"tier":"ImportedFlat"`
	decode := func(t *testing.T, doc string) imported.ImportedResource {
		t.Helper()
		var ir imported.ImportedResource
		require.NoError(t, json.Unmarshal([]byte(doc), &ir))
		return ir
	}
	t.Run("legacy only is flagged", func(t *testing.T) {
		t.Parallel()
		ir := decode(t, `{`+id+`,"attributes":{"name":"q"}}`)
		require.True(t, ir.HasLegacyAttributesOnly())
		issues := ValidateImportedEmitReadiness("aws", []imported.ImportedResource{ir})
		require.Equal(t, 1, countCode(issues, CodeImportedLegacyAttributes), "issues: %v", issueCodes(issues))
		for _, is := range issues {
			if is.Code == CodeImportedLegacyAttributes {
				assert.Equal(t, "imported.aws_sqs_queue.q", is.Field)
				assert.Contains(t, is.Suggestion, "attrs-backfill")
			}
		}
	})
	for name, doc := range map[string]string{
		"attributes and attrs": `{` + id + `,"attributes":{"name":"q"},"attrs":{"name":{"literal":"q"}}}`,
		"attrs only":           `{` + id + `,"attrs":{"name":{"literal":"q"}}}`,
	} {
		t.Run(name+" is not flagged", func(t *testing.T) {
			t.Parallel()
			ir := decode(t, doc)
			issues := ValidateImportedEmitReadiness("aws", []imported.ImportedResource{ir})
			assert.Equal(t, 0, countCode(issues, CodeImportedLegacyAttributes), "issues: %v", issueCodes(issues))
		})
	}
}

// TestValidateImportedEmitReadiness_NoDesiredState pins that an
// emit-eligible resource with empty Attrs, or of a type with no typed
// model, is flagged instead of failing open, and that a removal-pending
// resource (no resource body) and one with Attrs are not.
func TestValidateImportedEmitReadiness_NoDesiredState(t *testing.T) {
	t.Parallel()
	mk := func(tfType, attrs string) imported.ImportedResource {
		return imported.ImportedResource{
			Identity: imported.ResourceIdentity{Cloud: "aws", Type: tfType, Address: tfType + ".r", ImportID: "r"},
			Tier:     imported.TierImportedFlat,
			Attrs:    []byte(attrs),
		}
	}
	removed := mk("aws_sqs_queue", "")
	removed.Tier = imported.TierImportedMissing
	removed.Remediation = imported.ActionRemoveFromInsideOut
	cases := []struct {
		name string
		ir   imported.ImportedResource
		want int
	}{
		{"empty attrs", mk("aws_sqs_queue", ""), 1},
		{"null attrs", mk("aws_sqs_queue", "null"), 1},
		{"empty object", mk("aws_sqs_queue", "{}"), 1},
		{"no typed model", mk("aws_totally_made_up_type", `{"name":{"literal":"r"}}`), 1},
		{"typed attrs", mk("aws_sqs_queue", `{"name":{"literal":"r"}}`), 0},
		{"removed block", removed, 0},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			issues := ValidateImportedEmitReadiness("aws", []imported.ImportedResource{tc.ir})
			assert.Equal(t, tc.want, countCode(issues, CodeImportedNoDesiredState), "issues: %v", issueCodes(issues))
		})
	}
}
