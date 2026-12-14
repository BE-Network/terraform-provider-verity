package genericresource

import (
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
