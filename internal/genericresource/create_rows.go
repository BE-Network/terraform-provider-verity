package genericresource

import (
	"sort"

	"github.com/hashicorp/terraform-plugin-framework/attr"

	"terraform-provider-verity/internal/bulkops"
	"terraform-provider-verity/internal/spec"
	"terraform-provider-verity/internal/transport"
)

func takeCreateRows(fields []spec.FieldSpec, object transport.WireObject) transport.WireObject {
	rows := transport.WireObject{}
	for _, field := range fields {
		value, present := object[field.APIName]
		if !present {
			continue
		}
		switch {
		case field.Kind == spec.FieldKindList && value.Kind() == transport.ValueKindList:
			if list, ok := addressedRows(field, value.ListValue()); ok {
				rows[field.APIName] = transport.List(list)
				delete(object, field.APIName)
			}
		case field.Kind == spec.FieldKindObject && value.Kind() == transport.ValueKindObject:
			if nested := takeCreateRows(field.Fields, value.ObjectValue()); nested != nil {
				rows[field.APIName] = transport.Object(nested)
			}
		}
	}
	if len(rows) == 0 {
		return nil
	}
	return rows
}

func addressedRows(field spec.FieldSpec, list []transport.WireValue) ([]transport.WireValue, bool) {
	if len(list) < 2 || field.Collection == nil {
		return nil, false
	}
	identity, found := memberNamed(field.Fields, field.Collection.IdentityField)
	if !found {
		return nil, false
	}
	result := make([]transport.WireValue, 0, len(list))
	var previous int64
	for _, row := range list {
		object := transport.WireObject{}
		for name, value := range row.ObjectValue() {
			object[name] = value
		}
		index, present := object[identity.APIName]
		if !present || index.Kind() != transport.ValueKindInt64 {
			return nil, false
		}
		position := index.Int64Value()
		if position == 0 && field.Collection.Strategy == spec.CollectionIndexedServerAssigned {
			position = previous + 1
			object[identity.APIName] = transport.Int64(position)
		}
		if position <= 0 {
			return nil, false
		}
		previous = position
		result = append(result, transport.Object(object))
	}
	return result, true
}

func (r *Resource) trimCreated(plan map[string]attr.Value) bulkops.TrimRows {
	counts := plannedRowCounts(r.spec.Fields, plan, r.runtime.Mode())
	if counts == nil {
		return nil
	}
	return func(current map[string]interface{}) (interface{}, error) {
		surplus := counts.surplus(current)
		if surplus == nil {
			return nil, nil
		}
		return r.adapter.ResourceValue(surplus)
	}
}

type rowCounts struct {
	lists  map[string]rowCount
	nested map[string]*rowCounts
}

type rowCount struct {
	identity string
	planned  int
}

func plannedRowCounts(fields []spec.FieldSpec, plan map[string]attr.Value, mode string) *rowCounts {
	counts := &rowCounts{lists: map[string]rowCount{}, nested: map[string]*rowCounts{}}
	for _, field := range fields {
		if field.Unmanaged || serverOwned(field) || !appliesToMode(field, mode) {
			continue
		}
		value := plan[field.TerraformName]
		switch field.Kind {
		case spec.FieldKindList:
			if count, ok := consecutiveRows(field, value); ok {
				counts.lists[field.APIName] = count
			}
		case spec.FieldKindObject:
			members, present, err := singletonMembers(field, value)
			if err != nil || !present {
				continue
			}
			if nested := plannedRowCounts(field.Fields, members, mode); nested != nil {
				counts.nested[field.APIName] = nested
			}
		}
	}
	if len(counts.lists) == 0 && len(counts.nested) == 0 {
		return nil
	}
	return counts
}

func consecutiveRows(field spec.FieldSpec, value attr.Value) (rowCount, bool) {
	if field.Collection == nil || (value != nil && value.IsUnknown()) {
		return rowCount{}, false
	}
	identity, found := memberNamed(field.Fields, field.Collection.IdentityField)
	entries, _, err := listEntries(field, value)
	if !found || err != nil {
		return rowCount{}, false
	}
	seen := make(map[int64]bool, len(entries))
	for position, entry := range entries {
		index, _ := entryIndex(field, entry)
		if index == 0 && field.Collection.Strategy == spec.CollectionIndexedServerAssigned {
			index = int64(position + 1)
		}
		if index < 1 || index > int64(len(entries)) || seen[index] {
			return rowCount{}, false
		}
		seen[index] = true
	}
	return rowCount{identity: identity.APIName, planned: len(entries)}, true
}

func (c *rowCounts) surplus(current map[string]interface{}) transport.WireObject {
	object := transport.WireObject{}
	for name, count := range c.lists {
		rows, _ := current[name].([]interface{})
		if len(rows) <= count.planned {
			continue
		}
		var indexes []int
		for _, raw := range rows {
			row, _ := raw.(map[string]interface{})
			if index, ok := row[count.identity].(float64); ok && int(index) > count.planned {
				indexes = append(indexes, int(index))
			}
		}
		if len(indexes) != len(rows)-count.planned {
			continue
		}
		sort.Ints(indexes)
		removals := make([]transport.WireValue, 0, len(indexes))
		for _, index := range indexes {
			removals = append(removals, transport.Object(transport.WireObject{count.identity: transport.Int64(int64(index))}))
		}
		object[name] = transport.List(removals)
	}
	for name, nested := range c.nested {
		members, _ := current[name].(map[string]interface{})
		if surplus := nested.surplus(members); surplus != nil {
			object[name] = transport.Object(surplus)
		}
	}
	if len(object) == 0 {
		return nil
	}
	return object
}
