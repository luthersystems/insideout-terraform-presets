package reverseimport

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/luthersystems/insideout-terraform-presets/cmd/insideout-import/depchase"
	"github.com/luthersystems/insideout-terraform-presets/cmd/insideout-import/genconfig"
	"github.com/luthersystems/insideout-terraform-presets/pkg/composer/imported"
	"github.com/luthersystems/insideout-terraform-presets/pkg/reverseimport/job"
)

const (
	edgeTestLambdaAddr = "aws_lambda_function.e2e_867_bounded_fn"
	edgeTestRoleAddr   = "aws_iam_role.e2e_867_bounded_role"
	edgeTestRoleARN    = "arn:aws:iam::123456789012:role/e2e_867_bounded_role"
)

// lambdaRoleDiscoverer answers the dependency chase's DiscoverByID for the
// Lambda's execution role, the shape of the staging control run of #867.
type lambdaRoleDiscoverer struct{}

func (lambdaRoleDiscoverer) DiscoverByID(_ context.Context, tfType, id, _, _ string) (imported.ImportedResource, error) {
	if tfType != "aws_iam_role" {
		return imported.ImportedResource{}, nil
	}
	return imported.ImportedResource{Identity: imported.ResourceIdentity{
		Cloud:     "aws",
		Type:      "aws_iam_role",
		Address:   edgeTestRoleAddr,
		ImportID:  "e2e_867_bounded_role",
		AccountID: "123456789012",
		NativeIDs: map[string]string{"arn": edgeTestRoleARN, "name": "e2e_867_bounded_role"},
	}}, nil
}

// lambdaRoleGenconfig renders the Lambda with its role as a literal ARN, and,
// once the chase has added the role, the role block with the Lambda's role
// rewritten to a reference, as genconfig's crossref pass does.
func lambdaRoleGenconfig(_ context.Context, opts genconfig.Options, resources []imported.ImportedResource) (*genconfig.Result, error) {
	if err := os.MkdirAll(opts.Workdir, 0o755); err != nil {
		return nil, err
	}
	hasRole := false
	for _, r := range resources {
		if r.Identity.Address == edgeTestRoleAddr {
			hasRole = true
		}
	}
	body := "resource \"aws_lambda_function\" \"e2e_867_bounded_fn\" {\n  function_name = \"e2e_867_bounded_fn\"\n  role = \"" + edgeTestRoleARN + "\"\n}\n"
	if hasRole {
		body = "resource \"aws_lambda_function\" \"e2e_867_bounded_fn\" {\n  function_name = \"e2e_867_bounded_fn\"\n  role = aws_iam_role.e2e_867_bounded_role.arn\n}\n" +
			"resource \"aws_iam_role\" \"e2e_867_bounded_role\" {\n  name = \"e2e_867_bounded_role\"\n}\n"
	}
	generatedPath := filepath.Join(opts.Workdir, "generated.tf")
	if err := os.WriteFile(generatedPath, []byte(body), 0o644); err != nil {
		return nil, err
	}
	out := make([]imported.ImportedResource, len(resources))
	copy(out, resources)
	return &genconfig.Result{GeneratedPath: generatedPath, Resources: out}, nil
}

func lambdaRoleRequest() job.Request {
	return job.Request{
		Version: job.Version,
		Resources: []job.ResourceSpec{{
			Identity: imported.ResourceIdentity{
				Cloud:     "aws",
				Type:      "aws_lambda_function",
				Address:   edgeTestLambdaAddr,
				ImportID:  "e2e_867_bounded_fn",
				Region:    "us-east-1",
				AccountID: "123456789012",
			},
			Tier:   imported.TierImportedFlat,
			Source: imported.SourceImporter,
		}},
	}
}

func readGraphJSON(t *testing.T, dir string) []depchase.GraphEdge {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(dir, graphJSONFile))
	if err != nil {
		t.Fatalf("read graph.json: %v", err)
	}
	var edges []depchase.GraphEdge
	if err := json.Unmarshal(raw, &edges); err != nil {
		t.Fatalf("graph.json is not an edge array: %v (%s)", err, raw)
	}
	if edges == nil {
		t.Fatalf("graph.json is %s, want a JSON array", raw)
	}
	return edges
}

func hasDebugArtifact(result job.Result, name string) bool {
	for _, a := range result.Artifacts.Debug {
		if filepath.Base(a.Path) == name {
			return true
		}
	}
	return false
}

// TestRun_UnboundedChaseWritesConsumerEdge is the engine half of #968: with
// the bound-closure opt-in off, the chase adopts the Lambda's execution role,
// and graph.json must carry the lambda -> role edge for every consumer that
// imported.json names in the role's pulled_in_by, which is what reliable's
// reverse-closure-check reads.
func TestRun_UnboundedChaseWritesConsumerEdge(t *testing.T) {
	dir := t.TempDir()
	result, err := Run(context.Background(), lambdaRoleRequest(), Options{
		OutputDir:  dir,
		Discoverer: lambdaRoleDiscoverer{},
		deps: deps{
			runGenconfig: lambdaRoleGenconfig,
			runDriftfix:  fakeDriftfix,
			runDepChase:  depchase.Run,
			tf:           fakeTerraformRunner{importCount: 2},
		},
	})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}

	raw, err := os.ReadFile(filepath.Join(dir, importedJSONFile))
	if err != nil {
		t.Fatal(err)
	}
	var importedSet []imported.ImportedResource
	if err := json.Unmarshal(raw, &importedSet); err != nil {
		t.Fatal(err)
	}
	var role *imported.ImportedResource
	for i := range importedSet {
		if importedSet[i].Identity.Address == edgeTestRoleAddr {
			role = &importedSet[i]
		}
	}
	if role == nil || role.PulledInBy == nil || role.PulledInBy.Reason != imported.PulledInReasonDependencyChase {
		t.Fatalf("role not adopted by the dependency chase in imported.json: %+v", role)
	}

	edges := map[depchase.GraphEdge]bool{}
	for _, e := range readGraphJSON(t, dir) {
		edges[e] = true
	}
	for _, c := range role.PulledInBy.Consumers {
		if !edges[depchase.GraphEdge{From: c, To: edgeTestRoleAddr}] {
			t.Errorf("graph.json has no edge %s -> %s; edges=%v", c, edgeTestRoleAddr, edges)
		}
	}
	if !edges[depchase.GraphEdge{From: edgeTestLambdaAddr, To: edgeTestRoleAddr}] {
		t.Errorf("graph.json has no lambda -> role edge; edges=%v", edges)
	}
	if !hasDebugArtifact(result, graphJSONFile) {
		t.Errorf("graph.json is not listed in the result's debug artifacts: %+v", result.Artifacts.Debug)
	}
}

// TestRun_WritesGraphJSONWithoutEdges pins the other half of #968: graph.json
// is written on every run, as [] when the chase adopted nothing, so it is a
// file the job runner can always collect. Before, it was written only when
// the chase found an edge, so ui-core marked it a conditional artifact and
// never uploaded it, and reliable's reverse-closure-check saw no edges even
// for a run whose chase adopted a dependency.
func TestRun_WritesGraphJSONWithoutEdges(t *testing.T) {
	dir := t.TempDir()
	result, err := Run(context.Background(), job.Request{
		Version: job.Version,
		Resources: []job.ResourceSpec{{
			Identity: imported.ResourceIdentity{
				Cloud:    "aws",
				Type:     "aws_sqs_queue",
				Address:  "aws_sqs_queue.orders",
				ImportID: "https://sqs.us-east-1.amazonaws.com/123/orders",
				Region:   "us-east-1",
			},
			Tier:   imported.TierImportedFlat,
			Source: imported.SourceImporter,
		}},
	}, Options{
		OutputDir:  dir,
		Discoverer: stubByIDDiscoverer{},
		deps: deps{
			runGenconfig: fakeGenconfig,
			runDriftfix:  fakeDriftfix,
			runDepChase:  fakeDepChase,
			tf:           fakeTerraformRunner{},
		},
	})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if edges := readGraphJSON(t, dir); len(edges) != 0 {
		t.Errorf("graph.json edges=%v, want []", edges)
	}
	if !hasDebugArtifact(result, graphJSONFile) {
		t.Errorf("graph.json is not listed in the result's debug artifacts: %+v", result.Artifacts.Debug)
	}
}

// badPlanJSONRunner is a terraform runner whose `terraform show -json`
// output is valid JSON (so it redacts and is written as tfplan.json) but
// names a plan format tfjson rejects, so Run returns from inside the final
// plan loop when job.DecodeTerraformPlan fails.
type badPlanJSONRunner struct{ fakeTerraformRunner }

func (badPlanJSONRunner) ShowPlanJSON(context.Context, string, string) ([]byte, error) {
	return []byte(`{"format_version":"99.0","terraform_version":"1.13.0"}`), nil
}

// TestRun_WritesGraphJSONWhenFinalPlanFails pins that graph.json is written
// next to imported.json, right after the chase. A run that returns from
// inside the final plan loop (here: plan JSON that does not decode) must
// still leave graph.json with the chase's lambda -> role edge, or the
// output set holds imported.json with a pulled-in role and no edge for it.
func TestRun_WritesGraphJSONWhenFinalPlanFails(t *testing.T) {
	dir := t.TempDir()
	_, err := Run(context.Background(), lambdaRoleRequest(), Options{
		OutputDir:  dir,
		Discoverer: lambdaRoleDiscoverer{},
		deps: deps{
			runGenconfig: lambdaRoleGenconfig,
			runDriftfix:  fakeDriftfix,
			runDepChase:  depchase.Run,
			tf:           badPlanJSONRunner{},
		},
	})
	if err == nil || !strings.Contains(err.Error(), "decode terraform plan JSON") {
		t.Fatalf("Run error = %v; want the in-loop decode terraform plan JSON error", err)
	}
	if _, statErr := os.Stat(filepath.Join(dir, importedJSONFile)); statErr != nil {
		t.Fatalf("imported.json not written before the plan failure: %v", statErr)
	}
	edges := map[depchase.GraphEdge]bool{}
	for _, e := range readGraphJSON(t, dir) {
		edges[e] = true
	}
	if !edges[depchase.GraphEdge{From: edgeTestLambdaAddr, To: edgeTestRoleAddr}] {
		t.Errorf("graph.json has no lambda -> role edge after a final plan failure; edges=%v", edges)
	}
}
