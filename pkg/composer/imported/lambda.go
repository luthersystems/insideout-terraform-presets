package imported

// LambdaCodeAttrs are the aws_lambda_function deployment-package
// attributes that an imported function cannot reproduce locally — the
// code lives in AWS, not on disk.
//
// The provider schema requires exactly one of filename / image_uri /
// s3_bucket, so the genconfig fixup injects a placeholder `filename` to
// make the generated block valid. Both that fixup and the composer's
// imported.tf emitter then pin every attribute below under
// `lifecycle { ignore_changes }` so `terraform apply` never (a) reads
// the nonexistent placeholder file, nor (b) re-uploads a placeholder
// over the live function's real code. Without the pin, importing a
// Lambda either fails the apply or destroys its code (#652).
//
// Declared here, in the shared IR package, so the genconfig fixup and
// the composer emitter pin the identical set — a drift between the two
// would reintroduce the bug.
var LambdaCodeAttrs = []string{
	"filename",
	"image_uri",
	"s3_bucket",
	"s3_key",
	"s3_object_version",
	"source_code_hash",
}

// LambdaNonRefreshableAttrs are the aws_lambda_function arguments that
// have a provider default but that the provider never reads back, so an
// import leaves them null in state and the first plan diffs them to the
// default whatever the config says (#967).
//
// publish (Optional, Default false): resourceFunctionRead never sets it,
// and the provider's own import tests list it under
// ImportStateVerifyIgnore. The SDKv2 diff compares the null in state with
// the default, so `publish = null`, `publish = false` and no attribute all
// plan `publish: null -> false`. Only lifecycle.ignore_changes, which
// Terraform core re-applies to a legacy-SDK provider's planned state,
// keeps the import a no-op.
//
// publish_to is not listed: it has no default, so null in state and null
// in config plan clean. skip_destroy has a default too, but the provider's
// read copies it into state, so it plans clean.
var LambdaNonRefreshableAttrs = []string{
	"publish",
}

// LambdaIgnoreChangesAttrs is the full lifecycle.ignore_changes set for
// an imported aws_lambda_function: the code attributes plus the
// non-refreshable ones. The genconfig fixup and the composer's
// imported.tf emitter both pin exactly this list.
var LambdaIgnoreChangesAttrs = append(append([]string{}, LambdaCodeAttrs...), LambdaNonRefreshableAttrs...)

// LambdaPlaceholderFilename is the value pinned on
// `aws_lambda_function.filename` for an imported zip-package function
// whose deployment package cannot be reproduced locally (the code lives
// in AWS, not on disk, and lambda:GetFunction returns only a short-lived
// presigned URL — not the operator's original source).
//
// The provider's schema rule requires exactly one of filename /
// image_uri / s3_bucket; an imported zip function has none, so both the
// genconfig fixup (terraform-driven path) and the composer's imported.tf
// emitter (SDK-enrich path) inject this placeholder to satisfy the rule.
// It is always paired with `lifecycle { ignore_changes = LambdaIgnoreChangesAttrs }`
// so `terraform apply` never reads the nonexistent file nor re-uploads
// the placeholder over the live function's real code (#652).
//
// terraform validate / plan does not open the file — that happens only
// at apply/build time, which the ignore_changes pin prevents — so the
// path may point at a file that does not exist. A neutral, unmistakable
// name keeps the generated stack self-documenting.
//
// Declared here, in the shared IR package, so the genconfig fixup and
// the composer emitter inject the identical value.
const LambdaPlaceholderFilename = "lambda_placeholder.zip"
