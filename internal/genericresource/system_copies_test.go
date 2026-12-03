package genericresource

import (
	"context"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-go/tftypes"

	"terraform-provider-verity/internal/spec"
)

const testCopy = "~10G_5 port_indentured_10GRack-1-76_98306_0"

func copyResource(t *testing.T, policy spec.SystemCopies) (*Resource, *readRuntime) {
	t.Helper()
	runtime := &readRuntime{mode: "campus"}
	r := secretResource(t, runtime)
	r.spec.TerraformType = "verity_bundle"
	r.spec.SystemCopies = policy
	return r, runtime
}

func copyState(t *testing.T, r *Resource, name string) tfsdk.State {
	t.Helper()
	state := tfsdk.State{Schema: r.schema}
	if diags := r.setState(context.Background(), &state, secretValues(map[string]attr.Value{"name": types.StringValue(name)})); diags.HasError() {
		t.Fatal(diags)
	}
	return state
}

func copyPlan(t *testing.T, r *Resource, name string) tfsdk.Plan {
	t.Helper()
	state := copyState(t, r, name)
	return tfsdk.Plan{Schema: r.schema, Raw: state.Raw}
}

func requireCopyError(t *testing.T, diagnostics diag.Diagnostics, name string) {
	t.Helper()
	if !diagnostics.HasError() || diagnostics[0].Summary() != "System copy can't be managed by Terraform" ||
		!strings.Contains(diagnostics[0].Detail(), `verity_bundle "`+name+`" is a system copy (Override Provisioning)`) ||
		!strings.Contains(diagnostics[0].Detail(), "removed block with destroy = false") {
		t.Fatalf("want the system copy error for %q, got %v", name, diagnostics)
	}
}

func TestPlanRejectsASystemCopyForCreateAndForAnExistingCopy(t *testing.T) {
	t.Parallel()
	r, _ := copyResource(t, spec.SystemCopiesIndentured)
	plan := copyPlan(t, r, testCopy)

	create := resource.ModifyPlanResponse{Plan: plan}
	r.ModifyPlan(context.Background(), resource.ModifyPlanRequest{Plan: plan, State: tfsdk.State{Schema: r.schema, Raw: tftypes.NewValue(r.schema.Type().TerraformType(context.Background()), nil)}}, &create)
	requireCopyError(t, create.Diagnostics, testCopy)

	existing := resource.ModifyPlanResponse{Plan: plan}
	r.ModifyPlan(context.Background(), resource.ModifyPlanRequest{Plan: plan, State: copyState(t, r, testCopy)}, &existing)
	requireCopyError(t, existing.Diagnostics, testCopy)
}

func TestPlanLetsADestroyOfASystemCopyThrough(t *testing.T) {
	t.Parallel()
	r, _ := copyResource(t, spec.SystemCopiesIndentured)
	null := tfsdk.Plan{Schema: r.schema, Raw: tftypes.NewValue(r.schema.Type().TerraformType(context.Background()), nil)}
	resp := resource.ModifyPlanResponse{Plan: null}
	r.ModifyPlan(context.Background(), resource.ModifyPlanRequest{Plan: null, State: copyState(t, r, testCopy)}, &resp)
	if resp.Diagnostics.HasError() {
		t.Fatalf("a destroy plan must not be rejected: %v", resp.Diagnostics)
	}
}

func TestPlanLeavesOrdinaryNamesAndOtherTypesAlone(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		policy spec.SystemCopies
		name   string
	}{
		{spec.SystemCopiesIndentured, "Asterisk1_indentured_4P_Wall_Mount_66189_2"},
		{spec.SystemCopiesIndentured, "10G_5 port"},
		{spec.SystemCopiesNone, testCopy},
	} {
		r, _ := copyResource(t, tc.policy)
		var diagnostics diag.Diagnostics
		if r.rejectPlannedSystemCopy(context.Background(), copyPlan(t, r, tc.name), &diagnostics) || diagnostics.HasError() {
			t.Fatalf("%q (policy %q) must not be rejected: %v", tc.name, tc.policy, diagnostics)
		}
		if r.rejectSystemCopy(tc.name, &diagnostics) || r.isSystemCopy(tc.name) {
			t.Fatalf("%q (policy %q) must not count as a system copy", tc.name, tc.policy)
		}
	}
}

func TestCreateAndUpdateRejectASystemCopyWithoutARequest(t *testing.T) {
	t.Parallel()
	r, runtime := copyResource(t, spec.SystemCopiesIndentured)
	plan := copyPlan(t, r, testCopy)

	created := resource.CreateResponse{State: tfsdk.State{Schema: r.schema}}
	r.Create(context.Background(), resource.CreateRequest{Plan: plan}, &created)
	requireCopyError(t, created.Diagnostics, testCopy)

	updated := resource.UpdateResponse{State: copyState(t, r, testCopy)}
	r.Update(context.Background(), resource.UpdateRequest{Plan: plan, State: copyState(t, r, testCopy)}, &updated)
	requireCopyError(t, updated.Diagnostics, testCopy)

	if runtime.notifications != 0 || runtime.fetches != 0 {
		t.Fatalf("no request may be queued or sent for a system copy: %d operations, %d fetches", runtime.notifications, runtime.fetches)
	}
}

func TestImportRejectsASystemCopy(t *testing.T) {
	t.Parallel()
	r, _ := copyResource(t, spec.SystemCopiesIndentured)
	resp := resource.ImportStateResponse{State: tfsdk.State{Schema: r.schema, Raw: tftypes.NewValue(r.schema.Type().TerraformType(context.Background()), nil)}}
	r.ImportState(context.Background(), resource.ImportStateRequest{ID: testCopy}, &resp)
	requireCopyError(t, resp.Diagnostics, testCopy)

	ordinary := resource.ImportStateResponse{State: tfsdk.State{Schema: r.schema, Raw: tftypes.NewValue(r.schema.Type().TerraformType(context.Background()), nil)}}
	r.ImportState(context.Background(), resource.ImportStateRequest{ID: "Asterisk1_indentured_4P_Wall_Mount_66189_2"}, &ordinary)
	if ordinary.Diagnostics.HasError() {
		t.Fatalf("an ordinary name must import: %v", ordinary.Diagnostics)
	}
}

func TestDeleteForgetsASystemCopyWithoutADelete(t *testing.T) {
	t.Parallel()
	r, runtime := copyResource(t, spec.SystemCopiesIndentured)
	state := copyState(t, r, testCopy)
	resp := resource.DeleteResponse{State: state}
	r.Delete(context.Background(), resource.DeleteRequest{State: state}, &resp)
	if resp.Diagnostics.HasError() {
		t.Fatalf("unexpected error: %v", resp.Diagnostics)
	}
	if resp.Diagnostics.WarningsCount() != 1 || resp.Diagnostics[0].Summary() != "Removed from Terraform state only" ||
		!strings.Contains(resp.Diagnostics[0].Detail(), "no DELETE was sent") ||
		!strings.Contains(resp.Diagnostics[0].Detail(), "Verity is expected to remove it when its owning device endpoint is deleted") {
		t.Fatalf("want the state-only warning, got %v", resp.Diagnostics)
	}
	if !resp.State.Raw.IsNull() {
		t.Fatal("the copy must be removed from state")
	}
	if runtime.notifications != 0 {
		t.Fatalf("no DELETE may be queued for a system copy, got %d operations", runtime.notifications)
	}
}
