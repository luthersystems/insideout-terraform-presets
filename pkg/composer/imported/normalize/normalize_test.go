package normalize

import (
	"reflect"
	"regexp"
	"strings"
	"testing"

	"github.com/luthersystems/insideout-terraform-presets/pkg/composer/imported"
)

// TestLambdaIgnoreChangesUsesCanonicalList pins imported.LambdaIgnoreChangesAttrs'
// contract: the genconfig fixup and the composer's imported.tf emitter
// must pin the identical lifecycle.ignore_changes set, or a Lambda
// import breaks (#652). They cannot drift only because both read the
// one shared list — a future edit re-introducing a local override here
// is caught by this test.
func TestLambdaIgnoreChangesUsesCanonicalList(t *testing.T) {
	t.Parallel()
	if !reflect.DeepEqual(lambdaIgnoreChanges, imported.LambdaIgnoreChangesAttrs) {
		t.Errorf("genconfig lambdaIgnoreChanges %v must equal the shared imported.LambdaIgnoreChangesAttrs %v",
			lambdaIgnoreChanges, imported.LambdaIgnoreChangesAttrs)
	}
}

// TestFixupLambda_PinsPublish pins #967 (b) on the genconfig path:
// generate-config-out emits `publish = null` for an imported Lambda, and
// the provider plans `publish: null -> false` because its import never
// sets publish in state. The fixup must pin publish under
// ignore_changes; rewriting the null to false would not help, since the
// plan diffs against the null in state, not the config.
func TestFixupLambda_PinsPublish(t *testing.T) {
	t.Parallel()
	in := []byte(`resource "aws_lambda_function" "fn" {
  function_name = "alpha"
  role          = "arn:aws:iam::123456789012:role/r"
  handler       = "index.handler"
  runtime       = "python3.12"
  publish       = null
  publish_to    = null
}
`)
	out, err := applyResourceTypeFixups(in)
	if err != nil {
		t.Fatal(err)
	}
	got := string(out)
	m := regexp.MustCompile(`ignore_changes\s*=\s*\[([^\]]*)\]`).FindStringSubmatch(got)
	if m == nil {
		t.Fatalf("lifecycle.ignore_changes not added\n--- got ---\n%s", got)
	}
	if !regexp.MustCompile(`\bpublish\b`).MatchString(m[1]) {
		t.Errorf("ignore_changes must pin publish\n--- got ---\n%s", got)
	}
	if regexp.MustCompile(`\bpublish_to\b`).MatchString(m[1]) {
		t.Errorf("publish_to has no provider default, so null plans clean; it must not be pinned\n--- got ---\n%s", got)
	}
}

// TestFixupLambda_NullSourceAttrsTreatedAsMissing pins the real-world
// shape live AWS produces: terraform plan -generate-config-out emits
// `filename = null`, `image_uri = null`, `s3_bucket = null` for an
// imported Lambda (the attrs exist in the schema but carry no value at
// import time). The fixup must treat null-valued attributes as missing
// and inject a placeholder anyway. A naive `body.GetAttribute(name) != nil`
// check passes here even though no usable source is present — so this
// test is the one that pins the difference.
func TestFixupLambda_NullSourceAttrsTreatedAsMissing(t *testing.T) {
	t.Parallel()
	in := []byte(`resource "aws_lambda_function" "fn" {
  function_name = "alpha"
  role          = "arn:aws:iam::123456789012:role/r"
  handler       = "index.handler"
  runtime       = "nodejs20.x"
  filename      = null
  image_uri     = null
  s3_bucket     = null
}
`)
	out, err := applyResourceTypeFixups(in)
	if err != nil {
		t.Fatal(err)
	}
	got := string(out)
	if !regexp.MustCompile(`(?m)^\s*filename\s*=\s*"lambda_placeholder\.zip"`).MatchString(got) {
		t.Errorf("null-valued source attrs must be treated as missing; placeholder must be injected\n--- got ---\n%s", got)
	}
}

// TestFixupLambda_NoSourceInjectsPlaceholderAndIgnore pins the contract:
// when generate-config-out produced a Lambda block missing all three
// AtLeastOneOf source attrs, the fixup injects `filename =
// "lambda_placeholder.zip"` and a `lifecycle { ignore_changes = [...] }`
// block covering every source-shaped attribute. Without both halves of
// this fix, terraform validate fails for every imported Lambda — the
// real-world live-smoke regression that motivated this code.
func TestFixupLambda_NoSourceInjectsPlaceholderAndIgnore(t *testing.T) {
	t.Parallel()
	in := []byte(`resource "aws_lambda_function" "fn" {
  function_name = "alpha"
  role          = "arn:aws:iam::123456789012:role/r"
  handler       = "index.handler"
  runtime       = "nodejs20.x"
}
`)
	out, err := applyResourceTypeFixups(in)
	if err != nil {
		t.Fatal(err)
	}
	got := string(out)
	if !regexp.MustCompile(`(?m)^\s*filename\s*=\s*"lambda_placeholder\.zip"`).MatchString(got) {
		t.Errorf("placeholder filename not injected\n--- got ---\n%s", got)
	}
	if !strings.Contains(got, "lifecycle") || !strings.Contains(got, "ignore_changes") {
		t.Errorf("lifecycle.ignore_changes block not added\n--- got ---\n%s", got)
	}
	for _, want := range lambdaIgnoreChanges {
		if !strings.Contains(got, want) {
			t.Errorf("ignore_changes missing %q\n--- got ---\n%s", want, got)
		}
	}
}

// TestFixupLambda_ExistingFilenameNotOverwritten pins a friendly-fire
// guard: if the operator (or a future generate-config-out) does emit
// `filename`, the fixup must not clobber it — only the ignore_changes
// pin gets added. Otherwise an apply against the stack would re-upload
// whatever the placeholder points at, defeating the purpose.
func TestFixupLambda_ExistingFilenameNotOverwritten(t *testing.T) {
	t.Parallel()
	in := []byte(`resource "aws_lambda_function" "fn" {
  function_name = "alpha"
  role          = "arn:aws:iam::123456789012:role/r"
  handler       = "index.handler"
  runtime       = "nodejs20.x"
  filename      = "real_code.zip"
}
`)
	out, err := applyResourceTypeFixups(in)
	if err != nil {
		t.Fatal(err)
	}
	got := string(out)
	if !regexp.MustCompile(`(?m)^\s*filename\s*=\s*"real_code\.zip"`).MatchString(got) {
		t.Errorf("operator-supplied filename was clobbered\n--- got ---\n%s", got)
	}
	if strings.Contains(got, "lambda_placeholder.zip") {
		t.Errorf("placeholder injected over existing filename\n--- got ---\n%s", got)
	}
	if !strings.Contains(got, "ignore_changes") {
		t.Errorf("ignore_changes pin missing\n--- got ---\n%s", got)
	}
}

// TestFixupLambda_ImageURIAlsoSatisfiesSource pins symmetry with
// container-Lambda: the AtLeastOneOf gate is satisfied by any of
// {filename, image_uri, s3_bucket}, so a Lambda already declaring
// image_uri must NOT have a placeholder filename injected.
func TestFixupLambda_ImageURIAlsoSatisfiesSource(t *testing.T) {
	t.Parallel()
	in := []byte(`resource "aws_lambda_function" "fn" {
  function_name = "alpha"
  role          = "arn:aws:iam::123456789012:role/r"
  package_type  = "Image"
  image_uri     = "123.dkr.ecr.us-east-1.amazonaws.com/foo:latest"
}
`)
	out, err := applyResourceTypeFixups(in)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(out), "lambda_placeholder.zip") {
		t.Errorf("image_uri Lambda must not get a filename placeholder\n--- got ---\n%s", out)
	}
}

// TestFixupLambda_NonLambdaResourceUntouched pins isolation: the fixup
// table is keyed by resource type, so an unrelated resource block must
// pass through unchanged. A mutation that broadened the fixup to "every
// resource type" would corrupt these blocks.
func TestFixupLambda_NonLambdaResourceUntouched(t *testing.T) {
	t.Parallel()
	in := []byte(`resource "aws_sqs_queue" "x" { name = "alpha" }
`)
	out, err := applyResourceTypeFixups(in)
	if err != nil {
		t.Fatal(err)
	}
	got := string(out)
	if strings.Contains(got, "lifecycle") {
		t.Errorf("non-Lambda resource must not get a lifecycle block from Lambda fixup\n--- got ---\n%s", got)
	}
	if strings.Contains(got, "lambda_placeholder.zip") {
		t.Errorf("non-Lambda resource must not get a Lambda placeholder\n--- got ---\n%s", got)
	}
}

func TestFixupCognito_DropsLegacyVerificationFieldsWhenTemplatePresent(t *testing.T) {
	t.Parallel()
	in := []byte(`resource "aws_cognito_user_pool" "pool" {
  email_verification_message = "Your verification code is {####}"
  email_verification_subject = "alpha verification code"
  name                       = "alpha"

  verification_message_template {
    default_email_option = "CONFIRM_WITH_CODE"
    email_message        = "Your verification code is {####}"
    email_subject        = "alpha verification code"
  }
}
`)
	out, err := applyResourceTypeFixups(in)
	if err != nil {
		t.Fatal(err)
	}
	got := string(out)
	if strings.Contains(got, "email_verification_message") {
		t.Errorf("legacy email_verification_message must be dropped when template carries email_message\n--- got ---\n%s", got)
	}
	if strings.Contains(got, "email_verification_subject") {
		t.Errorf("legacy email_verification_subject must be dropped when template carries email_subject\n--- got ---\n%s", got)
	}
	if !strings.Contains(got, "verification_message_template") {
		t.Errorf("verification_message_template must be preserved\n--- got ---\n%s", got)
	}
}

// TestFixupKMS_RotationPeriodZeroDropped pins the LocalStack 4.x
// fidelity workaround for #272: DescribeKey returns
// rotation_period_in_days=0 for keys without rotation enabled, but the
// AWS provider's validator rejects 0 (range 90-2560). Real AWS leaves
// the field absent, so the fixup normalizes LocalStack output to the
// AWS-shaped output that schema cleanup is built around.
func TestFixupKMS_RotationPeriodZeroDropped(t *testing.T) {
	t.Parallel()
	in := []byte(`resource "aws_kms_key" "main" {
  description             = "x"
  rotation_period_in_days = 0
}
`)
	out, err := applyResourceTypeFixups(in)
	if err != nil {
		t.Fatal(err)
	}
	got := string(out)
	if strings.Contains(got, "rotation_period_in_days") {
		t.Errorf("rotation_period_in_days = 0 must be dropped\n--- got ---\n%s", got)
	}
}

// TestFixupKMS_RotationPeriodNonZeroPreserved pins conservative scope:
// real AWS returning a meaningful 365-day rotation must NOT have its
// value silently dropped. Only the literal 0 from LocalStack triggers
// the fixup.
//
// Table-driven so the carve-outs documented on isAttrLiteralZero
// ("does NOT match `0.0`, `00`, or any computed expression") are
// pinned by tests, not just docstrings. A mutation broadening the
// trigger to `strings.HasPrefix(s, "0")` or `== "00"` would now fail
// these cases.
func TestFixupKMS_RotationPeriodNonZeroPreserved(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name, value string
	}{
		{name: "real AWS value", value: "365"},
		{name: "minimum valid", value: "90"},
		{name: "maximum valid", value: "2560"},
		{name: "leading-zero literal (carve-out: not the LocalStack shape)", value: "00"},
		{name: "float-zero literal (carve-out: not the LocalStack shape)", value: "0.0"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			in := []byte(`resource "aws_kms_key" "main" {
  description             = "x"
  rotation_period_in_days = ` + tc.value + `
}
`)
			out, err := applyResourceTypeFixups(in)
			if err != nil {
				t.Fatal(err)
			}
			got := string(out)
			pat := `rotation_period_in_days\s*=\s*` + regexp.QuoteMeta(tc.value)
			if !regexp.MustCompile(pat).MatchString(got) {
				t.Errorf("value %q must be preserved (only literal `0` is dropped)\n--- got ---\n%s", tc.value, got)
			}
		})
	}
}

// TestFixupDynamoDB_PITRRecoveryPeriodZeroDropped is the DynamoDB twin
// of the KMS rotation fixup — same LocalStack 4.x quirk, different
// resource type. Validator range is 1-35; LocalStack returns 0 when
// PITR is disabled.
func TestFixupDynamoDB_PITRRecoveryPeriodZeroDropped(t *testing.T) {
	t.Parallel()
	in := []byte(`resource "aws_dynamodb_table" "main" {
  name = "x"
  point_in_time_recovery {
    enabled                 = false
    recovery_period_in_days = 0
  }
}
`)
	out, err := applyResourceTypeFixups(in)
	if err != nil {
		t.Fatal(err)
	}
	got := string(out)
	if strings.Contains(got, "recovery_period_in_days") {
		t.Errorf("recovery_period_in_days = 0 must be dropped from point_in_time_recovery block\n--- got ---\n%s", got)
	}
	// The enclosing block must remain so other PITR fields (enabled)
	// stay intact.
	if !strings.Contains(got, "point_in_time_recovery {") {
		t.Errorf("point_in_time_recovery block must not be removed wholesale\n--- got ---\n%s", got)
	}
}

// TestFixupDynamoDB_PITRRecoveryPeriodNonZeroPreserved is the symmetric
// non-zero case — a real PITR window must reach the emitted HCL
// untouched. Table-driven to also pin the literal-zero carve-outs
// documented on isAttrLiteralZero.
func TestFixupDynamoDB_PITRRecoveryPeriodNonZeroPreserved(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name, value string
	}{
		{name: "real AWS value", value: "14"},
		{name: "minimum valid", value: "1"},
		{name: "maximum valid", value: "35"},
		{name: "leading-zero literal (carve-out)", value: "00"},
		{name: "float-zero literal (carve-out)", value: "0.0"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			in := []byte(`resource "aws_dynamodb_table" "main" {
  name = "x"
  point_in_time_recovery {
    enabled                 = true
    recovery_period_in_days = ` + tc.value + `
  }
}
`)
			out, err := applyResourceTypeFixups(in)
			if err != nil {
				t.Fatal(err)
			}
			got := string(out)
			pat := `recovery_period_in_days\s*=\s*` + regexp.QuoteMeta(tc.value)
			if !regexp.MustCompile(pat).MatchString(got) {
				t.Errorf("value %q must be preserved (only literal `0` is dropped)\n--- got ---\n%s", tc.value, got)
			}
		})
	}
}

// TestFixupDynamoDB_NoPITRBlockNoOp pins the canonical real-AWS shape:
// when point_in_time_recovery isn't even present, the fixup must be a
// pure no-op. A mutation that "helpfully" injected a PITR block or
// touched other sub-blocks would fail this.
func TestFixupDynamoDB_NoPITRBlockNoOp(t *testing.T) {
	t.Parallel()
	in := []byte(`resource "aws_dynamodb_table" "main" {
  name     = "x"
  hash_key = "id"

  attribute {
    name = "id"
    type = "S"
  }
}
`)
	out, err := applyResourceTypeFixups(in)
	if err != nil {
		t.Fatal(err)
	}
	if string(out) != string(in) {
		t.Errorf("absent point_in_time_recovery must yield identical output\n--- in ---\n%s\n--- out ---\n%s", in, out)
	}
}

// TestFixupDynamoDB_PITRBlockPresentAttrAbsentNoOp pins that a PITR
// block carrying only `enabled = false` (no recovery_period_in_days)
// is also a no-op. A mutation that always added or removed
// recovery_period_in_days regardless of presence would fail.
func TestFixupDynamoDB_PITRBlockPresentAttrAbsentNoOp(t *testing.T) {
	t.Parallel()
	in := []byte(`resource "aws_dynamodb_table" "main" {
  name = "x"
  point_in_time_recovery {
    enabled = false
  }
}
`)
	out, err := applyResourceTypeFixups(in)
	if err != nil {
		t.Fatal(err)
	}
	got := string(out)
	if !regexp.MustCompile(`(?m)^\s*enabled\s*=\s*false`).MatchString(got) {
		t.Errorf("enabled=false must be preserved\n--- got ---\n%s", got)
	}
	if regexp.MustCompile(`recovery_period_in_days`).MatchString(got) {
		t.Errorf("absent recovery_period_in_days must NOT appear after fixup\n--- got ---\n%s", got)
	}
}

// TestFixupDynamoDB_MultiplePITRBlocksAllZerosDropped pins iteration:
// if a (hypothetical) DynamoDB resource has multiple
// point_in_time_recovery sub-blocks (Terraform doesn't support this in
// reality, but `terraform plan -generate-config-out` has emitted
// duplicate blocks before for other types), the fixup must process
// all of them — not break after the first match. A mutation
// substituting `break` for `continue` after the inner remove would
// survive single-block tests but fail this.
func TestFixupDynamoDB_MultiplePITRBlocksAllZerosDropped(t *testing.T) {
	t.Parallel()
	in := []byte(`resource "aws_dynamodb_table" "main" {
  name = "x"
  point_in_time_recovery {
    enabled                 = false
    recovery_period_in_days = 0
  }
  point_in_time_recovery {
    enabled                 = false
    recovery_period_in_days = 0
  }
}
`)
	out, err := applyResourceTypeFixups(in)
	if err != nil {
		t.Fatal(err)
	}
	got := string(out)
	if regexp.MustCompile(`recovery_period_in_days`).MatchString(got) {
		t.Errorf("all zero-valued recovery_period_in_days must be dropped, even across multiple PITR blocks\n--- got ---\n%s", got)
	}
}

// TestFixupVPC_IPv6NetmaskOrphanRemoved pins the canonical orphan shape:
// generate-config-out emits both attrs (pool=null, netmask=0) for a
// non-IPAM VPC. The fixup must drop the orphan netmask so the provider's
// `all of ...` validator stops failing. Issue #337.
func TestFixupVPC_IPv6NetmaskOrphanRemoved(t *testing.T) {
	t.Parallel()
	in := []byte(`resource "aws_vpc" "main" {
  cidr_block          = "10.0.0.0/16"
  ipv6_ipam_pool_id   = null
  ipv6_netmask_length = 0
}
`)
	out, err := applyResourceTypeFixups(in)
	if err != nil {
		t.Fatal(err)
	}
	got := string(out)
	if strings.Contains(got, "ipv6_netmask_length") {
		t.Errorf("orphan ipv6_netmask_length must be dropped\n--- got ---\n%s", got)
	}
}

// TestFixupVPC_IPv6NetmaskPreservedWhenPoolSet pins conservative scope:
// a real IPAM-pinned VPC carrying both `ipv6_ipam_pool_id` and a non-zero
// `ipv6_netmask_length` must be left untouched. The fixup only fires on
// the orphan (no pool + zero netmask) shape.
func TestFixupVPC_IPv6NetmaskPreservedWhenPoolSet(t *testing.T) {
	t.Parallel()
	in := []byte(`resource "aws_vpc" "main" {
  cidr_block          = "10.0.0.0/16"
  ipv6_ipam_pool_id   = "ipam-pool-0123456789abcdef0"
  ipv6_netmask_length = 64
}
`)
	out, err := applyResourceTypeFixups(in)
	if err != nil {
		t.Fatal(err)
	}
	got := string(out)
	if !regexp.MustCompile(`ipv6_ipam_pool_id\s*=\s*"ipam-pool-0123456789abcdef0"`).MatchString(got) {
		t.Errorf("ipv6_ipam_pool_id must be preserved when set\n--- got ---\n%s", got)
	}
	if !regexp.MustCompile(`ipv6_netmask_length\s*=\s*64`).MatchString(got) {
		t.Errorf("ipv6_netmask_length=64 must be preserved when pool is set\n--- got ---\n%s", got)
	}
}

// TestFixupVPC_NoOpWhenNeitherSet pins that a VPC block emitted without
// either ipv6_* attribute (the older provider behaviour, or operator-
// hand-edited HCL) is a pure no-op. A mutation that always wrote a stub
// would fail this.
func TestFixupVPC_NoOpWhenNeitherSet(t *testing.T) {
	t.Parallel()
	in := []byte(`resource "aws_vpc" "main" {
  cidr_block = "10.0.0.0/16"
}
`)
	out, err := applyResourceTypeFixups(in)
	if err != nil {
		t.Fatal(err)
	}
	if string(out) != string(in) {
		t.Errorf("no ipv6_* attrs must yield identical output\n--- in ---\n%s\n--- out ---\n%s", in, out)
	}
}

// TestFixupVPC_OtherAttrsUntouched pins isolation within the VPC block:
// the fixup only touches the orphan netmask attribute. Other attrs
// (cidr_block, instance_tenancy, enable_dns_hostnames) flow through
// untouched.
func TestFixupVPC_OtherAttrsUntouched(t *testing.T) {
	t.Parallel()
	in := []byte(`resource "aws_vpc" "main" {
  cidr_block           = "10.0.0.0/16"
  instance_tenancy     = "default"
  enable_dns_hostnames = true
  ipv6_ipam_pool_id    = null
  ipv6_netmask_length  = 0
}
`)
	out, err := applyResourceTypeFixups(in)
	if err != nil {
		t.Fatal(err)
	}
	got := string(out)
	if !regexp.MustCompile(`cidr_block\s*=\s*"10\.0\.0\.0/16"`).MatchString(got) {
		t.Errorf("cidr_block must be preserved\n--- got ---\n%s", got)
	}
	if !regexp.MustCompile(`instance_tenancy\s*=\s*"default"`).MatchString(got) {
		t.Errorf("instance_tenancy must be preserved\n--- got ---\n%s", got)
	}
	if !regexp.MustCompile(`enable_dns_hostnames\s*=\s*true`).MatchString(got) {
		t.Errorf("enable_dns_hostnames must be preserved\n--- got ---\n%s", got)
	}
	if strings.Contains(got, "ipv6_netmask_length") {
		t.Errorf("orphan ipv6_netmask_length must still be dropped\n--- got ---\n%s", got)
	}
}

// TestFixupVPC_OnlyAffectsAWSVPCBlocks pins resource-type isolation: a
// sibling aws_subnet block carrying its own (unrelated) ipv6_*
// attributes must NOT be touched by the VPC fixup. The fixup table is
// keyed by resource type, so a mutation broadening it to "any resource
// with these attrs" would corrupt the subnet block.
func TestFixupVPC_OnlyAffectsAWSVPCBlocks(t *testing.T) {
	t.Parallel()
	in := []byte(`resource "aws_vpc" "main" {
  cidr_block          = "10.0.0.0/16"
  ipv6_ipam_pool_id   = null
  ipv6_netmask_length = 0
}

resource "aws_subnet" "sub" {
  vpc_id              = "vpc-123"
  cidr_block          = "10.0.1.0/24"
  ipv6_netmask_length = 0
}
`)
	out, err := applyResourceTypeFixups(in)
	if err != nil {
		t.Fatal(err)
	}
	got := string(out)
	// VPC's orphan should be dropped...
	if strings.Count(got, "ipv6_netmask_length") != 1 {
		t.Errorf("expected exactly one ipv6_netmask_length remaining (the subnet's), got %d\n--- got ---\n%s",
			strings.Count(got, "ipv6_netmask_length"), got)
	}
	// ...but the subnet block must keep its own ipv6_netmask_length.
	if !regexp.MustCompile(`(?s)resource "aws_subnet"[^}]*ipv6_netmask_length`).MatchString(got) {
		t.Errorf("aws_subnet's ipv6_netmask_length must be preserved (fixup is keyed by aws_vpc)\n--- got ---\n%s", got)
	}
}

// TestFixupLB_DropsSubnetMappingWhenNoIPPinned pins the common ALB
// shape: generate-config-out emits both subnet_mapping (one block per
// subnet) and subnets (the canonical list). When no sub-block carries a
// static IP pin, drop the subnet_mapping blocks. Issue #338.
func TestFixupLB_DropsSubnetMappingWhenNoIPPinned(t *testing.T) {
	t.Parallel()
	in := []byte(`resource "aws_lb" "main" {
  name     = "alpha"
  internal = false
  subnets  = ["subnet-aaa", "subnet-bbb"]
  subnet_mapping {
    subnet_id = "subnet-aaa"
  }
  subnet_mapping {
    subnet_id = "subnet-bbb"
  }
}
`)
	out, err := applyResourceTypeFixups(in)
	if err != nil {
		t.Fatal(err)
	}
	got := string(out)
	if regexp.MustCompile(`(?m)^\s*subnet_mapping\s*\{`).MatchString(got) {
		t.Errorf("subnet_mapping blocks must be dropped when no static IP pin present\n--- got ---\n%s", got)
	}
	if !regexp.MustCompile(`subnets\s*=\s*\["subnet-aaa",\s*"subnet-bbb"\]`).MatchString(got) {
		t.Errorf("subnets list must be preserved\n--- got ---\n%s", got)
	}
}

// TestFixupLB_PreservesSubnetMappingWhenAllocationIDSet pins the NLB-EIP
// case: an operator pinning an Elastic IP via allocation_id is
// expressing static-IP intent that subnet_mapping carries and `subnets`
// does not. Drop `subnets`, keep the mapping blocks.
func TestFixupLB_PreservesSubnetMappingWhenAllocationIDSet(t *testing.T) {
	t.Parallel()
	in := []byte(`resource "aws_lb" "main" {
  name               = "nlb"
  load_balancer_type = "network"
  subnets            = ["subnet-aaa", "subnet-bbb"]
  subnet_mapping {
    subnet_id     = "subnet-aaa"
    allocation_id = "eipalloc-0123456789abcdef0"
  }
  subnet_mapping {
    subnet_id = "subnet-bbb"
  }
}
`)
	out, err := applyResourceTypeFixups(in)
	if err != nil {
		t.Fatal(err)
	}
	got := string(out)
	if regexp.MustCompile(`(?m)^\s*subnets\s*=`).MatchString(got) {
		t.Errorf("subnets attribute must be dropped when subnet_mapping carries allocation_id\n--- got ---\n%s", got)
	}
	if !strings.Contains(got, "subnet_mapping") {
		t.Errorf("subnet_mapping blocks must be preserved when allocation_id present\n--- got ---\n%s", got)
	}
	if !strings.Contains(got, `allocation_id = "eipalloc-0123456789abcdef0"`) {
		t.Errorf("allocation_id value must be preserved\n--- got ---\n%s", got)
	}
}

// TestFixupLB_PreservesSubnetMappingWhenPrivateIPv4Set pins the
// internal-LB private-IP case: a sub-block carrying private_ipv4_address
// also expresses static-IP intent. Same outcome as the allocation_id
// case — drop `subnets`, keep mappings.
func TestFixupLB_PreservesSubnetMappingWhenPrivateIPv4Set(t *testing.T) {
	t.Parallel()
	in := []byte(`resource "aws_lb" "main" {
  name     = "internal"
  internal = true
  subnets  = ["subnet-aaa"]
  subnet_mapping {
    subnet_id            = "subnet-aaa"
    private_ipv4_address = "10.0.1.42"
  }
}
`)
	out, err := applyResourceTypeFixups(in)
	if err != nil {
		t.Fatal(err)
	}
	got := string(out)
	if regexp.MustCompile(`(?m)^\s*subnets\s*=`).MatchString(got) {
		t.Errorf("subnets attribute must be dropped when subnet_mapping carries private_ipv4_address\n--- got ---\n%s", got)
	}
	if !strings.Contains(got, `private_ipv4_address = "10.0.1.42"`) {
		t.Errorf("private_ipv4_address value must be preserved\n--- got ---\n%s", got)
	}
}

// TestFixupLB_NoOpWhenNeitherPresent pins the operator-hand-edited /
// minimal-LB case: no subnets attribute and no subnet_mapping blocks.
// The fixup must not invent either, and other attrs flow through.
func TestFixupLB_NoOpWhenNeitherPresent(t *testing.T) {
	t.Parallel()
	in := []byte(`resource "aws_lb" "main" {
  name     = "alpha"
  internal = true
}
`)
	out, err := applyResourceTypeFixups(in)
	if err != nil {
		t.Fatal(err)
	}
	if string(out) != string(in) {
		t.Errorf("no subnets/subnet_mapping must yield identical output\n--- in ---\n%s\n--- out ---\n%s", in, out)
	}
}

// TestFixupLB_OnlyAffectsAWSLBBlocks pins resource-type isolation: a
// sibling aws_lb_target_group block (which has no subnet_mapping/subnets
// schema) must not be perturbed by the LB fixup. The fixup table is
// keyed by aws_lb so any block with a different resource type passes
// through untouched.
func TestFixupLB_OnlyAffectsAWSLBBlocks(t *testing.T) {
	t.Parallel()
	in := []byte(`resource "aws_lb" "main" {
  name    = "alpha"
  subnets = ["subnet-aaa"]
  subnet_mapping {
    subnet_id = "subnet-aaa"
  }
}

resource "aws_lb_target_group" "tg" {
  name     = "alpha-tg"
  port     = 80
  protocol = "HTTP"
  vpc_id   = "vpc-123"
}
`)
	out, err := applyResourceTypeFixups(in)
	if err != nil {
		t.Fatal(err)
	}
	got := string(out)
	// LB had no IP pin → subnet_mapping dropped; subnets kept.
	if strings.Contains(got, "subnet_mapping") {
		t.Errorf("aws_lb's subnet_mapping must be dropped\n--- got ---\n%s", got)
	}
	// Target group block must remain intact.
	if !regexp.MustCompile(`(?s)resource "aws_lb_target_group" "tg" \{[^}]*name\s*=\s*"alpha-tg"`).MatchString(got) {
		t.Errorf("aws_lb_target_group must pass through untouched\n--- got ---\n%s", got)
	}
	if !regexp.MustCompile(`(?s)resource "aws_lb_target_group" "tg" \{[^}]*port\s*=\s*80`).MatchString(got) {
		t.Errorf("aws_lb_target_group port must be preserved\n--- got ---\n%s", got)
	}
}

// TestFixupLambda_MultipleLambdasBothFixed pins iteration: two Lambda
// blocks in input order both get the placeholder + ignore_changes
// treatment. A mutation that exited after the first block would survive
// single-resource tests but fail this one.
func TestFixupLambda_MultipleLambdasBothFixed(t *testing.T) {
	t.Parallel()
	in := []byte(`resource "aws_lambda_function" "alpha" {
  function_name = "alpha"
  role          = "arn:aws:iam::123456789012:role/r"
  handler       = "index.handler"
  runtime       = "nodejs20.x"
}

resource "aws_lambda_function" "bravo" {
  function_name = "bravo"
  role          = "arn:aws:iam::123456789012:role/r"
  handler       = "index.handler"
  runtime       = "nodejs20.x"
}
`)
	out, err := applyResourceTypeFixups(in)
	if err != nil {
		t.Fatal(err)
	}
	got := string(out)
	if strings.Count(got, "lambda_placeholder.zip") != 2 {
		t.Errorf("expected 2 placeholder injections, got %d\n--- got ---\n%s", strings.Count(got, "lambda_placeholder.zip"), got)
	}
	if strings.Count(got, "ignore_changes") != 2 {
		t.Errorf("expected 2 ignore_changes injections, got %d", strings.Count(got, "ignore_changes"))
	}
}

// TestFixupVPC_IPv6NetmaskNonLiteralZeroPreserved pins isAttrLiteralZero's
// carve-out spec: only the literal `0` triggers the orphan drop. Variants
// like `00`, `0.0`, or any computed expression are preserved untouched. A
// mutation that loosened the trim to numeric coercion would survive the
// canonical-orphan test but fail this one.
func TestFixupVPC_IPv6NetmaskNonLiteralZeroPreserved(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name string
		val  string
	}{
		{"double_zero", `00`},
		{"zero_dot_zero", `0.0`},
		{"computed_var", `var.netmask`},
	}
	for _, tc := range cases {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			in := []byte(`resource "aws_vpc" "main" {
  cidr_block          = "10.0.0.0/16"
  ipv6_ipam_pool_id   = null
  ipv6_netmask_length = ` + tc.val + `
}
`)
			out, err := applyResourceTypeFixups(in)
			if err != nil {
				t.Fatal(err)
			}
			got := string(out)
			if !strings.Contains(got, "ipv6_netmask_length") {
				t.Errorf("ipv6_netmask_length=%s must NOT be dropped (only literal 0 triggers the fixup)\n--- got ---\n%s", tc.val, got)
			}
		})
	}
}

// TestFixupLB_PreservesSubnetMappingWhenIPv6AddressSet pins the third
// static-IP-pin attribute (ipv6_address) — the production code checks
// allocation_id, private_ipv4_address, AND ipv6_address. A mutation that
// dropped the third disjunct or replaced || with && would survive the
// other LB pin tests but fail this one.
func TestFixupLB_PreservesSubnetMappingWhenIPv6AddressSet(t *testing.T) {
	t.Parallel()
	in := []byte(`resource "aws_lb" "main" {
  name               = "dual-stack-nlb"
  load_balancer_type = "network"
  subnets            = ["subnet-aaa"]
  subnet_mapping {
    subnet_id    = "subnet-aaa"
    ipv6_address = "2001:db8::1"
  }
}
`)
	out, err := applyResourceTypeFixups(in)
	if err != nil {
		t.Fatal(err)
	}
	got := string(out)
	if regexp.MustCompile(`(?m)^\s*subnets\s*=`).MatchString(got) {
		t.Errorf("subnets attribute must be dropped when subnet_mapping carries ipv6_address\n--- got ---\n%s", got)
	}
	if !regexp.MustCompile(`(?m)^\s*subnet_mapping\s*\{`).MatchString(got) {
		t.Errorf("subnet_mapping blocks must be preserved when ipv6_address present\n--- got ---\n%s", got)
	}
	if !strings.Contains(got, `ipv6_address = "2001:db8::1"`) {
		t.Errorf("ipv6_address value must be preserved\n--- got ---\n%s", got)
	}
}

// TestFixupSubnet_AZIdDroppedWhenAZSet pins #343: when both
// availability_zone and availability_zone_id are present (the
// generate-config-out default), drop the ID and keep the human-readable
// AZ.
func TestFixupSubnet_AZIdDroppedWhenAZSet(t *testing.T) {
	t.Parallel()
	in := []byte(`resource "aws_subnet" "main" {
  vpc_id               = "vpc-123"
  cidr_block           = "10.0.1.0/24"
  availability_zone    = "us-east-1a"
  availability_zone_id = "use1-az6"
}
`)
	out, err := applyResourceTypeFixups(in)
	if err != nil {
		t.Fatal(err)
	}
	got := string(out)
	if regexp.MustCompile(`(?m)^\s*availability_zone_id\s*=`).MatchString(got) {
		t.Errorf("availability_zone_id must be dropped when availability_zone is set\n--- got ---\n%s", got)
	}
	if !regexp.MustCompile(`(?m)^\s*availability_zone\s*=\s*"us-east-1a"`).MatchString(got) {
		t.Errorf("availability_zone must be preserved\n--- got ---\n%s", got)
	}
}

// TestFixupSubnet_AZAttrsPreservedWhenOnlyOneSet pins the carve-out:
// the fixup only fires when BOTH AZ attrs are present. A subnet with
// only availability_zone (or only availability_zone_id) flows through
// untouched.
func TestFixupSubnet_AZAttrsPreservedWhenOnlyOneSet(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name        string
		in          string
		wantPresent string
		wantAbsent  string
	}{
		{"only_az", `availability_zone = "us-east-1a"`, `availability_zone\s*=\s*"us-east-1a"`, `(?m)^\s*availability_zone_id\s*=`},
		{"only_az_id", `availability_zone_id = "use1-az6"`, `availability_zone_id\s*=\s*"use1-az6"`, `(?m)^\s*availability_zone\s*=`},
	}
	for _, tc := range cases {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			in := []byte(`resource "aws_subnet" "main" {
  vpc_id     = "vpc-123"
  cidr_block = "10.0.1.0/24"
  ` + tc.in + `
}
`)
			out, err := applyResourceTypeFixups(in)
			if err != nil {
				t.Fatal(err)
			}
			got := string(out)
			if !regexp.MustCompile(tc.wantPresent).MatchString(got) {
				t.Errorf("expected %q to match\n--- got ---\n%s", tc.wantPresent, got)
			}
			// Negative assertion: the fixup must not inject the absent
			// sibling. Pins against a mutation that always emits a
			// default AZ when only one of the pair is present.
			if regexp.MustCompile(tc.wantAbsent).MatchString(got) {
				t.Errorf("fixup must not inject %q when only one AZ attr is present\n--- got ---\n%s", tc.wantAbsent, got)
			}
		})
	}
}

// TestFixupSubnet_NullLiteralAZIDPreserved pins the null-literal branch
// of hasUsableValue: generate-config-out emits availability_zone = null
// for any subnet whose AZ string is null at read time. The fixup must
// recognize null-literal as "no usable value" and preserve the ID. A
// mutation that replaced hasUsableValue with `GetAttribute(name) != nil`
// would survive the existing "only one set" carve-out (which tested
// attribute absence) but fail here.
func TestFixupSubnet_NullLiteralAZIDPreserved(t *testing.T) {
	t.Parallel()
	in := []byte(`resource "aws_subnet" "main" {
  vpc_id               = "vpc-123"
  cidr_block           = "10.0.1.0/24"
  availability_zone    = null
  availability_zone_id = "use1-az6"
}
`)
	out, err := applyResourceTypeFixups(in)
	if err != nil {
		t.Fatal(err)
	}
	got := string(out)
	if !regexp.MustCompile(`(?m)^\s*availability_zone_id\s*=\s*"use1-az6"`).MatchString(got) {
		t.Errorf("availability_zone_id must be preserved when availability_zone is null\n--- got ---\n%s", got)
	}
}

// TestFixupSubnet_NullLiteralOutpostTrioStillDropsOrphan pins the
// null-literal branch on the trio: generate-config-out emits both
// customer_owned_ipv4_pool = null and outpost_arn = null for any
// non-Outpost subnet. The fixup must still drop the orphan
// map_customer_owned_ip_on_launch. A mutation that treated null as
// "present" would survive the existing absent-sibling test but fail
// here.
func TestFixupSubnet_NullLiteralOutpostTrioStillDropsOrphan(t *testing.T) {
	t.Parallel()
	in := []byte(`resource "aws_subnet" "main" {
  vpc_id                          = "vpc-123"
  cidr_block                      = "10.0.1.0/24"
  customer_owned_ipv4_pool        = null
  outpost_arn                     = null
  map_customer_owned_ip_on_launch = false
}
`)
	out, err := applyResourceTypeFixups(in)
	if err != nil {
		t.Fatal(err)
	}
	got := string(out)
	if regexp.MustCompile(`(?m)^\s*map_customer_owned_ip_on_launch\s*=`).MatchString(got) {
		t.Errorf("orphan map_customer_owned_ip_on_launch must be dropped when both siblings are null\n--- got ---\n%s", got)
	}
}

// TestFixupSubnet_LniAtDeviceIndexZeroDropped pins #344a: literal 0
// fails provider validation (`enable_lni_at_device_index must not be
// zero, got 0`). Drop the attribute.
func TestFixupSubnet_LniAtDeviceIndexZeroDropped(t *testing.T) {
	t.Parallel()
	in := []byte(`resource "aws_subnet" "main" {
  vpc_id                     = "vpc-123"
  cidr_block                 = "10.0.1.0/24"
  enable_lni_at_device_index = 0
}
`)
	out, err := applyResourceTypeFixups(in)
	if err != nil {
		t.Fatal(err)
	}
	got := string(out)
	if strings.Contains(got, "enable_lni_at_device_index") {
		t.Errorf("enable_lni_at_device_index = 0 must be dropped\n--- got ---\n%s", got)
	}
}

// TestFixupSubnet_LniAtDeviceIndexNonZeroPreserved pins the carve-out:
// non-zero values are valid (provider domain starts at 1) and must be
// preserved. Table-driven over realistic values.
func TestFixupSubnet_LniAtDeviceIndexNonZeroPreserved(t *testing.T) {
	t.Parallel()
	cases := []string{"1", "2", "7"}
	for _, v := range cases {
		v := v
		t.Run("idx_"+v, func(t *testing.T) {
			t.Parallel()
			in := []byte(`resource "aws_subnet" "main" {
  vpc_id                     = "vpc-123"
  cidr_block                 = "10.0.1.0/24"
  enable_lni_at_device_index = ` + v + `
}
`)
			out, err := applyResourceTypeFixups(in)
			if err != nil {
				t.Fatal(err)
			}
			got := string(out)
			if !regexp.MustCompile(`enable_lni_at_device_index\s*=\s*` + v).MatchString(got) {
				t.Errorf("non-zero enable_lni_at_device_index=%s must be preserved\n--- got ---\n%s", v, got)
			}
		})
	}
}

// TestFixupSubnet_CustomerOwnedIPOrphanDropped pins #344b: drop
// map_customer_owned_ip_on_launch when both customer_owned_ipv4_pool
// AND outpost_arn are absent. The trio is mutually-required by the
// provider schema; orphan presence fails validate.
func TestFixupSubnet_CustomerOwnedIPOrphanDropped(t *testing.T) {
	t.Parallel()
	in := []byte(`resource "aws_subnet" "main" {
  vpc_id                          = "vpc-123"
  cidr_block                      = "10.0.1.0/24"
  map_customer_owned_ip_on_launch = false
}
`)
	out, err := applyResourceTypeFixups(in)
	if err != nil {
		t.Fatal(err)
	}
	got := string(out)
	if strings.Contains(got, "map_customer_owned_ip_on_launch") {
		t.Errorf("orphan map_customer_owned_ip_on_launch must be dropped\n--- got ---\n%s", got)
	}
}

// TestFixupSubnet_CustomerOwnedIPPreservedWhenOutpostSet pins the
// carve-out: a real Outpost subnet carrying outpost_arn (or
// customer_owned_ipv4_pool) preserves the full trio. Table-driven over
// each sibling.
func TestFixupSubnet_CustomerOwnedIPPreservedWhenOutpostSet(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name string
		in   string
	}{
		{"outpost_arn", `outpost_arn = "arn:aws:outposts:us-east-1:123:outpost/op-abc"`},
		{"customer_owned_ipv4_pool", `customer_owned_ipv4_pool = "ipv4pool-coip-0123456789abcdef0"`},
	}
	for _, tc := range cases {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			in := []byte(`resource "aws_subnet" "main" {
  vpc_id                          = "vpc-123"
  cidr_block                      = "10.0.1.0/24"
  map_customer_owned_ip_on_launch = true
  ` + tc.in + `
}
`)
			out, err := applyResourceTypeFixups(in)
			if err != nil {
				t.Fatal(err)
			}
			got := string(out)
			if !strings.Contains(got, "map_customer_owned_ip_on_launch") {
				t.Errorf("map_customer_owned_ip_on_launch must be preserved when %s is set\n--- got ---\n%s", tc.name, got)
			}
		})
	}
}

// TestFixupSubnet_OnlyAffectsAWSSubnetBlocks pins resource-type
// isolation: a sibling aws_vpc block carrying its own (unrelated)
// availability_zone_id and map_customer_owned_ip_on_launch flows
// through untouched. The fixup table is keyed by aws_subnet, so a
// mutation broadening it to "any resource with these attrs" would
// corrupt the VPC block.
func TestFixupSubnet_OnlyAffectsAWSSubnetBlocks(t *testing.T) {
	t.Parallel()
	in := []byte(`resource "aws_subnet" "sub" {
  vpc_id                          = "vpc-123"
  cidr_block                      = "10.0.1.0/24"
  availability_zone               = "us-east-1a"
  availability_zone_id            = "use1-az6"
  enable_lni_at_device_index      = 0
  map_customer_owned_ip_on_launch = false
}

resource "aws_vpc" "vpc" {
  cidr_block                      = "10.0.0.0/16"
  availability_zone_id            = "use1-az6"
  enable_lni_at_device_index      = 0
  map_customer_owned_ip_on_launch = false
}
`)
	out, err := applyResourceTypeFixups(in)
	if err != nil {
		t.Fatal(err)
	}
	got := string(out)
	// VPC block must keep its (unrelated, non-schema) attributes.
	if !regexp.MustCompile(`(?s)resource "aws_vpc" "vpc"[^}]*availability_zone_id\s*=\s*"use1-az6"`).MatchString(got) {
		t.Errorf("aws_vpc.availability_zone_id must be preserved (fixup keyed by aws_subnet only)\n--- got ---\n%s", got)
	}
	if !regexp.MustCompile(`(?s)resource "aws_vpc" "vpc"[^}]*enable_lni_at_device_index\s*=\s*0`).MatchString(got) {
		t.Errorf("aws_vpc.enable_lni_at_device_index must be preserved\n--- got ---\n%s", got)
	}
	if !regexp.MustCompile(`(?s)resource "aws_vpc" "vpc"[^}]*map_customer_owned_ip_on_launch\s*=\s*false`).MatchString(got) {
		t.Errorf("aws_vpc.map_customer_owned_ip_on_launch must be preserved\n--- got ---\n%s", got)
	}
	// Subnet block must have all three transforms applied.
	if regexp.MustCompile(`(?s)resource "aws_subnet" "sub"[^}]*availability_zone_id\s*=`).MatchString(got) {
		t.Errorf("aws_subnet.availability_zone_id must be dropped\n--- got ---\n%s", got)
	}
	if regexp.MustCompile(`(?s)resource "aws_subnet" "sub"[^}]*enable_lni_at_device_index\s*=`).MatchString(got) {
		t.Errorf("aws_subnet.enable_lni_at_device_index = 0 must be dropped\n--- got ---\n%s", got)
	}
	if regexp.MustCompile(`(?s)resource "aws_subnet" "sub"[^}]*map_customer_owned_ip_on_launch\s*=`).MatchString(got) {
		t.Errorf("aws_subnet.map_customer_owned_ip_on_launch must be dropped\n--- got ---\n%s", got)
	}
}

// TestFixupRouteTable_EmptyIPv6CIDRReplacedWithNull pins #345: the
// actual bug shape from live CUST3 smoke. ipv6_cidr_block = "" inside
// a route object literal fails provider validation with `"" is not a
// valid CIDR block`. The fixup must rewrite "" to null so the per-field
// CIDR validator skips it. (Earlier drop-the-field approach failed
// because route is schema-typed as an object with all 12 fields
// required-present — dropping fields produced a different "Incorrect
// attribute value type" failure.)
func TestFixupRouteTable_EmptyIPv6CIDRReplacedWithNull(t *testing.T) {
	t.Parallel()
	in := []byte(`resource "aws_route_table" "rt" {
  vpc_id = "vpc-123"
  route = [{
    cidr_block      = "0.0.0.0/0"
    gateway_id      = "igw-abc"
    ipv6_cidr_block = ""
  }]
}
`)
	out, err := applyResourceTypeFixups(in)
	if err != nil {
		t.Fatal(err)
	}
	got := string(out)
	// ipv6_cidr_block must remain in the output (preserves object type)
	// but now as null instead of "".
	if !regexp.MustCompile(`(?m)^\s*ipv6_cidr_block\s*=\s*null`).MatchString(got) {
		t.Errorf("empty ipv6_cidr_block must be rewritten to null (preserve field for object type)\n--- got ---\n%s", got)
	}
	if regexp.MustCompile(`(?m)^\s*ipv6_cidr_block\s*=\s*""`).MatchString(got) {
		t.Errorf("ipv6_cidr_block=\"\" must not survive (validator rejects empty literal)\n--- got ---\n%s", got)
	}
	if !regexp.MustCompile(`cidr_block\s*=\s*"0.0.0.0/0"`).MatchString(got) {
		t.Errorf("non-empty cidr_block must be preserved\n--- got ---\n%s", got)
	}
}

// TestFixupRouteTable_AllEmptyStringFieldsNulled pins broad-strip
// semantics with the null-replacement contract: every field whose
// value is the literal "" gets rewritten to null. The fixture mirrors
// the CUST3 smoke output shape (absent fields emitted as ""). After
// fixup, all field names survive (object type preserved) but empty
// values become null.
func TestFixupRouteTable_AllEmptyStringFieldsNulled(t *testing.T) {
	t.Parallel()
	in := []byte(`resource "aws_route_table" "rt" {
  vpc_id = "vpc-123"
  route = [{
    carrier_gateway_id         = ""
    cidr_block                 = "0.0.0.0/0"
    core_network_arn           = ""
    destination_prefix_list_id = ""
    egress_only_gateway_id     = ""
    gateway_id                 = ""
    ipv6_cidr_block            = ""
    local_gateway_id           = ""
    nat_gateway_id             = "nat-0bf36e3c90fe23bf5"
    network_interface_id       = ""
    transit_gateway_id         = ""
    vpc_endpoint_id            = ""
    vpc_peering_connection_id  = ""
  }]
}
`)
	out, err := applyResourceTypeFixups(in)
	if err != nil {
		t.Fatal(err)
	}
	got := string(out)
	emptyFields := []string{
		"carrier_gateway_id",
		"core_network_arn",
		"destination_prefix_list_id",
		"egress_only_gateway_id",
		"gateway_id",
		"ipv6_cidr_block",
		"local_gateway_id",
		"network_interface_id",
		"odb_network_arn",
		"transit_gateway_id",
		"vpc_endpoint_id",
		"vpc_peering_connection_id",
	}
	for _, f := range emptyFields {
		// Each previously-empty field must now be `<f> = null`. Anchor
		// on `<f> =` to avoid false positives (e.g. "gateway_id" is a
		// substring of "nat_gateway_id" — anchored regex skips that).
		nullPat := `(?m)^\s*` + regexp.QuoteMeta(f) + `\s*=\s*null`
		if !regexp.MustCompile(nullPat).MatchString(got) {
			t.Errorf("empty %s must be rewritten to null\n--- got ---\n%s", f, got)
		}
		emptyPat := `(?m)^\s*` + regexp.QuoteMeta(f) + `\s*=\s*""`
		if regexp.MustCompile(emptyPat).MatchString(got) {
			t.Errorf("empty literal %s=\"\" must not survive\n--- got ---\n%s", f, got)
		}
	}
	// Non-empty fields must survive untouched.
	if !regexp.MustCompile(`cidr_block\s*=\s*"0.0.0.0/0"`).MatchString(got) {
		t.Errorf("cidr_block=\"0.0.0.0/0\" must be preserved\n--- got ---\n%s", got)
	}
	if !regexp.MustCompile(`nat_gateway_id\s*=\s*"nat-0bf36e3c90fe23bf5"`).MatchString(got) {
		t.Errorf("nat_gateway_id must be preserved\n--- got ---\n%s", got)
	}
}

// TestFixupRouteTable_NonEmptyFieldsPreservedAndProviderKeysBackfilled pins
// two constraints at once: non-empty route fields must not be altered, and
// provider-required object keys that were absent from older generated models
// (notably AWS provider 6.47's odb_network_arn) must be backfilled as null.
// This is the exact family of final imported.tf failure from Dario's
// 2026-06-02 whole-account import: terraform validate rejected
// aws_route_table.route because odb_network_arn was required but absent.
func TestFixupRouteTable_NonEmptyFieldsPreservedAndProviderKeysBackfilled(t *testing.T) {
	t.Parallel()
	in := []byte(`resource "aws_route_table" "rt" {
  vpc_id = "vpc-123"
  route = [{
    cidr_block     = "10.0.0.0/8"
    gateway_id     = "igw-abc"
    nat_gateway_id = "nat-xyz"
  }]
}
`)
	out, err := applyResourceTypeFixups(in)
	if err != nil {
		t.Fatal(err)
	}
	got := string(out)
	for _, want := range []string{"cidr_block", "gateway_id", "nat_gateway_id"} {
		if !strings.Contains(got, want) {
			t.Errorf("non-empty %s must be preserved\n--- got ---\n%s", want, got)
		}
	}
	for _, want := range []string{
		"carrier_gateway_id",
		"core_network_arn",
		"destination_prefix_list_id",
		"egress_only_gateway_id",
		"ipv6_cidr_block",
		"local_gateway_id",
		"network_interface_id",
		"odb_network_arn",
		"transit_gateway_id",
		"vpc_endpoint_id",
		"vpc_peering_connection_id",
	} {
		pat := `(?m)^\s*` + regexp.QuoteMeta(want) + `\s*=\s*null`
		if !regexp.MustCompile(pat).MatchString(got) {
			t.Errorf("missing route object key %s must be backfilled as null\n--- got ---\n%s", want, got)
		}
	}
}

// TestFixupSecurityGroup_SelfIngressBackfillsMissingCIDRBlocks captures the
// other Dario 2026-06-02 validate failure resource: a default security group
// with a self-referencing ingress rule. The typed imported model emitted
// ipv6_cidr_blocks/prefix_list_ids/security_groups/self but omitted
// cidr_blocks; the AWS provider's ingress set(object(...)) schema requires the
// cidr_blocks key to exist even when it is an empty list.
func TestFixupSecurityGroup_SelfIngressBackfillsMissingCIDRBlocks(t *testing.T) {
	t.Parallel()
	in := []byte(`resource "aws_security_group" "default" {
  name        = "default"
  description = "default VPC security group"
  vpc_id      = "vpc-123"

  ingress = [{
    description      = ""
    from_port        = 0
    ipv6_cidr_blocks = []
    prefix_list_ids  = []
    protocol         = "-1"
    security_groups  = []
    self             = true
    to_port          = 0
  }]
}
`)
	out, err := applyResourceTypeFixups(in)
	if err != nil {
		t.Fatal(err)
	}
	got := string(out)
	if !regexp.MustCompile(`(?m)^\s*cidr_blocks\s*=\s*\[\]`).MatchString(got) {
		t.Errorf("missing ingress cidr_blocks must be backfilled as an empty list\n--- got ---\n%s", got)
	}
	if !regexp.MustCompile(`(?m)^\s*self\s*=\s*true`).MatchString(got) {
		t.Errorf("self=true must be preserved\n--- got ---\n%s", got)
	}
	if !regexp.MustCompile(`(?m)^\s*protocol\s*=\s*"-1"`).MatchString(got) {
		t.Errorf("protocol must be preserved\n--- got ---\n%s", got)
	}
}

// TestFixupSecurityGroup_EgressBackfillsAllMissingCollectionFields keeps the
// egress side symmetric with ingress. A rule can be validly wide-open or empty
// depending on the other scalar fields, but the provider object type still
// requires every collection-valued key to be present.
func TestFixupSecurityGroup_EgressBackfillsAllMissingCollectionFields(t *testing.T) {
	t.Parallel()
	in := []byte(`resource "aws_security_group" "sg" {
  name   = "sg"
  vpc_id = "vpc-123"

  egress = [{
    description = ""
    from_port   = 0
    protocol    = "-1"
    self        = false
    to_port     = 0
  }]
}
`)
	out, err := applyResourceTypeFixups(in)
	if err != nil {
		t.Fatal(err)
	}
	got := string(out)
	for _, want := range []string{"cidr_blocks", "ipv6_cidr_blocks", "prefix_list_ids", "security_groups"} {
		pat := `(?m)^\s*` + regexp.QuoteMeta(want) + `\s*=\s*\[\]`
		if !regexp.MustCompile(pat).MatchString(got) {
			t.Errorf("missing egress %s must be backfilled as []\n--- got ---\n%s", want, got)
		}
	}
}

// TestFixupRouteTable_NoRouteAttrUntouched pins the no-op branch: a
// route_table without a route attribute (or with `route = []`) is a
// pure pass-through. A mutation that emitted a stub would fail.
func TestFixupRouteTable_NoRouteAttrUntouched(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name string
		body string
	}{
		{"no_route_attr", `vpc_id = "vpc-123"`},
		{"empty_route_list", `vpc_id = "vpc-123"
  route  = []`},
	}
	for _, tc := range cases {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			in := []byte(`resource "aws_route_table" "rt" {
  ` + tc.body + `
}
`)
			out, err := applyResourceTypeFixups(in)
			if err != nil {
				t.Fatal(err)
			}
			if string(out) != string(in) {
				t.Errorf("no-op case must yield identical output\n--- in ---\n%s\n--- out ---\n%s", in, out)
			}
		})
	}
}

// TestFixupRouteTable_OnlyAffectsAWSRouteTableBlocks pins resource-type
// isolation: a sibling aws_route block carrying its own ipv6_cidr_block
// = "" must NOT be touched. The fixup table is keyed by aws_route_table
// only.
func TestFixupRouteTable_OnlyAffectsAWSRouteTableBlocks(t *testing.T) {
	t.Parallel()
	in := []byte(`resource "aws_route_table" "rt" {
  vpc_id = "vpc-123"
  route = [{
    cidr_block      = "0.0.0.0/0"
    ipv6_cidr_block = ""
  }]
}

resource "aws_route" "extra" {
  route_table_id      = "rtb-123"
  destination_cidr_block = "10.0.0.0/16"
  ipv6_cidr_block     = ""
}
`)
	out, err := applyResourceTypeFixups(in)
	if err != nil {
		t.Fatal(err)
	}
	got := string(out)
	// The route_table's nested ipv6_cidr_block is rewritten to null;
	// the aws_route block's top-level ipv6_cidr_block keeps its "".
	// So we expect exactly 1 ipv6_cidr_block="" remaining.
	emptyMatches := regexp.MustCompile(`(?m)^\s*ipv6_cidr_block\s*=\s*""`).FindAllString(got, -1)
	if len(emptyMatches) != 1 {
		t.Errorf("expected exactly 1 ipv6_cidr_block=\"\" remaining (the aws_route's), got %d\n--- got ---\n%s", len(emptyMatches), got)
	}
	// And exactly 1 ipv6_cidr_block=null (the route_table's nested rewrite).
	nullMatches := regexp.MustCompile(`(?m)^\s*ipv6_cidr_block\s*=\s*null`).FindAllString(got, -1)
	if len(nullMatches) != 1 {
		t.Errorf("expected exactly 1 ipv6_cidr_block=null (the route_table's nested rewrite), got %d\n--- got ---\n%s", len(nullMatches), got)
	}
	if !regexp.MustCompile(`(?s)resource "aws_route" "extra"[^}]*ipv6_cidr_block\s*=\s*""`).MatchString(got) {
		t.Errorf("aws_route.ipv6_cidr_block=\"\" must be preserved (fixup keyed by aws_route_table only)\n--- got ---\n%s", got)
	}
}

// TestFixupRouteTable_MultipleRouteObjectsAllNulled pins the
// multi-element-tuple branch. A route_table can carry any number of
// route entries; the fixup must clean each one independently. A
// mutation that returned only the first cleaned element would survive
// the single-route fixtures but fail this one.
func TestFixupRouteTable_MultipleRouteObjectsAllNulled(t *testing.T) {
	t.Parallel()
	in := []byte(`resource "aws_route_table" "rt" {
  vpc_id = "vpc-123"
  route = [{
    cidr_block      = "0.0.0.0/0"
    gateway_id      = "igw-abc"
    ipv6_cidr_block = ""
  }, {
    cidr_block      = "10.0.0.0/8"
    nat_gateway_id  = "nat-xyz"
    ipv6_cidr_block = ""
  }]
}
`)
	out, err := applyResourceTypeFixups(in)
	if err != nil {
		t.Fatal(err)
	}
	got := string(out)
	// Both routes' empty ipv6_cidr_block must be rewritten to null.
	nullMatches := regexp.MustCompile(`(?m)^\s*ipv6_cidr_block\s*=\s*null`).FindAllString(got, -1)
	if len(nullMatches) != 2 {
		t.Errorf("expected 2 ipv6_cidr_block=null (one per route), got %d\n--- got ---\n%s", len(nullMatches), got)
	}
	// No empty literal should survive.
	if regexp.MustCompile(`(?m)^\s*ipv6_cidr_block\s*=\s*""`).MatchString(got) {
		t.Errorf("no ipv6_cidr_block=\"\" should survive\n--- got ---\n%s", got)
	}
	// Both routes' destination + target survive.
	if !regexp.MustCompile(`cidr_block\s*=\s*"0.0.0.0/0"`).MatchString(got) {
		t.Errorf("first route's cidr_block must be preserved\n--- got ---\n%s", got)
	}
	if !regexp.MustCompile(`gateway_id\s*=\s*"igw-abc"`).MatchString(got) {
		t.Errorf("first route's gateway_id must be preserved\n--- got ---\n%s", got)
	}
	if !regexp.MustCompile(`cidr_block\s*=\s*"10.0.0.0/8"`).MatchString(got) {
		t.Errorf("second route's cidr_block must be preserved\n--- got ---\n%s", got)
	}
	if !regexp.MustCompile(`nat_gateway_id\s*=\s*"nat-xyz"`).MatchString(got) {
		t.Errorf("second route's nat_gateway_id must be preserved\n--- got ---\n%s", got)
	}
}

// TestFixupNATGateway_BothNoInfoDropped pins #348 positive: when
// generate-config-out emits both `secondary_private_ip_address_count = 0`
// AND `secondary_private_ip_addresses = []`, drop both — neither
// carries information, and the provider rejects co-presence.
func TestFixupNATGateway_BothNoInfoDropped(t *testing.T) {
	t.Parallel()
	in := []byte(`resource "aws_nat_gateway" "ngw" {
  subnet_id                          = "subnet-abc"
  secondary_private_ip_address_count = 0
  secondary_private_ip_addresses     = []
}
`)
	out, err := applyResourceTypeFixups(in)
	if err != nil {
		t.Fatal(err)
	}
	got := string(out)
	if regexp.MustCompile(`(?m)^\s*secondary_private_ip_address_count\s*=`).MatchString(got) {
		t.Errorf("secondary_private_ip_address_count must be dropped when both no-info\n--- got ---\n%s", got)
	}
	if regexp.MustCompile(`(?m)^\s*secondary_private_ip_addresses\s*=`).MatchString(got) {
		t.Errorf("secondary_private_ip_addresses must be dropped when both no-info\n--- got ---\n%s", got)
	}
}

// TestFixupNATGateway_CountWithEmptyAddrsDropsAddrs pins the
// count-pinned carve-out: operator set count > 0; the empty addresses
// list is redundant + conflicts. Drop the addresses list, keep the count.
func TestFixupNATGateway_CountWithEmptyAddrsDropsAddrs(t *testing.T) {
	t.Parallel()
	in := []byte(`resource "aws_nat_gateway" "ngw" {
  subnet_id                          = "subnet-abc"
  secondary_private_ip_address_count = 2
  secondary_private_ip_addresses     = []
}
`)
	out, err := applyResourceTypeFixups(in)
	if err != nil {
		t.Fatal(err)
	}
	got := string(out)
	if !regexp.MustCompile(`(?m)^\s*secondary_private_ip_address_count\s*=\s*2`).MatchString(got) {
		t.Errorf("secondary_private_ip_address_count = 2 must be preserved\n--- got ---\n%s", got)
	}
	if regexp.MustCompile(`(?m)^\s*secondary_private_ip_addresses\s*=`).MatchString(got) {
		t.Errorf("empty secondary_private_ip_addresses must be dropped when count is set\n--- got ---\n%s", got)
	}
}

// TestFixupNATGateway_AddrsWithZeroCountDropsCount pins the
// addresses-pinned carve-out: operator set explicit addresses; the
// count = 0 is redundant + conflicts. Drop the count, keep addresses.
func TestFixupNATGateway_AddrsWithZeroCountDropsCount(t *testing.T) {
	t.Parallel()
	in := []byte(`resource "aws_nat_gateway" "ngw" {
  subnet_id                          = "subnet-abc"
  secondary_private_ip_address_count = 0
  secondary_private_ip_addresses     = ["10.0.0.1"]
}
`)
	out, err := applyResourceTypeFixups(in)
	if err != nil {
		t.Fatal(err)
	}
	got := string(out)
	if regexp.MustCompile(`(?m)^\s*secondary_private_ip_address_count\s*=`).MatchString(got) {
		t.Errorf("secondary_private_ip_address_count = 0 must be dropped when addresses are set\n--- got ---\n%s", got)
	}
	if !regexp.MustCompile(`secondary_private_ip_addresses\s*=\s*\["10\.0\.0\.1"\]`).MatchString(got) {
		t.Errorf("secondary_private_ip_addresses must be preserved\n--- got ---\n%s", got)
	}
}

// TestFixupNATGateway_OnlyOneAttrPresentNoOp pins the no-op carve-out:
// when only one of the conflict pair is present, the fixup must do
// nothing.
func TestFixupNATGateway_OnlyOneAttrPresentNoOp(t *testing.T) {
	t.Parallel()
	in := []byte(`resource "aws_nat_gateway" "ngw" {
  subnet_id                          = "subnet-abc"
  secondary_private_ip_address_count = 0
}
`)
	out, err := applyResourceTypeFixups(in)
	if err != nil {
		t.Fatal(err)
	}
	if string(out) != string(in) {
		t.Errorf("only-one-attr-present must be a no-op\n--- in ---\n%s\n--- out ---\n%s", in, out)
	}
}

// TestFixupLBListener_DisabledStickinessBlockDropped pins #349 positive:
// drop the entire stickiness sub-block from default_action.forward
// when enabled = false. Schema cleanup drops duration = 0 before this
// fixup runs, leaving `stickiness { enabled = false }` which the
// provider rejects with "duration is required".
func TestFixupLBListener_DisabledStickinessBlockDropped(t *testing.T) {
	t.Parallel()
	in := []byte(`resource "aws_lb_listener" "listener" {
  load_balancer_arn = "arn:..."
  port              = 80
  protocol          = "HTTP"
  default_action {
    type             = "forward"
    target_group_arn = "arn:..."
    forward {
      stickiness {
        enabled = false
      }
      target_group {
        arn    = "arn:..."
        weight = 1
      }
    }
  }
}
`)
	out, err := applyResourceTypeFixups(in)
	if err != nil {
		t.Fatal(err)
	}
	got := string(out)
	if strings.Contains(got, "stickiness") {
		t.Errorf("disabled stickiness block must be dropped\n--- got ---\n%s", got)
	}
	// The forward block (and target_group, default_action) must survive.
	if !strings.Contains(got, "target_group") {
		t.Errorf("forward.target_group must be preserved\n--- got ---\n%s", got)
	}
}

// TestFixupLBListener_EnabledStickinessBlockPreserved pins the
// carve-out: a real stickiness configuration carrying enabled = true
// with a duration is preserved untouched.
func TestFixupLBListener_EnabledStickinessBlockPreserved(t *testing.T) {
	t.Parallel()
	in := []byte(`resource "aws_lb_listener" "listener" {
  load_balancer_arn = "arn:..."
  port              = 80
  protocol          = "HTTP"
  default_action {
    type             = "forward"
    target_group_arn = "arn:..."
    forward {
      stickiness {
        enabled  = true
        duration = 3600
      }
      target_group {
        arn    = "arn:..."
        weight = 1
      }
    }
  }
}
`)
	out, err := applyResourceTypeFixups(in)
	if err != nil {
		t.Fatal(err)
	}
	got := string(out)
	if !strings.Contains(got, "stickiness") {
		t.Errorf("enabled stickiness must be preserved\n--- got ---\n%s", got)
	}
	if !regexp.MustCompile(`duration\s*=\s*3600`).MatchString(got) {
		t.Errorf("non-zero duration must be preserved\n--- got ---\n%s", got)
	}
}

// TestFixupLBTargetGroup_TargetControlPortZeroDropped pins #350a:
// drop the literal-zero target_control_port (range 1-65535).
func TestFixupLBTargetGroup_TargetControlPortZeroDropped(t *testing.T) {
	t.Parallel()
	in := []byte(`resource "aws_lb_target_group" "tg" {
  name                = "tg"
  port                = 80
  protocol            = "HTTP"
  target_control_port = 0
  vpc_id              = "vpc-123"
}
`)
	out, err := applyResourceTypeFixups(in)
	if err != nil {
		t.Fatal(err)
	}
	got := string(out)
	if regexp.MustCompile(`(?m)^\s*target_control_port\s*=`).MatchString(got) {
		t.Errorf("target_control_port = 0 must be dropped\n--- got ---\n%s", got)
	}
}

// TestFixupLBTargetGroup_TargetControlPortNonZeroPreserved pins the
// carve-out: a real target_control_port (e.g. 443) is preserved.
func TestFixupLBTargetGroup_TargetControlPortNonZeroPreserved(t *testing.T) {
	t.Parallel()
	in := []byte(`resource "aws_lb_target_group" "tg" {
  name                = "tg"
  port                = 80
  protocol            = "HTTP"
  target_control_port = 443
  vpc_id              = "vpc-123"
}
`)
	out, err := applyResourceTypeFixups(in)
	if err != nil {
		t.Fatal(err)
	}
	got := string(out)
	if !regexp.MustCompile(`(?m)^\s*target_control_port\s*=\s*443`).MatchString(got) {
		t.Errorf("non-zero target_control_port must be preserved\n--- got ---\n%s", got)
	}
}

// TestFixupLBTargetGroup_NullTargetFailoverBlockDropped pins #350b:
// drop the entire target_failover block when both required fields are
// null. Generate-config-out emits the block with null required fields
// for any target_group not configured for failover.
func TestFixupLBTargetGroup_NullTargetFailoverBlockDropped(t *testing.T) {
	t.Parallel()
	in := []byte(`resource "aws_lb_target_group" "tg" {
  name     = "tg"
  port     = 80
  protocol = "HTTP"
  vpc_id   = "vpc-123"
  target_failover {
    on_deregistration = null
    on_unhealthy      = null
  }
}
`)
	out, err := applyResourceTypeFixups(in)
	if err != nil {
		t.Fatal(err)
	}
	got := string(out)
	if strings.Contains(got, "target_failover") {
		t.Errorf("target_failover block with null required fields must be dropped\n--- got ---\n%s", got)
	}
}

// TestFixupLBTargetGroup_PopulatedTargetFailoverPreserved pins the
// carve-out: a real target_failover with non-null fields survives.
func TestFixupLBTargetGroup_PopulatedTargetFailoverPreserved(t *testing.T) {
	t.Parallel()
	in := []byte(`resource "aws_lb_target_group" "tg" {
  name     = "tg"
  port     = 80
  protocol = "HTTP"
  vpc_id   = "vpc-123"
  target_failover {
    on_deregistration = "rebalance"
    on_unhealthy      = "rebalance"
  }
}
`)
	out, err := applyResourceTypeFixups(in)
	if err != nil {
		t.Fatal(err)
	}
	got := string(out)
	if !strings.Contains(got, "target_failover") {
		t.Errorf("populated target_failover block must be preserved\n--- got ---\n%s", got)
	}
	if !regexp.MustCompile(`on_deregistration\s*=\s*"rebalance"`).MatchString(got) {
		t.Errorf("on_deregistration value must be preserved\n--- got ---\n%s", got)
	}
}

// TestFixupLBTargetGroup_NullTargetHealthStateBlockDropped pins #350c:
// drop the entire target_health_state block when its required field
// (enable_unhealthy_connection_termination) is null.
func TestFixupLBTargetGroup_NullTargetHealthStateBlockDropped(t *testing.T) {
	t.Parallel()
	in := []byte(`resource "aws_lb_target_group" "tg" {
  name     = "tg"
  port     = 80
  protocol = "HTTP"
  vpc_id   = "vpc-123"
  target_health_state {
    enable_unhealthy_connection_termination = null
    unhealthy_draining_interval             = null
  }
}
`)
	out, err := applyResourceTypeFixups(in)
	if err != nil {
		t.Fatal(err)
	}
	got := string(out)
	if strings.Contains(got, "target_health_state") {
		t.Errorf("target_health_state block with null required field must be dropped\n--- got ---\n%s", got)
	}
}

// TestFixupVPCEndpoint_EmptyDNSDomainsDropped pins #351 positive: drop
// the empty private_dns_specified_domains list inside dns_options.
// Provider marks the list MinItems=1 — empty list fails validate.
func TestFixupVPCEndpoint_EmptyDNSDomainsDropped(t *testing.T) {
	t.Parallel()
	in := []byte(`resource "aws_vpc_endpoint" "ep" {
  vpc_id            = "vpc-123"
  service_name      = "com.amazonaws.us-east-1.s3"
  vpc_endpoint_type = "Gateway"
  dns_options {
    dns_record_ip_type            = "service-defined"
    private_dns_specified_domains = []
  }
}
`)
	out, err := applyResourceTypeFixups(in)
	if err != nil {
		t.Fatal(err)
	}
	got := string(out)
	if regexp.MustCompile(`(?m)^\s*private_dns_specified_domains\s*=`).MatchString(got) {
		t.Errorf("empty private_dns_specified_domains must be dropped\n--- got ---\n%s", got)
	}
	// dns_options block survives (we only dropped the inner attribute).
	if !strings.Contains(got, "dns_options") {
		t.Errorf("dns_options block must be preserved\n--- got ---\n%s", got)
	}
}

// TestFixupVPCEndpoint_PopulatedDNSDomainsPreserved pins the carve-out:
// a non-empty list is preserved.
func TestFixupVPCEndpoint_PopulatedDNSDomainsPreserved(t *testing.T) {
	t.Parallel()
	in := []byte(`resource "aws_vpc_endpoint" "ep" {
  vpc_id            = "vpc-123"
  service_name      = "com.amazonaws.us-east-1.s3"
  vpc_endpoint_type = "Interface"
  dns_options {
    private_dns_specified_domains = ["example.com", "internal.example.com"]
  }
}
`)
	out, err := applyResourceTypeFixups(in)
	if err != nil {
		t.Fatal(err)
	}
	got := string(out)
	if !regexp.MustCompile(`private_dns_specified_domains\s*=\s*\["example.com",\s*"internal.example.com"\]`).MatchString(got) {
		t.Errorf("populated private_dns_specified_domains must be preserved\n--- got ---\n%s", got)
	}
}

// TestFixupLBTargetGroup_PartiallyNullTargetFailoverPreserved pins
// mutation-resistance on the && in fixupLBTargetGroupProviderQuirks's
// target_failover guard. Both required fields must be null for the
// block to be dropped — partial null (one set, one null) preserves
// the block. A mutation that swapped && for || would always-drop and
// fail this test.
func TestFixupLBTargetGroup_PartiallyNullTargetFailoverPreserved(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name string
		body string
	}{
		{"deregistration_set", `on_deregistration = "rebalance"
    on_unhealthy      = null`},
		{"unhealthy_set", `on_deregistration = null
    on_unhealthy      = "no_rebalance"`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			in := []byte(`resource "aws_lb_target_group" "tg" {
  name     = "tg"
  port     = 80
  protocol = "HTTP"
  vpc_id   = "vpc-123"
  target_failover {
    ` + tc.body + `
  }
}
`)
			out, err := applyResourceTypeFixups(in)
			if err != nil {
				t.Fatal(err)
			}
			got := string(out)
			if !regexp.MustCompile(`(?m)^\s*target_failover\s*\{`).MatchString(got) {
				t.Errorf("partially-null target_failover must be preserved\n--- got ---\n%s", got)
			}
		})
	}
}

// TestFixupLBTargetGroup_PopulatedTargetHealthStatePreserved pins the
// preserve-when-meaningful carve-out for the third target_group
// transform: a real target_health_state with a non-null required
// field survives. A mutation that always-dropped target_health_state
// (or removed the isAttrLiteralNull guard) would fail this.
func TestFixupLBTargetGroup_PopulatedTargetHealthStatePreserved(t *testing.T) {
	t.Parallel()
	in := []byte(`resource "aws_lb_target_group" "tg" {
  name     = "tg"
  port     = 80
  protocol = "HTTP"
  vpc_id   = "vpc-123"
  target_health_state {
    enable_unhealthy_connection_termination = true
    unhealthy_draining_interval             = 60
  }
}
`)
	out, err := applyResourceTypeFixups(in)
	if err != nil {
		t.Fatal(err)
	}
	got := string(out)
	if !regexp.MustCompile(`(?m)^\s*target_health_state\s*\{`).MatchString(got) {
		t.Errorf("populated target_health_state block must be preserved\n--- got ---\n%s", got)
	}
	if !regexp.MustCompile(`enable_unhealthy_connection_termination\s*=\s*true`).MatchString(got) {
		t.Errorf("non-null enable_unhealthy_connection_termination must be preserved\n--- got ---\n%s", got)
	}
}

// TestFixupNATGateway_OnlyAffectsAWSNATGatewayBlocks pins resource-type
// isolation: a sibling aws_eip carrying the same secondary_private_ip
// attribute names must NOT be touched. The fixup table is keyed by
// aws_nat_gateway only.
func TestFixupNATGateway_OnlyAffectsAWSNATGatewayBlocks(t *testing.T) {
	t.Parallel()
	in := []byte(`resource "aws_nat_gateway" "ngw" {
  subnet_id                          = "subnet-abc"
  secondary_private_ip_address_count = 0
  secondary_private_ip_addresses     = []
}

resource "aws_eip" "extra" {
  domain                             = "vpc"
  secondary_private_ip_address_count = 0
  secondary_private_ip_addresses     = []
}
`)
	out, err := applyResourceTypeFixups(in)
	if err != nil {
		t.Fatal(err)
	}
	got := string(out)
	if !regexp.MustCompile(`(?s)resource "aws_eip" "extra"[^}]*secondary_private_ip_address_count\s*=\s*0`).MatchString(got) {
		t.Errorf("aws_eip.secondary_private_ip_address_count must be preserved (fixup keyed by aws_nat_gateway)\n--- got ---\n%s", got)
	}
	if !regexp.MustCompile(`(?s)resource "aws_eip" "extra"[^}]*secondary_private_ip_addresses\s*=\s*\[\]`).MatchString(got) {
		t.Errorf("aws_eip.secondary_private_ip_addresses=[] must be preserved\n--- got ---\n%s", got)
	}
}

// TestFixupLBListener_OnlyAffectsAWSLBListenerBlocks pins resource-type
// isolation: a sibling aws_lb block carrying its own (hypothetical)
// stickiness sub-block must not be touched. Fixup table keyed by
// aws_lb_listener only.
func TestFixupLBListener_OnlyAffectsAWSLBListenerBlocks(t *testing.T) {
	t.Parallel()
	in := []byte(`resource "aws_lb_listener" "listener" {
  load_balancer_arn = "arn:..."
  port              = 80
  protocol          = "HTTP"
  default_action {
    type             = "forward"
    target_group_arn = "arn:..."
    forward {
      stickiness {
        enabled = false
      }
      target_group {
        arn    = "arn:..."
        weight = 1
      }
    }
  }
}

resource "aws_lb" "extra" {
  name = "alb"
  default_action {
    forward {
      stickiness {
        enabled = false
      }
    }
  }
}
`)
	out, err := applyResourceTypeFixups(in)
	if err != nil {
		t.Fatal(err)
	}
	got := string(out)
	// aws_lb's stickiness must survive untouched (fixup keyed by aws_lb_listener).
	count := len(regexp.MustCompile(`(?m)^\s*stickiness\s*\{`).FindAllString(got, -1))
	if count != 1 {
		t.Errorf("expected exactly 1 stickiness block remaining (the aws_lb's), got %d\n--- got ---\n%s", count, got)
	}
}

// TestFixupLBTargetGroup_OnlyAffectsAWSLBTargetGroupBlocks pins
// resource-type isolation: a sibling aws_lb block carrying the same
// attribute names (target_control_port, target_failover) must not be
// touched.
func TestFixupLBTargetGroup_OnlyAffectsAWSLBTargetGroupBlocks(t *testing.T) {
	t.Parallel()
	in := []byte(`resource "aws_lb_target_group" "tg" {
  name                = "tg"
  target_control_port = 0
  target_failover {
    on_deregistration = null
    on_unhealthy      = null
  }
}

resource "aws_lb" "extra" {
  name                = "alb"
  target_control_port = 0
  target_failover {
    on_deregistration = null
    on_unhealthy      = null
  }
}
`)
	out, err := applyResourceTypeFixups(in)
	if err != nil {
		t.Fatal(err)
	}
	got := string(out)
	// aws_lb's target_control_port=0 must be preserved.
	if !regexp.MustCompile(`(?s)resource "aws_lb" "extra"[^}]*target_control_port\s*=\s*0`).MatchString(got) {
		t.Errorf("aws_lb.target_control_port=0 must be preserved (fixup keyed by aws_lb_target_group)\n--- got ---\n%s", got)
	}
	// Exactly 1 target_failover block remains (the aws_lb's).
	count := len(regexp.MustCompile(`(?m)^\s*target_failover\s*\{`).FindAllString(got, -1))
	if count != 1 {
		t.Errorf("expected exactly 1 target_failover block remaining (the aws_lb's), got %d\n--- got ---\n%s", count, got)
	}
}

// TestFixupVPCEndpoint_OnlyAffectsAWSVPCEndpointBlocks pins
// resource-type isolation: a sibling aws_vpc carrying its own
// (hypothetical) dns_options block with empty
// private_dns_specified_domains must not be touched.
func TestFixupVPCEndpoint_OnlyAffectsAWSVPCEndpointBlocks(t *testing.T) {
	t.Parallel()
	in := []byte(`resource "aws_vpc_endpoint" "ep" {
  vpc_id            = "vpc-123"
  service_name      = "com.amazonaws.us-east-1.s3"
  vpc_endpoint_type = "Gateway"
  dns_options {
    private_dns_specified_domains = []
  }
}

resource "aws_iam_policy" "extra" {
  name = "p"
  dns_options {
    private_dns_specified_domains = []
  }
}
`)
	out, err := applyResourceTypeFixups(in)
	if err != nil {
		t.Fatal(err)
	}
	got := string(out)
	// aws_iam_policy's dns_options.private_dns_specified_domains=[] must be preserved.
	if !regexp.MustCompile(`(?s)resource "aws_iam_policy" "extra"[^}]*\{[^}]*dns_options[^}]*\{[^}]*private_dns_specified_domains\s*=\s*\[\]`).MatchString(got) {
		t.Errorf("aws_iam_policy's empty private_dns_specified_domains must be preserved (fixup keyed by aws_vpc_endpoint)\n--- got ---\n%s", got)
	}
}

// TestFixupDBInstance_DropsEmptyDomainDNSIPs covers #358: the
// MinItems=2 list constraint on domain_dns_ips rejects the literal
// empty list that generate-config-out emits for every DB instance
// without AD-domain auth.
func TestFixupDBInstance_DropsEmptyDomainDNSIPs(t *testing.T) {
	t.Parallel()
	in := []byte(`resource "aws_db_instance" "rds" {
  identifier     = "io-foo-rds0"
  engine         = "postgres"
  instance_class = "db.t3.medium"
  domain_dns_ips = []
}
`)
	out, err := applyResourceTypeFixups(in)
	if err != nil {
		t.Fatal(err)
	}
	got := string(out)
	if regexp.MustCompile(`(?m)^\s*domain_dns_ips\s*=`).MatchString(got) {
		t.Errorf("empty domain_dns_ips must be dropped\n--- got ---\n%s", got)
	}
	// Other attrs survive.
	if !regexp.MustCompile(`identifier\s*=\s*"io-foo-rds0"`).MatchString(got) {
		t.Errorf("identifier must be preserved\n--- got ---\n%s", got)
	}
}

// TestFixupDBInstance_PopulatedDomainDNSIPsPreserved pins the carve-out:
// a real AD-domain-auth DB carrying domain_dns_ips with two or more
// entries is preserved untouched.
func TestFixupDBInstance_PopulatedDomainDNSIPsPreserved(t *testing.T) {
	t.Parallel()
	in := []byte(`resource "aws_db_instance" "rds" {
  identifier     = "io-foo-rds0"
  engine         = "sqlserver-se"
  domain         = "d-1234567890"
  domain_dns_ips = ["10.0.0.10", "10.0.0.11"]
}
`)
	out, err := applyResourceTypeFixups(in)
	if err != nil {
		t.Fatal(err)
	}
	got := string(out)
	if !regexp.MustCompile(`domain_dns_ips\s*=\s*\["10\.0\.0\.10",\s*"10\.0\.0\.11"\]`).MatchString(got) {
		t.Errorf("populated domain_dns_ips must be preserved\n--- got ---\n%s", got)
	}
}

// TestFixupDBInstance_SingleElementDomainDNSIPsPreserved pins the
// boundary case: the provider's MinItems=2 constraint rejects 0 AND
// 1 elements equally, but the fixup is targeted at `[]` only — a
// 1-element list, while invalid at validate time, isn't the kind of
// thing -generate-config-out emits (it would emit 0 or N≥2 from the
// actual AWS state). The fixup must NOT silently rewrite a 1-element
// list out from under the operator; if a future provider relaxes
// MinItems to 1 the fixup remains correct. This test pins the
// "fixup is `==[]`, not `len<2`" semantics.
func TestFixupDBInstance_SingleElementDomainDNSIPsPreserved(t *testing.T) {
	t.Parallel()
	in := []byte(`resource "aws_db_instance" "rds" {
  identifier     = "io-foo-rds0"
  domain_dns_ips = ["10.0.0.10"]
}
`)
	out, err := applyResourceTypeFixups(in)
	if err != nil {
		t.Fatal(err)
	}
	got := string(out)
	if !regexp.MustCompile(`domain_dns_ips\s*=\s*\["10\.0\.0\.10"\]`).MatchString(got) {
		t.Errorf("single-element domain_dns_ips must be preserved (fixup targets `[]` only)\n--- got ---\n%s", got)
	}
}

// TestFixupDBInstance_DropsReplicaConflictingAttrs covers #359: when
// replicate_source_db has a usable (non-null) value, db_name and
// username are source-inherited and the provider rejects both being
// set alongside replicate_source_db.
func TestFixupDBInstance_DropsReplicaConflictingAttrs(t *testing.T) {
	t.Parallel()
	in := []byte(`resource "aws_db_instance" "replica" {
  identifier          = "io-foo-rds0-replica-1"
  engine              = "postgres"
  db_name             = "appdb"
  username            = "app"
  replicate_source_db = aws_db_instance.io_foo_rds0.id
}
`)
	out, err := applyResourceTypeFixups(in)
	if err != nil {
		t.Fatal(err)
	}
	got := string(out)
	if regexp.MustCompile(`(?m)^\s*db_name\s*=`).MatchString(got) {
		t.Errorf("db_name must be dropped on a replica\n--- got ---\n%s", got)
	}
	if regexp.MustCompile(`(?m)^\s*username\s*=`).MatchString(got) {
		t.Errorf("username must be dropped on a replica\n--- got ---\n%s", got)
	}
	// replicate_source_db survives — it's the marker that identified
	// this row as a replica.
	if !strings.Contains(got, "replicate_source_db") {
		t.Errorf("replicate_source_db must be preserved\n--- got ---\n%s", got)
	}
	// Other attrs survive.
	if !regexp.MustCompile(`identifier\s*=\s*"io-foo-rds0-replica-1"`).MatchString(got) {
		t.Errorf("identifier must be preserved\n--- got ---\n%s", got)
	}
}

// TestFixupDBInstance_PrimaryPreservesNameAndUsername pins the
// carve-out: a primary (non-replica) DB carrying db_name and username
// is left untouched. Without this guard a mutation that swapped
// "replicate_source_db usable" for "always" would silently strip
// db_name/username from every primary.
func TestFixupDBInstance_PrimaryPreservesNameAndUsername(t *testing.T) {
	t.Parallel()
	// replicate_source_db deliberately absent — this body is a primary.
	in := []byte(`resource "aws_db_instance" "rds" {
  identifier = "io-foo-rds0"
  engine     = "postgres"
  db_name    = "appdb"
  username   = "app"
}
`)
	out, err := applyResourceTypeFixups(in)
	if err != nil {
		t.Fatal(err)
	}
	got := string(out)
	if !regexp.MustCompile(`db_name\s*=\s*"appdb"`).MatchString(got) {
		t.Errorf("db_name must be preserved on a primary\n--- got ---\n%s", got)
	}
	if !regexp.MustCompile(`username\s*=\s*"app"`).MatchString(got) {
		t.Errorf("username must be preserved on a primary\n--- got ---\n%s", got)
	}
}

// TestFixupDBInstance_NullReplicateSourcePreservesAttrs pins the
// null-vs-usable boundary: terraform plan -generate-config-out emits
// `replicate_source_db = null` on every primary, and hasUsableValue
// treats null as "not set" — so db_name / username must be preserved
// in that case. Without this carve-out an over-eager rewrite would
// match the null-shaped attr and over-strip primaries.
func TestFixupDBInstance_NullReplicateSourcePreservesAttrs(t *testing.T) {
	t.Parallel()
	in := []byte(`resource "aws_db_instance" "rds" {
  identifier          = "io-foo-rds0"
  engine              = "postgres"
  db_name             = "appdb"
  username            = "app"
  replicate_source_db = null
}
`)
	out, err := applyResourceTypeFixups(in)
	if err != nil {
		t.Fatal(err)
	}
	got := string(out)
	if !regexp.MustCompile(`db_name\s*=\s*"appdb"`).MatchString(got) {
		t.Errorf("db_name must be preserved when replicate_source_db is null\n--- got ---\n%s", got)
	}
	if !regexp.MustCompile(`username\s*=\s*"app"`).MatchString(got) {
		t.Errorf("username must be preserved when replicate_source_db is null\n--- got ---\n%s", got)
	}
}

// TestFixupSecretsManagerSecret_ReplacesNullWithSchemaDefault covers
// #361: terraform plan -generate-config-out emits
// force_overwrite_replica_secret=null and recovery_window_in_days=null
// for every aws_secretsmanager_secret, and the next plan after import
// shows them as "+ false" and "+ 30" — spurious 1-to-change drift.
// Replacing the nulls with the provider's schema defaults in
// generated.tf eliminates the diff.
func TestFixupSecretsManagerSecret_ReplacesNullWithSchemaDefault(t *testing.T) {
	t.Parallel()
	in := []byte(`resource "aws_secretsmanager_secret" "sm" {
  name                           = "io-foo-sm"
  force_overwrite_replica_secret = null
  recovery_window_in_days        = null
}
`)
	out, err := applyResourceTypeFixups(in)
	if err != nil {
		t.Fatal(err)
	}
	got := string(out)
	if !regexp.MustCompile(`force_overwrite_replica_secret\s*=\s*false`).MatchString(got) {
		t.Errorf("force_overwrite_replica_secret must be replaced with false\n--- got ---\n%s", got)
	}
	if !regexp.MustCompile(`recovery_window_in_days\s*=\s*30\b`).MatchString(got) {
		t.Errorf("recovery_window_in_days must be replaced with literal 30 (word-boundary; 300 would not satisfy the contract)\n--- got ---\n%s", got)
	}
	// Other attrs survive.
	if !regexp.MustCompile(`name\s*=\s*"io-foo-sm"`).MatchString(got) {
		t.Errorf("name must be preserved\n--- got ---\n%s", got)
	}
}

// TestFixupSecretsManagerSecret_PreservesNonNullValues pins the
// carve-out: a secret deliberately configured with a different
// recovery_window (e.g. 7 days for a faster purge cycle) preserves
// the operator-supplied value. Without this guard a mutation that
// always-rewrote would corrupt deliberate non-default configurations.
func TestFixupSecretsManagerSecret_PreservesNonNullValues(t *testing.T) {
	t.Parallel()
	in := []byte(`resource "aws_secretsmanager_secret" "sm" {
  name                           = "io-foo-sm"
  force_overwrite_replica_secret = true
  recovery_window_in_days        = 7
}
`)
	out, err := applyResourceTypeFixups(in)
	if err != nil {
		t.Fatal(err)
	}
	got := string(out)
	if !regexp.MustCompile(`force_overwrite_replica_secret\s*=\s*true`).MatchString(got) {
		t.Errorf("force_overwrite_replica_secret=true must be preserved\n--- got ---\n%s", got)
	}
	if !regexp.MustCompile(`recovery_window_in_days\s*=\s*7`).MatchString(got) {
		t.Errorf("recovery_window_in_days=7 must be preserved\n--- got ---\n%s", got)
	}
}

// TestFixupSecretsManagerSecret_PartialNullPreservesOther pins
// independence of the two transforms: one attribute being null while
// the other is operator-set must replace only the null half.
func TestFixupSecretsManagerSecret_PartialNullPreservesOther(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name string
		body string
		want []string
	}{
		{
			name: "only_force_overwrite_null",
			body: `force_overwrite_replica_secret = null
  recovery_window_in_days        = 7`,
			want: []string{`force_overwrite_replica_secret\s*=\s*false`, `recovery_window_in_days\s*=\s*7`},
		},
		{
			name: "only_recovery_window_null",
			body: `force_overwrite_replica_secret = true
  recovery_window_in_days        = null`,
			want: []string{`force_overwrite_replica_secret\s*=\s*true`, `recovery_window_in_days\s*=\s*30\b`},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			in := []byte(`resource "aws_secretsmanager_secret" "sm" {
  name                           = "io-foo-sm"
  ` + tc.body + `
}
`)
			out, err := applyResourceTypeFixups(in)
			if err != nil {
				t.Fatal(err)
			}
			got := string(out)
			for _, w := range tc.want {
				if !regexp.MustCompile(w).MatchString(got) {
					t.Errorf("missing %q\n--- got ---\n%s", w, got)
				}
			}
		})
	}
}

// TestFixupComputeFirewall_DropsAllEmptySourceTargetArrays covers
// #363: every google_compute_firewall produced by `terraform plan
// -generate-config-out` carries
// source_service_accounts/source_tags/target_service_accounts/target_tags
// as literal [], and the Google provider rejects the combination
// (mutually-exclusive cross-validators). Drop any of the four whose
// value is [].
func TestFixupComputeFirewall_DropsAllEmptySourceTargetArrays(t *testing.T) {
	t.Parallel()
	in := []byte(`resource "google_compute_firewall" "fw" {
  name                    = "io-foo-allow-ssh"
  network                 = "io-foo-vpc"
  direction               = "INGRESS"
  source_ranges           = ["35.235.240.0/20"]
  source_service_accounts = []
  source_tags             = []
  target_service_accounts = []
  target_tags             = []
}
`)
	out, err := applyResourceTypeFixups(in)
	if err != nil {
		t.Fatal(err)
	}
	got := string(out)
	for _, name := range []string{"source_service_accounts", "source_tags", "target_service_accounts", "target_tags"} {
		if regexp.MustCompile(`(?m)^\s*` + name + `\s*=`).MatchString(got) {
			t.Errorf("empty %s must be dropped\n--- got ---\n%s", name, got)
		}
	}
	// source_ranges (non-empty list) survives.
	if !regexp.MustCompile(`source_ranges\s*=\s*\["35.235.240.0/20"\]`).MatchString(got) {
		t.Errorf("source_ranges must be preserved\n--- got ---\n%s", got)
	}
}

// TestFixupComputeFirewall_PreservesPopulatedSourceTagsAndDropsEmptyServiceAccounts
// pins the asymmetric carve-out: an operator-configured tag-based
// firewall preserves source_tags but still drops the unused-and-empty
// source_service_accounts (which would conflict at validate time).
func TestFixupComputeFirewall_PreservesPopulatedSourceTagsAndDropsEmptyServiceAccounts(t *testing.T) {
	t.Parallel()
	in := []byte(`resource "google_compute_firewall" "fw" {
  name                    = "io-foo-allow-ssh"
  source_tags             = ["bastion"]
  source_service_accounts = []
  target_service_accounts = []
  target_tags             = []
}
`)
	out, err := applyResourceTypeFixups(in)
	if err != nil {
		t.Fatal(err)
	}
	got := string(out)
	if !regexp.MustCompile(`source_tags\s*=\s*\["bastion"\]`).MatchString(got) {
		t.Errorf("populated source_tags must be preserved\n--- got ---\n%s", got)
	}
	for _, name := range []string{"source_service_accounts", "target_service_accounts", "target_tags"} {
		if regexp.MustCompile(`(?m)^\s*` + name + `\s*=`).MatchString(got) {
			t.Errorf("empty %s must be dropped\n--- got ---\n%s", name, got)
		}
	}
}

// TestFixupComputeFirewall_PreservesPopulatedServiceAccounts pins the
// reverse case: a service-account-based firewall preserves the
// service-account attribute and drops the unused-and-empty tag side.
func TestFixupComputeFirewall_PreservesPopulatedServiceAccounts(t *testing.T) {
	t.Parallel()
	in := []byte(`resource "google_compute_firewall" "fw" {
  name                    = "io-foo-allow-ssh"
  source_service_accounts = ["worker@io-foo.iam.gserviceaccount.com"]
  source_tags             = []
  target_service_accounts = ["app@io-foo.iam.gserviceaccount.com"]
  target_tags             = []
}
`)
	out, err := applyResourceTypeFixups(in)
	if err != nil {
		t.Fatal(err)
	}
	got := string(out)
	if !regexp.MustCompile(`source_service_accounts\s*=\s*\["worker@io-foo\.iam\.gserviceaccount\.com"\]`).MatchString(got) {
		t.Errorf("populated source_service_accounts must be preserved\n--- got ---\n%s", got)
	}
	if !regexp.MustCompile(`target_service_accounts\s*=\s*\["app@io-foo\.iam\.gserviceaccount\.com"\]`).MatchString(got) {
		t.Errorf("populated target_service_accounts must be preserved\n--- got ---\n%s", got)
	}
	for _, name := range []string{"source_tags", "target_tags"} {
		if regexp.MustCompile(`(?m)^\s*` + name + `\s*=`).MatchString(got) {
			t.Errorf("empty %s must be dropped\n--- got ---\n%s", name, got)
		}
	}
}

// TestFixupComputeFirewall_OnlyAffectsGoogleComputeFirewallBlocks pins
// resourceTypeFixups keying: a sibling resource type carrying the
// same empty arrays is left untouched. Iterates all four attributes
// the fixup mutates so a partial-rekey regression (e.g. one of the
// four still applies to sibling types) is caught.
func TestFixupComputeFirewall_OnlyAffectsGoogleComputeFirewallBlocks(t *testing.T) {
	t.Parallel()
	in := []byte(`resource "google_compute_firewall" "fw" {
  source_service_accounts = []
  source_tags             = []
  target_service_accounts = []
  target_tags             = []
}

resource "google_other_resource" "extra" {
  source_service_accounts = []
  source_tags             = []
  target_service_accounts = []
  target_tags             = []
}
`)
	out, err := applyResourceTypeFixups(in)
	if err != nil {
		t.Fatal(err)
	}
	got := string(out)
	for _, name := range []string{"source_service_accounts", "source_tags", "target_service_accounts", "target_tags"} {
		// google_compute_firewall got the fixup for each attr.
		if regexp.MustCompile(`(?s)resource "google_compute_firewall" "fw"[^}]*\{[^}]*` + name + `\s*=\s*\[\]`).MatchString(got) {
			t.Errorf("google_compute_firewall's empty %s must be dropped\n--- got ---\n%s", name, got)
		}
		// google_other_resource left alone for each attr.
		if !regexp.MustCompile(`(?s)resource "google_other_resource" "extra"[^}]*\{[^}]*` + name + `\s*=\s*\[\]`).MatchString(got) {
			t.Errorf("google_other_resource's empty %s must be preserved (fixup keyed by google_compute_firewall)\n--- got ---\n%s", name, got)
		}
	}
}

// TestFixupSecretsManagerSecret_OnlyAffectsAWSSecretsManagerSecretBlocks
// pins resourceTypeFixups keying: a sibling resource type carrying
// the same attribute names (e.g. a hypothetical type with the same
// schema shape) is left untouched.
func TestFixupSecretsManagerSecret_OnlyAffectsAWSSecretsManagerSecretBlocks(t *testing.T) {
	t.Parallel()
	in := []byte(`resource "aws_secretsmanager_secret" "sm" {
  recovery_window_in_days = null
}

resource "aws_other_resource" "extra" {
  recovery_window_in_days = null
}
`)
	out, err := applyResourceTypeFixups(in)
	if err != nil {
		t.Fatal(err)
	}
	got := string(out)
	// aws_secretsmanager_secret got the fixup.
	if !regexp.MustCompile(`(?s)resource "aws_secretsmanager_secret" "sm"[^}]*\{[^}]*recovery_window_in_days\s*=\s*30\b`).MatchString(got) {
		t.Errorf("aws_secretsmanager_secret's null must be replaced with literal 30 (word-boundary)\n--- got ---\n%s", got)
	}
	// aws_other_resource left alone.
	if !regexp.MustCompile(`(?s)resource "aws_other_resource" "extra"[^}]*\{[^}]*recovery_window_in_days\s*=\s*null`).MatchString(got) {
		t.Errorf("aws_other_resource's null must be preserved (fixup keyed by aws_secretsmanager_secret)\n--- got ---\n%s", got)
	}
}

// TestFixupDBInstance_OnlyAffectsAWSDBInstanceBlocks pins
// resourceTypeFixups keying: a sibling resource type carrying the
// same attribute names is left untouched.
func TestFixupDBInstance_OnlyAffectsAWSDBInstanceBlocks(t *testing.T) {
	t.Parallel()
	in := []byte(`resource "aws_db_instance" "rds" {
  domain_dns_ips = []
}

resource "aws_other_resource" "extra" {
  domain_dns_ips = []
}
`)
	out, err := applyResourceTypeFixups(in)
	if err != nil {
		t.Fatal(err)
	}
	got := string(out)
	// aws_db_instance got the fixup.
	if regexp.MustCompile(`(?s)resource "aws_db_instance" "rds"[^}]*\{[^}]*domain_dns_ips\s*=\s*\[\]`).MatchString(got) {
		t.Errorf("aws_db_instance's empty domain_dns_ips must be dropped\n--- got ---\n%s", got)
	}
	// aws_other_resource left alone.
	if !regexp.MustCompile(`(?s)resource "aws_other_resource" "extra"[^}]*\{[^}]*domain_dns_ips\s*=\s*\[\]`).MatchString(got) {
		t.Errorf("aws_other_resource's empty domain_dns_ips must be preserved (fixup keyed by aws_db_instance)\n--- got ---\n%s", got)
	}
}

// TestFixupSNSTopic_SignatureVersionZeroDropped covers #708: broad AWS
// imports can produce signature_version = 0 for SNS topics, but the AWS
// provider validator only accepts 1 or 2. The zero carries no live-state
// information, so drop it before terraform validate.
func TestFixupSNSTopic_SignatureVersionZeroDropped(t *testing.T) {
	t.Parallel()
	in := []byte(`resource "aws_sns_topic" "topic" {
  name              = "io-f-v6e-hzw-zt-prod-luthersystems-insideout-cwm-cwm0-alarms"
  signature_version = 0
}
`)
	out, err := applyResourceTypeFixups(in)
	if err != nil {
		t.Fatal(err)
	}
	got := string(out)
	if regexp.MustCompile(`(?m)^\s*signature_version\s*=`).MatchString(got) {
		t.Errorf("signature_version = 0 must be dropped\n--- got ---\n%s", got)
	}
	if !regexp.MustCompile(`(?m)^\s*name\s*=\s*"io-f-v6e-hzw-zt-prod-luthersystems-insideout-cwm-cwm0-alarms"`).MatchString(got) {
		t.Errorf("topic name must be preserved\n--- got ---\n%s", got)
	}
}

// TestFixupSNSTopic_SignatureVersionNonZeroPreserved pins conservative
// scope: a real explicit SNS signature_version must survive. Only the
// invalid generate-config-out literal zero is normalized away.
func TestFixupSNSTopic_SignatureVersionNonZeroPreserved(t *testing.T) {
	t.Parallel()
	for _, value := range []string{"1", "2"} {
		value := value
		t.Run("version_"+value, func(t *testing.T) {
			t.Parallel()
			in := []byte(`resource "aws_sns_topic" "topic" {
  name              = "topic"
  signature_version = ` + value + `
}
`)
			out, err := applyResourceTypeFixups(in)
			if err != nil {
				t.Fatal(err)
			}
			got := string(out)
			if !regexp.MustCompile(`(?m)^\s*signature_version\s*=\s*` + value).MatchString(got) {
				t.Errorf("signature_version=%s must be preserved\n--- got ---\n%s", value, got)
			}
		})
	}
}

// TestFixupSNSTopic_OnlyAffectsAWSSNSTopicBlocks pins resource-type
// isolation: the signature_version transform belongs only to
// aws_sns_topic.
func TestFixupSNSTopic_OnlyAffectsAWSSNSTopicBlocks(t *testing.T) {
	t.Parallel()
	in := []byte(`resource "aws_sns_topic" "topic" {
  signature_version = 0
}

resource "aws_other_resource" "extra" {
  signature_version = 0
}
`)
	out, err := applyResourceTypeFixups(in)
	if err != nil {
		t.Fatal(err)
	}
	got := string(out)
	if regexp.MustCompile(`(?s)resource "aws_sns_topic" "topic"[^}]*signature_version\s*=`).MatchString(got) {
		t.Errorf("aws_sns_topic.signature_version=0 must be dropped\n--- got ---\n%s", got)
	}
	if !regexp.MustCompile(`(?s)resource "aws_other_resource" "extra"[^}]*signature_version\s*=\s*0`).MatchString(got) {
		t.Errorf("aws_other_resource.signature_version must be preserved\n--- got ---\n%s", got)
	}
}

// TestFixupKeyPair_NoPublicKeyInjectsPlaceholderAndIgnore pins the #665
// fix: an imported aws_key_pair lands with no `public_key` (EC2 never
// returns key material). The fixup injects the shared placeholder and
// pins `public_key` under lifecycle.ignore_changes.
func TestFixupKeyPair_NoPublicKeyInjectsPlaceholderAndIgnore(t *testing.T) {
	t.Parallel()
	in := []byte(`resource "aws_key_pair" "kp" {
  key_name = "alpha"
  key_type = "ed25519"
}
`)
	out, err := applyResourceTypeFixups(in)
	if err != nil {
		t.Fatal(err)
	}
	got := string(out)
	if !strings.Contains(got, imported.KeyPairPlaceholderPublicKey) {
		t.Errorf("placeholder public_key not injected\n--- got ---\n%s", got)
	}
	if !strings.Contains(got, "lifecycle") || !strings.Contains(got, "ignore_changes") {
		t.Errorf("lifecycle.ignore_changes block not added\n--- got ---\n%s", got)
	}
	if !regexp.MustCompile(`(?s)ignore_changes\s*=\s*\[[^]]*public_key`).MatchString(got) {
		t.Errorf("ignore_changes must pin public_key\n--- got ---\n%s", got)
	}
}

// TestFixupKeyPair_ExistingPublicKeyNotOverwritten pins the friendly-
// fire guard: an operator-supplied public_key must survive — only the
// ignore_changes pin is added.
func TestFixupKeyPair_ExistingPublicKeyNotOverwritten(t *testing.T) {
	t.Parallel()
	in := []byte(`resource "aws_key_pair" "kp" {
  key_name   = "alpha"
  public_key = "ssh-ed25519 REALKEYMATERIAL operator-supplied"
}
`)
	out, err := applyResourceTypeFixups(in)
	if err != nil {
		t.Fatal(err)
	}
	got := string(out)
	if !strings.Contains(got, "REALKEYMATERIAL") {
		t.Errorf("operator-supplied public_key was clobbered\n--- got ---\n%s", got)
	}
	if strings.Contains(got, imported.KeyPairPlaceholderPublicKey) {
		t.Errorf("placeholder injected over existing public_key\n--- got ---\n%s", got)
	}
	if !strings.Contains(got, "ignore_changes") {
		t.Errorf("ignore_changes pin missing\n--- got ---\n%s", got)
	}
}

// TestFixupEBSVolume_InitializationRateZeroDropped pins the #708 EBS quirk:
// generate-config-out emits volume_initialization_rate = 0, but the provider
// validates the rate in 100-300 — zero fails validate and carries no intent.
func TestFixupEBSVolume_InitializationRateZeroDropped(t *testing.T) {
	t.Parallel()
	in := []byte(`resource "aws_ebs_volume" "vol" {
  availability_zone          = "us-east-1a"
  size                       = 20
  type                       = "gp3"
  volume_initialization_rate = 0
}
`)
	out, err := applyResourceTypeFixups(in)
	if err != nil {
		t.Fatal(err)
	}
	got := string(out)
	if regexp.MustCompile(`(?m)^\s*volume_initialization_rate\s*=`).MatchString(got) {
		t.Errorf("volume_initialization_rate = 0 must be dropped\n--- got ---\n%s", got)
	}
	if !regexp.MustCompile(`(?m)^\s*size\s*=\s*20`).MatchString(got) {
		t.Errorf("size must be preserved\n--- got ---\n%s", got)
	}
}

// TestFixupEBSVolume_InitializationRateNonZeroPreserved pins conservative
// scope: a real in-range rate the operator set must survive.
func TestFixupEBSVolume_InitializationRateNonZeroPreserved(t *testing.T) {
	t.Parallel()
	in := []byte(`resource "aws_ebs_volume" "vol" {
  size                       = 20
  volume_initialization_rate = 150
}
`)
	out, err := applyResourceTypeFixups(in)
	if err != nil {
		t.Fatal(err)
	}
	got := string(out)
	if !regexp.MustCompile(`(?m)^\s*volume_initialization_rate\s*=\s*150`).MatchString(got) {
		t.Errorf("explicit volume_initialization_rate must be preserved\n--- got ---\n%s", got)
	}
	// Sibling attribute proves the fixup is selective (preserves the block),
	// not a whole-block pass-through that happens to leave the rate alone.
	if !regexp.MustCompile(`(?m)^\s*size\s*=\s*20`).MatchString(got) {
		t.Errorf("sibling size must be preserved\n--- got ---\n%s", got)
	}
}

// TestFixupNetworkInterface_OverEmissionResolved pins the #708 ENI fix on the
// exact shape generate-config-out produced for the Dario stack: every
// mutually-exclusive private_ip / ipv6 / ipv4 form emitted at once. After the
// fixup no conflicting pair survives, the populated form wins, and the
// non-settable interface_type="interface" literal is dropped.
func TestFixupNetworkInterface_OverEmissionResolved(t *testing.T) {
	t.Parallel()
	in := []byte(`resource "aws_network_interface" "eni" {
  interface_type            = "interface"
  ipv4_prefix_count         = 0
  ipv4_prefixes             = []
  ipv6_address_count        = 0
  ipv6_address_list         = []
  ipv6_address_list_enabled = null
  ipv6_addresses            = []
  ipv6_prefix_count         = 0
  ipv6_prefixes             = []
  private_ip                = "10.1.134.121"
  private_ip_list           = ["10.1.134.121"]
  private_ip_list_enabled   = null
  private_ips               = ["10.1.134.121"]
  private_ips_count         = 0
  subnet_id                 = "subnet-0e866663c4c5ad4d9"
}
`)
	out, err := applyResourceTypeFixups(in)
	if err != nil {
		t.Fatal(err)
	}
	got := string(out)
	// The *_list interface is always the redundant alternative form.
	for _, dropped := range []string{
		"private_ip_list", "private_ip_list_enabled",
		"ipv6_address_list", "ipv6_address_list_enabled",
	} {
		if regexp.MustCompile(`(?m)^\s*` + dropped + `\s*=`).MatchString(got) {
			t.Errorf("%s must be dropped (conflicts with plural form)\n--- got ---\n%s", dropped, got)
		}
	}
	// Populated private_ips carries intent — keep it, drop its zero count.
	if !regexp.MustCompile(`(?m)^\s*private_ips\s*=\s*\["10.1.134.121"\]`).MatchString(got) {
		t.Errorf("populated private_ips must be preserved\n--- got ---\n%s", got)
	}
	if regexp.MustCompile(`(?m)^\s*private_ips_count\s*=`).MatchString(got) {
		t.Errorf("private_ips_count = 0 must be dropped (private_ips carries intent)\n--- got ---\n%s", got)
	}
	// Empty ipv6/ipv4 list+count pairs carry no intent — both dropped.
	for _, dropped := range []string{
		"ipv6_addresses", "ipv6_address_count",
		"ipv4_prefixes", "ipv4_prefix_count",
		"ipv6_prefixes", "ipv6_prefix_count",
	} {
		if regexp.MustCompile(`(?m)^\s*` + dropped + `\s*=`).MatchString(got) {
			t.Errorf("%s must be dropped (empty/zero, no intent)\n--- got ---\n%s", dropped, got)
		}
	}
	// Non-settable describe literal interface_type="interface" dropped.
	if regexp.MustCompile(`(?m)^\s*interface_type\s*=`).MatchString(got) {
		t.Errorf("interface_type=\"interface\" must be dropped\n--- got ---\n%s", got)
	}
	// Real data preserved.
	if !regexp.MustCompile(`(?m)^\s*subnet_id\s*=`).MatchString(got) {
		t.Errorf("subnet_id must be preserved\n--- got ---\n%s", got)
	}
	// The singular private_ip does NOT conflict with private_ips (no
	// ConflictsWith in the provider schema) and the surviving Dario ENI
	// carries both, so the fixup must leave it untouched. Pins the contract
	// against a "tidy up the redundant singular" regression.
	if !regexp.MustCompile(`(?m)^\s*private_ip\s*=\s*"10.1.134.121"`).MatchString(got) {
		t.Errorf("singular private_ip must be preserved\n--- got ---\n%s", got)
	}
}

// TestFixupNetworkInterface_PopulatedCountWinsOverEmptyList pins the other
// branch of resolveENIListCountConflict: a non-zero count with an empty list
// keeps the count and drops the list.
func TestFixupNetworkInterface_PopulatedCountWinsOverEmptyList(t *testing.T) {
	t.Parallel()
	in := []byte(`resource "aws_network_interface" "eni" {
  ipv6_addresses     = []
  ipv6_address_count = 2
}
`)
	out, err := applyResourceTypeFixups(in)
	if err != nil {
		t.Fatal(err)
	}
	got := string(out)
	if regexp.MustCompile(`(?m)^\s*ipv6_addresses\s*=`).MatchString(got) {
		t.Errorf("empty ipv6_addresses must be dropped when the count carries intent\n--- got ---\n%s", got)
	}
	if !regexp.MustCompile(`(?m)^\s*ipv6_address_count\s*=\s*2`).MatchString(got) {
		t.Errorf("non-zero ipv6_address_count must be preserved\n--- got ---\n%s", got)
	}
}

// TestFixupNetworkInterface_NullStringInterfaceTypeDropped pins the Dario
// final-HCL path: older enriched attrs can carry `interface_type` as the string
// literal "null". The AWS provider rejects that value, so the fixup treats it
// like an absent describe value and drops it.
func TestFixupNetworkInterface_NullStringInterfaceTypeDropped(t *testing.T) {
	t.Parallel()
	in := []byte(`resource "aws_network_interface" "eni" {
  provider       = aws.imported
  interface_type = "null"
  subnet_id      = "subnet-0e866663c4c5ad4d9"
}
`)
	out, err := NormalizeImportedHCL(in)
	if err != nil {
		t.Fatal(err)
	}
	got := string(out)
	if regexp.MustCompile(`(?m)^\s*interface_type\s*=`).MatchString(got) {
		t.Errorf("interface_type=\"null\" must be dropped\n--- got ---\n%s", got)
	}
	if !regexp.MustCompile(`(?m)^\s*provider\s*=\s*aws.imported`).MatchString(got) {
		t.Errorf("provider = aws.imported must be preserved\n--- got ---\n%s", got)
	}
	if !regexp.MustCompile(`(?m)^\s*subnet_id\s*=`).MatchString(got) {
		t.Errorf("subnet_id must be preserved\n--- got ---\n%s", got)
	}
}

// TestFixupNetworkInterface_ServiceManagedTypePreservedForPrune pins the
// division of labor: the fixup only drops the standard "interface" literal.
// Service-managed values (nat_gateway, …) must survive so pruneUnimportable
// can drop the whole resource.
func TestFixupNetworkInterface_ServiceManagedTypePreservedForPrune(t *testing.T) {
	t.Parallel()
	in := []byte(`resource "aws_network_interface" "eni" {
  interface_type = "nat_gateway"
}
`)
	out, err := applyResourceTypeFixups(in)
	if err != nil {
		t.Fatal(err)
	}
	got := string(out)
	if !regexp.MustCompile(`(?m)^\s*interface_type\s*=\s*"nat_gateway"`).MatchString(got) {
		t.Errorf("service-managed interface_type must be preserved for pruneUnimportable\n--- got ---\n%s", got)
	}
}

// TestNormalizeImportedHCL_ResolvesBackfilledConflicts pins the #708 reverse-
// import emit fix. The composer's final imported.tf is built from
// plan-backfilled attributes (BackfillImportedAttrsFromPlan), which re-add
// mutually-exclusive provider attrs genconfig already resolved — here both the
// ENI (private_ip_list + private_ips) and ALB (subnet_mapping + subnets)
// families, on imported.tf-shaped blocks carrying `provider = aws.imported`.
// NormalizeImportedHCL must drop the conflicting forms so the final
// `terraform validate` passes.
func TestNormalizeImportedHCL_ResolvesBackfilledConflicts(t *testing.T) {
	t.Parallel()
	in := []byte(`resource "aws_network_interface" "eni" {
  provider        = aws.imported
  private_ip      = "10.1.134.121"
  private_ip_list = ["10.1.134.121"]
  private_ips     = ["10.1.134.121"]
  subnet_id       = "subnet-0e866663c4c5ad4d9"
}

resource "aws_lb" "alb" {
  provider = aws.imported
  name     = "io-alb"
  subnets  = ["subnet-08b4ceeaf7cbeccdb", "subnet-0a9e275a33c1d279f"]
  subnet_mapping {
    allocation_id        = ""
    ipv6_address         = ""
    outpost_id           = ""
    private_ipv4_address = ""
    subnet_id            = "subnet-08b4ceeaf7cbeccdb"
  }
  subnet_mapping {
    allocation_id        = ""
    ipv6_address         = ""
    outpost_id           = ""
    private_ipv4_address = ""
    subnet_id            = "subnet-0a9e275a33c1d279f"
  }
}
`)
	out, err := NormalizeImportedHCL(in)
	if err != nil {
		t.Fatal(err)
	}
	got := string(out)
	// ENI: conflicting private_ip_list dropped, private_ips + singular kept.
	if regexp.MustCompile(`(?m)^\s*private_ip_list\s*=`).MatchString(got) {
		t.Errorf("private_ip_list must be dropped from imported.tf\n--- got ---\n%s", got)
	}
	if !regexp.MustCompile(`(?m)^\s*private_ips\s*=`).MatchString(got) {
		t.Errorf("private_ips must be preserved\n--- got ---\n%s", got)
	}
	// ALB: unpinned subnet_mapping blocks dropped, subnets kept.
	if strings.Contains(got, "subnet_mapping") {
		t.Errorf("unpinned subnet_mapping must be dropped from imported.tf\n--- got ---\n%s", got)
	}
	if !regexp.MustCompile(`(?m)^\s*subnets\s*=`).MatchString(got) {
		t.Errorf("subnets must be preserved\n--- got ---\n%s", got)
	}
	// The aliased provider attribute must be left untouched.
	if !regexp.MustCompile(`(?m)^\s*provider\s*=\s*aws.imported`).MatchString(got) {
		t.Errorf("provider = aws.imported must be preserved\n--- got ---\n%s", got)
	}
}

// TestFixupIAMRole_DropsNamePrefixWhenNameSet: generate-config-out emits both
// name and name_prefix for an imported aws_iam_role, which the provider rejects
// as mutually exclusive. The fixup keeps the explicit name and drops the
// derived name_prefix.
func TestFixupIAMRole_DropsNamePrefixWhenNameSet(t *testing.T) {
	t.Parallel()
	in := []byte(`resource "aws_iam_role" "r" {
  name        = "io-eks0-cluster-2026"
  name_prefix = "io-eks0-cluster-"
  path        = "/"
}
`)
	out, err := applyResourceTypeFixups(in)
	if err != nil {
		t.Fatal(err)
	}
	got := string(out)
	if strings.Contains(got, "name_prefix") {
		t.Errorf("name_prefix must be dropped when name is set\n--- got ---\n%s", got)
	}
	if !regexp.MustCompile(`(?m)^\s*name\s*=\s*"io-eks0-cluster-2026"`).MatchString(got) {
		t.Errorf("explicit name must be preserved\n--- got ---\n%s", got)
	}
}

// TestFixupIAMRole_KeepsNamePrefixAlone guards friendly-fire: name_prefix on
// its own (no name) must be preserved.
func TestFixupIAMRole_KeepsNamePrefixAlone(t *testing.T) {
	t.Parallel()
	in := []byte(`resource "aws_iam_role" "r" {
  name_prefix = "io-eks0-cluster-"
  path        = "/"
}
`)
	out, err := applyResourceTypeFixups(in)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(out), "name_prefix") {
		t.Errorf("name_prefix must be kept when name is absent\n--- got ---\n%s", out)
	}
}

// TestFixupInstance_DropsTopLevelNetworkArgsWithPrimaryENI: when a
// primary_network_interface block is present, every conflicting top-level
// network attribute is dropped while the interface block and non-network attrs
// survive.
func TestFixupInstance_DropsTopLevelNetworkArgsWithPrimaryENI(t *testing.T) {
	t.Parallel()
	in := []byte(`resource "aws_instance" "i" {
  instance_type               = "t3.micro"
  associate_public_ip_address = true
  private_ip                  = "10.1.134.121"
  secondary_private_ips       = []
  security_groups             = []
  source_dest_check           = true
  subnet_id                   = "subnet-0e866663c4c5ad4d9"
  vpc_security_group_ids      = ["sg-1"]
  ipv6_address_count          = 0
  ipv6_addresses              = []
  primary_network_interface {
    network_interface_id = "eni-0071933677a6be65f"
  }
}
`)
	out, err := applyResourceTypeFixups(in)
	if err != nil {
		t.Fatal(err)
	}
	got := string(out)
	for _, banned := range []string{
		"associate_public_ip_address", "private_ip", "secondary_private_ips",
		"security_groups", "source_dest_check", "subnet_id",
		"vpc_security_group_ids", "ipv6_address_count", "ipv6_addresses",
	} {
		if regexp.MustCompile(`(?m)^\s*` + banned + `\s*=`).MatchString(got) {
			t.Errorf("%s must be dropped when primary_network_interface is present\n--- got ---\n%s", banned, got)
		}
	}
	if !strings.Contains(got, "primary_network_interface") || !strings.Contains(got, "eni-0071933677a6be65f") {
		t.Errorf("primary_network_interface block must be preserved\n--- got ---\n%s", got)
	}
	if !strings.Contains(got, "instance_type") {
		t.Errorf("non-network attrs must be preserved\n--- got ---\n%s", got)
	}
}

// TestFixupInstance_KeepsNetworkArgsWithoutPrimaryENI guards: without a
// primary ENI, top-level network attrs stay; only the empty ipv6 count/addresses
// pair is reconciled.
func TestFixupInstance_KeepsNetworkArgsWithoutPrimaryENI(t *testing.T) {
	t.Parallel()
	in := []byte(`resource "aws_instance" "i" {
  instance_type               = "t3.micro"
  associate_public_ip_address = true
  ipv6_address_count          = 0
  ipv6_addresses              = []
}
`)
	out, err := applyResourceTypeFixups(in)
	if err != nil {
		t.Fatal(err)
	}
	got := string(out)
	if !strings.Contains(got, "associate_public_ip_address") {
		t.Errorf("associate_public_ip_address must be kept without a primary ENI\n--- got ---\n%s", got)
	}
	if strings.Contains(got, "ipv6_address_count") || strings.Contains(got, "ipv6_addresses") {
		t.Errorf("empty ipv6 count/addresses pair must be dropped\n--- got ---\n%s", got)
	}
}

// TestFixupMetricAlarm_DropsZeroOrphans: datapoints_to_alarm = 0 (min 1) and an
// orphan evaluation_interval = 0 (no evaluation_criteria sibling) are dropped;
// other attrs survive.
func TestFixupMetricAlarm_DropsZeroOrphans(t *testing.T) {
	t.Parallel()
	in := []byte(`resource "aws_cloudwatch_metric_alarm" "a" {
  alarm_name          = "sqs-backlog"
  comparison_operator = "GreaterThanThreshold"
  evaluation_periods  = 1
  datapoints_to_alarm = 0
  evaluation_interval = 0
}
`)
	out, err := applyResourceTypeFixups(in)
	if err != nil {
		t.Fatal(err)
	}
	got := string(out)
	if strings.Contains(got, "datapoints_to_alarm") {
		t.Errorf("datapoints_to_alarm = 0 must be dropped\n--- got ---\n%s", got)
	}
	if strings.Contains(got, "evaluation_interval") {
		t.Errorf("orphan evaluation_interval = 0 must be dropped\n--- got ---\n%s", got)
	}
	if !regexp.MustCompile(`(?m)^\s*evaluation_periods\s*=\s*1`).MatchString(got) {
		t.Errorf("evaluation_periods must be preserved\n--- got ---\n%s", got)
	}
}

// TestFixupMetricAlarm_KeepsRealAndAnomalyValues guards: a real
// datapoints_to_alarm and an evaluation_interval paired with evaluation_criteria
// (anomaly-detection alarm) are preserved.
func TestFixupMetricAlarm_KeepsRealAndAnomalyValues(t *testing.T) {
	t.Parallel()
	in := []byte(`resource "aws_cloudwatch_metric_alarm" "a" {
  alarm_name          = "x"
  datapoints_to_alarm = 2
  evaluation_interval = 60
  evaluation_criteria = "criteria"
}
`)
	out, err := applyResourceTypeFixups(in)
	if err != nil {
		t.Fatal(err)
	}
	got := string(out)
	if !regexp.MustCompile(`(?m)^\s*datapoints_to_alarm\s*=\s*2`).MatchString(got) {
		t.Errorf("real datapoints_to_alarm must be kept\n--- got ---\n%s", got)
	}
	if !regexp.MustCompile(`(?m)^\s*evaluation_interval\s*=\s*60`).MatchString(got) {
		t.Errorf("evaluation_interval with sibling evaluation_criteria must be kept\n--- got ---\n%s", got)
	}
}

// TestFixupDefaultNetworkACL_InjectsIgnoreChanges pins the core contract: an
// imported aws_default_network_acl carrying no lifecycle block gets
// `lifecycle { ignore_changes = [egress, ingress] }` injected. This is the
// fix for the only non-tag drift in a real whole-account import — imported.tf
// is emitted from scalar attributes (composer.EmitImportedTF), which drops the
// nested egress/ingress rule blocks, so without ignore_changes terraform plans
// to DELETE the live default allow-all rules.
//
// The references MUST be bare identifiers (egress, ingress), not quoted
// strings — terraform 1.5+ deprecates the quoted form with a per-plan warning.
// The test asserts the bare form is present AND the quoted form is absent.
func TestFixupDefaultNetworkACL_InjectsIgnoreChanges(t *testing.T) {
	t.Parallel()
	in := []byte(`resource "aws_default_network_acl" "default" {
  default_network_acl_id = "acl-0123456789abcdef0"
  tags = {
    "luther.provenance" = "imported"
  }
}
`)
	out, err := applyResourceTypeFixups(in)
	if err != nil {
		t.Fatal(err)
	}
	got := string(out)
	if !strings.Contains(got, "lifecycle {") {
		t.Errorf("lifecycle block not injected\n--- got ---\n%s", got)
	}
	if !regexp.MustCompile(`ignore_changes\s*=\s*\[egress,\s+ingress,\s+subnet_ids\]`).MatchString(got) {
		t.Errorf("ignore_changes must be the bare-identifier list [egress, ingress]\n--- got ---\n%s", got)
	}
	// Bare identifiers, NOT quoted strings — terraform 1.5+ deprecates quoting.
	if strings.Contains(got, `"egress"`) || strings.Contains(got, `"ingress"`) {
		t.Errorf("ignore_changes refs must be bare identifiers, not quoted strings\n--- got ---\n%s", got)
	}
}

// TestFixupDefaultNetworkACL_Idempotent pins the idempotency guard:
// NormalizeImportedHCL re-runs the resource-type fixups over already-fixed
// generated.tf, so a second pass — and a block that already carries a
// lifecycle block — must NOT append a duplicate lifecycle block.
func TestFixupDefaultNetworkACL_Idempotent(t *testing.T) {
	t.Parallel()

	// (a) Running the fixup twice over a fresh block adds exactly one
	// lifecycle block.
	in := []byte(`resource "aws_default_network_acl" "default" {
  default_network_acl_id = "acl-0123456789abcdef0"
}
`)
	once, err := applyResourceTypeFixups(in)
	if err != nil {
		t.Fatal(err)
	}
	twice, err := applyResourceTypeFixups(once)
	if err != nil {
		t.Fatal(err)
	}
	if n := strings.Count(string(twice), "lifecycle {"); n != 1 {
		t.Errorf("re-running fixups must not add a second lifecycle block, got %d\n--- got ---\n%s", n, string(twice))
	}

	// (b) A block that already carries a lifecycle block (e.g. cleanGenerated
	// emitted `ignore_changes = [tags]`) MERGES egress/ingress into the
	// existing set rather than skipping — no second lifecycle block, the
	// operator's existing entries are preserved, AND the rule protection is
	// still applied. Skipping here would leave the default NACL's egress/ingress
	// unprotected (the bug this guards against).
	withLifecycle := []byte(`resource "aws_default_network_acl" "default" {
  default_network_acl_id = "acl-0123456789abcdef0"
  lifecycle {
    ignore_changes = [tags]
  }
}
`)
	out, err := applyResourceTypeFixups(withLifecycle)
	if err != nil {
		t.Fatal(err)
	}
	got := string(out)
	if n := strings.Count(got, "lifecycle {"); n != 1 {
		t.Errorf("existing lifecycle block must not be duplicated, got %d\n--- got ---\n%s", n, got)
	}
	// Existing entry preserved AND egress/ingress merged in: [tags, egress, ingress].
	if !regexp.MustCompile(`ignore_changes\s*=\s*\[tags,\s+egress,\s+ingress,\s+subnet_ids\]`).MatchString(got) {
		t.Errorf("existing ignore_changes=[tags] must merge to [tags, egress, ingress]\n--- got ---\n%s", got)
	}

	// (c) Re-running over the merged output is stable — no duplicate egress/
	// ingress entries creep in.
	stable, err := applyResourceTypeFixups(out)
	if err != nil {
		t.Fatal(err)
	}
	if !regexp.MustCompile(`ignore_changes\s*=\s*\[tags,\s+egress,\s+ingress,\s+subnet_ids\]`).MatchString(string(stable)) {
		t.Errorf("re-run must be idempotent (no duplicate egress/ingress)\n--- got ---\n%s", string(stable))
	}
}

// TestFixupDefaultNetworkACL_WiredViaNormalizeImportedHCL proves the
// resourceTypeFixups map registration works end to end through the exported
// reverse-import entry point (NormalizeImportedHCL) — not just the internal
// applyResourceTypeFixups — over a full resource document.
func TestFixupDefaultNetworkACL_WiredViaNormalizeImportedHCL(t *testing.T) {
	t.Parallel()
	in := []byte(`resource "aws_default_network_acl" "default" {
  default_network_acl_id = "acl-0123456789abcdef0"
  subnet_ids             = ["subnet-aaaa", "subnet-bbbb"]
  tags = {
    "luther.provenance" = "imported"
  }
}
`)
	out, err := NormalizeImportedHCL(in)
	if err != nil {
		t.Fatal(err)
	}
	got := string(out)
	if !strings.Contains(got, "lifecycle {") {
		t.Errorf("NormalizeImportedHCL did not inject lifecycle block — map registration not wired\n--- got ---\n%s", got)
	}
	if !regexp.MustCompile(`ignore_changes\s*=\s*\[egress,\s+ingress,\s+subnet_ids\]`).MatchString(got) {
		t.Errorf("ignore_changes = [egress, ingress] missing after NormalizeImportedHCL\n--- got ---\n%s", got)
	}
}
