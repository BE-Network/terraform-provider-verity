package genericresource

import (
	"context"
	"fmt"

	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"terraform-provider-verity/internal/spec"
)

func (r *Resource) isSystemCopy(name string) bool {
	return r.spec.SystemCopies == spec.SystemCopiesIndentured && spec.IsSystemCopyName(name)
}

func (r *Resource) rejectSystemCopy(name string, diagnostics *diag.Diagnostics) bool {
	if !r.isSystemCopy(name) {
		return false
	}
	diagnostics.AddError("System copy can't be managed by Terraform",
		fmt.Sprintf("%s %q is a system copy (Override Provisioning) and can't be created or managed by Terraform. Remove it from the configuration and from state without deleting it (a removed block with destroy = false, or terraform state rm); see the upgrade guide.", r.spec.TerraformType, name))
	return true
}

func (r *Resource) rejectPlannedSystemCopy(ctx context.Context, plan tfsdk.Plan, diagnostics *diag.Diagnostics) bool {
	if r.spec.SystemCopies != spec.SystemCopiesIndentured || plan.Raw.IsNull() {
		return false
	}
	var name types.String
	if diags := plan.GetAttribute(ctx, path.Root(r.spec.IdentityPath), &name); diags.HasError() || name.IsNull() || name.IsUnknown() {
		return false
	}
	return r.rejectSystemCopy(name.ValueString(), diagnostics)
}

func (r *Resource) forgetSystemCopy(ctx context.Context, name string, resp *resource.DeleteResponse) bool {
	if !r.isSystemCopy(name) {
		return false
	}
	resp.Diagnostics.AddWarning("Removed from Terraform state only",
		fmt.Sprintf("%s %q is a system copy (Override Provisioning). It was removed from Terraform state only; no DELETE was sent. Verity is expected to remove it when its owning device endpoint is deleted.", r.spec.TerraformType, name))
	resp.State.RemoveResource(ctx)
	return true
}
