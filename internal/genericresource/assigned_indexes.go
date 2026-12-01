package genericresource

import (
	"context"

	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"terraform-provider-verity/internal/spec"
)

func planAssignedIndexes(ctx context.Context, field spec.FieldSpec, req resource.ModifyPlanRequest, resp *resource.ModifyPlanResponse) {
	listPath := path.Root(field.TerraformName)
	var configured, prior types.List
	resp.Diagnostics.Append(req.Config.GetAttribute(ctx, listPath, &configured)...)
	if !req.State.Raw.IsNull() {
		resp.Diagnostics.Append(req.State.GetAttribute(ctx, listPath, &prior)...)
	}
	if resp.Diagnostics.HasError() {
		return
	}
	config, _, err := listEntries(field, configured)
	if err != nil {
		resp.Diagnostics.AddAttributeError(listPath, "Invalid access list", err.Error())
		return
	}
	previous, _, err := listEntries(field, prior)
	if err != nil {
		resp.Diagnostics.AddAttributeError(listPath, "Invalid access list state", err.Error())
		return
	}
	positions := make(map[int64]int, len(previous))
	for position, entry := range previous {
		if index, ok := entryIndex(field, entry); ok && index > 0 {
			positions[index] = position
		}
	}

	identity := field.Collection.IdentityField
	indexes := make([]types.Int64, len(config))
	seen := make(map[int64]bool, len(config))
	// Reserve explicit indexes before matching rules whose indexes were omitted.
	for position, entry := range config {
		configuredIndex := entry[identity].(types.Int64)
		indexes[position] = configuredIndex
		if configuredIndex.IsNull() || configuredIndex.IsUnknown() {
			continue
		}
		index := configuredIndex.ValueInt64()
		indexPath := listPath.AtListIndex(position).AtName(identity)
		if index <= 0 {
			resp.Diagnostics.AddAttributeError(indexPath, "Invalid ACL rule index",
				"Use a positive index for an existing rule, or omit the index when adding a rule so Verity can assign it.")
			return
		}

		if seen[index] {
			resp.Diagnostics.AddAttributeError(indexPath, "Duplicate ACL rule index", "Each rule must have a distinct index.")
			return
		}
		seen[index] = true
	}

	// A retained explicit index bounds the search for subsequent unindexed rules.
	// Entries that preceded it in state may have been removed in this edit.
	anchor := -1
	for position, entry := range config {
		configuredIndex := indexes[position]
		if !configuredIndex.IsNull() {
			if oldPosition, retained := positions[configuredIndex.ValueInt64()]; retained {
				anchor = max(anchor, oldPosition)
			}
			continue
		}
		for _, old := range previous[anchor+1:] {
			index, ok := entryIndex(field, old)
			if ok && index > 0 && !seen[index] && matchesConfiguredRule(entry, old, identity) {
				indexes[position] = types.Int64Value(index)
				seen[index] = true
				break
			}
		}
	}

	lastPosition := -1
	firstAllocation := -1
	var highestIndex int64
	nextFree := int64(1)
	occupied := make(map[int64]bool, len(positions)+len(indexes))
	for index := range positions {
		occupied[index] = true
	}
	adding := false
	for position, index := range indexes {
		if index.IsUnknown() {
			continue
		}
		value := index.ValueInt64()
		if oldPosition, retained := positions[value]; retained {
			if adding || oldPosition < lastPosition {
				resp.Diagnostics.AddAttributeError(listPath, "Unsupported ACL rule reorder",
					"Keep retained rules in the order reported by Verity. Append new rules after all retained rules, including when you configure their indexes explicitly.")
				return
			}
			lastPosition = oldPosition
		} else {
			adding = true
			indexPath := listPath.AtListIndex(position).AtName(identity)
			if index.IsNull() {
				if firstAllocation < 0 {
					firstAllocation = position
				}
				// Additions are sent before removals. Check for an earlier slot
				// that server allocation could fill ahead of the requested position.
				for occupied[nextFree] {
					nextFree++
				}
				if nextFree <= highestIndex {
					resp.Diagnostics.AddAttributeError(indexPath, "Unsupported ACL rule placement",
						"An earlier index is vacant. Configure a positive index greater than the preceding rule indexes to append this rule.")
					return
				}
				value = nextFree
			}
			if value <= highestIndex {
				resp.Diagnostics.AddAttributeError(indexPath, "Unsupported ACL rule placement",
					"Use an index greater than the preceding rule indexes when appending an explicitly indexed rule.")
				return
			}
			occupied[value] = true
		}
		highestIndex = max(highestIndex, value)
	}
	if firstAllocation >= 0 && lastPosition+1 < len(previous) {
		resp.Diagnostics.AddAttributeError(listPath.AtListIndex(firstAllocation).AtName(identity), "Ambiguous ACL rule index",
			"To edit the existing rule, set its current Verity index. To replace it, give the new rule a fresh explicit index greater than the preceding rule indexes.")
		return
	}
	for position, entry := range config {
		if !entry[identity].IsNull() {
			continue
		}
		index := indexes[position]
		if index.IsNull() {
			index = types.Int64Unknown()
		}
		resp.Diagnostics.Append(resp.Plan.SetAttribute(ctx, listPath.AtListIndex(position).AtName(identity), index)...)
	}
}

func matchesConfiguredRule(config, prior map[string]attr.Value, identity string) bool {
	for name, value := range config {
		if name == identity || value.IsNull() {
			continue
		}
		if value.IsUnknown() || !value.Equal(prior[name]) {
			return false
		}
	}
	return true
}
