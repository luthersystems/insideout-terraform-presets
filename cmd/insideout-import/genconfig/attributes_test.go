package genconfig

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/luthersystems/insideout-terraform-presets/pkg/composer/imported"
)

// TestExtractAttributes_JSONEncodeTypedAttrs pins the typed side of #652
// for the IAM JSON-string attributes, which terraform plan
// -generate-config-out renders as jsonencode({...}) calls. Typed Attrs keep
// the call as an expression, which the composer emits unquoted, so
// terraform evaluates it.
// The resource Type is empty here, as in some callers, so the type comes
// from the block label.
func TestExtractAttributes_JSONEncodeTypedAttrs(t *testing.T) {
	t.Parallel()
	in := []byte(`resource "aws_iam_policy" "p" {
  name = "alpha"
  policy = jsonencode({
    Version = "2012-10-17"
  })
}
resource "aws_iam_role" "r" {
  name = "alpha"
  assume_role_policy = jsonencode({
    Version = "2012-10-17"
    Statement = [{
      Effect    = "Allow"
      Principal = { Service = "lambda.amazonaws.com" }
      Action    = "sts:AssumeRole"
    }]
  })
}
`)
	out, err := extractAttributes(in, []imported.ImportedResource{
		{Identity: imported.ResourceIdentity{Address: "aws_iam_policy.p"}},
		{Identity: imported.ResourceIdentity{Address: "aws_iam_role.r"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	for i, key := range []string{"policy", "assume_role_policy"} {
		var typed map[string]map[string]any
		if err := json.Unmarshal(out[i].Attrs, &typed); err != nil {
			t.Fatalf("%s: Attrs should decode as typed JSON: %v\n%s", key, err, out[i].Attrs)
		}
		expr, ok := typed[key]["expr"].(string)
		if !ok || !strings.HasPrefix(expr, "jsonencode(") {
			t.Errorf("%s: typed Attrs should keep the jsonencode() call as an expression; got %v", key, typed[key])
		}
	}
}

func TestExtractAttributes_ScalarTypes(t *testing.T) {
	t.Parallel()
	in := []byte(`resource "aws_sqs_queue" "x" {
  name                       = "alpha"
  delay_seconds              = 30
  fifo_queue                 = true
  message_retention_seconds  = 86400
}
`)
	out, err := extractAttributes(in, []imported.ImportedResource{
		{Identity: imported.ResourceIdentity{Type: "aws_sqs_queue", Address: "aws_sqs_queue.x"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(out) != 1 {
		t.Fatalf("got %d, want 1", len(out))
	}

	var typed map[string]map[string]any
	if err := json.Unmarshal(out[0].Attrs, &typed); err != nil {
		t.Fatalf("Attrs should decode as typed JSON: %v\n%s", err, out[0].Attrs)
	}
	if typed["name"]["literal"] != "alpha" {
		t.Errorf("typed Attrs name literal = %v, want alpha", typed["name"]["literal"])
	}
	if typed["fifo_queue"]["literal"] != true {
		t.Errorf("typed Attrs fifo_queue literal = %v, want true", typed["fifo_queue"]["literal"])
	}
	if typed["delay_seconds"]["literal"] != float64(30) {
		t.Errorf("typed Attrs delay_seconds literal = %v, want 30", typed["delay_seconds"]["literal"])
	}
	if typed["message_retention_seconds"]["literal"] != float64(86400) {
		t.Errorf("typed Attrs message_retention_seconds literal = %v, want 86400", typed["message_retention_seconds"]["literal"])
	}
	if len(typed) != 4 {
		t.Errorf("typed Attrs len=%d, want 4 (all fixture attrs decoded)\n%s", len(typed), out[0].Attrs)
	}
}

// TestExtractAttributes_PreservesRefAsSource pins the contract for
// non-literal expressions: a reference like aws_kms_key.foo.arn cannot be
// JSON-decoded, so it must be stored as the source text. A mutation that
// drops these would erase the cross-ref work that crossref.go just did.
func TestExtractAttributes_PreservesRefAsSource(t *testing.T) {
	t.Parallel()
	in := []byte(`resource "aws_secretsmanager_secret" "x" {
  name        = "alpha"
  kms_key_id  = aws_kms_key.foo.arn
}
`)
	out, err := extractAttributes(in, []imported.ImportedResource{
		{Identity: imported.ResourceIdentity{Type: "aws_secretsmanager_secret", Address: "aws_secretsmanager_secret.x"}},
	})
	if err != nil {
		t.Fatal(err)
	}

	var typed map[string]map[string]any
	if err := json.Unmarshal(out[0].Attrs, &typed); err != nil {
		t.Fatalf("Attrs should decode as typed JSON: %v\n%s", err, out[0].Attrs)
	}
	if typed["kms_key_id"]["expr"] != "aws_kms_key.foo.arn" {
		t.Errorf("typed Attrs kms_key_id expr = %v, want aws_kms_key.foo.arn", typed["kms_key_id"]["expr"])
	}
}

// TestExtractAttributes_UnmatchedAddressPreservesExisting pins the
// safety contract: a manifest entry whose address doesn't appear in the
// generated HCL keeps its existing Attrs. A mutation that always blanks
// Attrs would silently drop hand-edits between runs.
func TestExtractAttributes_UnmatchedAddressPreservesExisting(t *testing.T) {
	t.Parallel()
	preserve := imported.ImportedResource{
		Identity: imported.ResourceIdentity{Address: "aws_sqs_queue.notinhcl"},
		Attrs:    json.RawMessage(`{"name":{"literal":"preserved"}}`),
	}
	out, err := extractAttributes([]byte(`# empty file`), []imported.ImportedResource{preserve})
	if err != nil {
		t.Fatal(err)
	}
	if string(out[0].Attrs) != string(preserve.Attrs) {
		t.Errorf("Attrs for unmatched address must be preserved; got %s", out[0].Attrs)
	}
}

// TestExtractAttributes_UnmodeledTypeGetsNoDesiredState pins that a type
// with no typed model gets no desired state: ImportedResource has no untyped
// attribute bag since #921, so there is nowhere to put it.
// reportUntypedAttrs warns about such a resource (TestReportUntypedAttrs).
func TestExtractAttributes_UnmodeledTypeGetsNoDesiredState(t *testing.T) {
	t.Parallel()
	in := []byte(`resource "aws_unmodeled_thing" "x" {
  tags_keys  = ["a", "b", "c"]
  kms_key_id = aws_kms_key.foo.arn
}
`)
	out, err := extractAttributes(in, []imported.ImportedResource{
		{Identity: imported.ResourceIdentity{Type: "aws_unmodeled_thing", Address: "aws_unmodeled_thing.x"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(out[0].Attrs) != 0 {
		t.Errorf("a type with no model cannot have typed Attrs; got %s", out[0].Attrs)
	}
}

// TestExtractAttributes_ReturnedSliceIsCopy pins that mutations to the
// returned Resources don't bleed into the caller's slice. The pipeline
// re-emits the manifest right after, so accidentally mutating the input
// would break determinism across re-runs of writeManifest.
func TestExtractAttributes_ReturnedSliceIsCopy(t *testing.T) {
	t.Parallel()
	input := []imported.ImportedResource{
		{Identity: imported.ResourceIdentity{Address: "aws_sqs_queue.x"}},
	}
	out, err := extractAttributes([]byte(`resource "aws_sqs_queue" "x" { name = "alpha" }`), input)
	if err != nil {
		t.Fatal(err)
	}
	if input[0].Attrs != nil {
		t.Errorf("input slice was mutated; out and input must not alias")
	}
	if out[0].Attrs == nil {
		t.Errorf("output slice missing typed Attrs")
	}
}

// TestReportUntypedAttrs pins that an attribute or block in generated.tf the
// typed model has no field for is reported, and that a resource whose type
// has no model gets one warning, so no value is dropped silently (#921).
func TestReportUntypedAttrs(t *testing.T) {
	t.Parallel()
	in := []byte(`resource "aws_sqs_queue" "x" {
  name          = "alpha"
  not_in_model  = "dropped"
  timeouts {
    create  = "5m"
    unknown = "dropped"
  }
  mystery_block {
    a = 1
  }
}
resource "aws_unmodeled_thing" "y" {
  anything = 1
}
`)
	var buf strings.Builder
	reportUntypedAttrs(&buf, in, []imported.ImportedResource{
		{Identity: imported.ResourceIdentity{Type: "aws_sqs_queue", Address: "aws_sqs_queue.x"}},
		{Identity: imported.ResourceIdentity{Type: "aws_unmodeled_thing", Address: "aws_unmodeled_thing.y"}},
	})
	got := buf.String()
	for _, want := range []string{"aws_sqs_queue.x: not_in_model", "aws_sqs_queue.x: timeouts.unknown", "aws_sqs_queue.x: mystery_block"} {
		if !strings.Contains(got, want) {
			t.Errorf("report missing %q:\n%s", want, got)
		}
	}
	for _, unwanted := range []string{"name", "timeouts.create"} {
		if strings.Contains(got, ": "+unwanted+" is in generated.tf") {
			t.Errorf("report should not name %q:\n%s", unwanted, got)
		}
	}
	if !strings.Contains(got, "aws_unmodeled_thing.y: aws_unmodeled_thing has no typed model") {
		t.Errorf("report should warn once about the unmodeled type:\n%s", got)
	}
	if strings.Contains(got, "aws_unmodeled_thing.y: anything") {
		t.Errorf("report should not list the unmodeled type's attributes:\n%s", got)
	}
}
