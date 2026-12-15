package genericresource

import (
	"encoding/json"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"terraform-provider-verity/internal/spec"
	"terraform-provider-verity/internal/transport"
)

func TestTakeCreateRows(t *testing.T) {
	t.Parallel()
	list := func(name string, strategy spec.CollectionStrategy) spec.FieldSpec {
		return spec.FieldSpec{APIName: name, TerraformName: name, Kind: spec.FieldKindList, ElementKind: spec.FieldKindObject,
			Collection: &spec.CollectionSpec{Strategy: strategy, IdentityField: "index"},
			Fields:     []spec.FieldSpec{{APIName: "index", TerraformName: "index", Kind: spec.FieldKindInt64}}}
	}
	fields := []spec.FieldSpec{
		list("plain", spec.CollectionIndexedPatch),
		list("assigned", spec.CollectionIndexedServerAssigned),
		{APIName: "nested", TerraformName: "nested", Kind: spec.FieldKindObject, Fields: []spec.FieldSpec{list("inner", spec.CollectionIndexedPatch)}},
	}
	rows := func(indexes ...int64) transport.WireValue {
		var values []transport.WireValue
		for _, index := range indexes {
			values = append(values, transport.Object(transport.WireObject{"index": transport.Int64(index)}))
		}
		return transport.List(values)
	}
	for name, tc := range map[string]struct {
		object    transport.WireObject
		put, rows string
	}{
		"several rows":                {transport.WireObject{"plain": rows(1, 2)}, `{}`, `{"plain":[{"index":1},{"index":2}]}`},
		"one row stays":               {transport.WireObject{"plain": rows(1)}, `{"plain":[{"index":1}]}`, `null`},
		"rows without an index stay":  {transport.WireObject{"plain": rows(1, 0)}, `{"plain":[{"index":1},{"index":0}]}`, `null`},
		"assigned indexes are filled": {transport.WireObject{"assigned": rows(0, 0, 7)}, `{}`, `{"assigned":[{"index":1},{"index":2},{"index":7}]}`},
		"list inside a nested object": {transport.WireObject{"nested": transport.Object(transport.WireObject{"inner": rows(1, 2), "note": transport.String("x")})}, `{"nested":{"note":"x"}}`, `{"nested":{"inner":[{"index":1},{"index":2}]}}`},
	} {
		t.Run(name, func(t *testing.T) {
			taken := takeCreateRows(fields, tc.object)
			put, _ := json.Marshal(tc.object)
			got, _ := json.Marshal(taken)
			if string(put) != tc.put || string(got) != tc.rows {
				t.Fatalf("create %s rows %s\nwant   %s rows %s", put, got, tc.put, tc.rows)
			}
		})
	}
}

func TestSurplusRows(t *testing.T) {
	t.Parallel()
	list := func(name string, strategy spec.CollectionStrategy, modes ...spec.Mode) spec.FieldSpec {
		return spec.FieldSpec{APIName: name, TerraformName: name, Kind: spec.FieldKindList, ElementKind: spec.FieldKindObject, Modes: modes,
			Collection: &spec.CollectionSpec{Strategy: strategy, IdentityField: "index"},
			Fields:     []spec.FieldSpec{{APIName: "index", TerraformName: "index", Kind: spec.FieldKindInt64, Modes: modes}}}
	}
	plain := list("plain", spec.CollectionIndexedPatch, "datacenter")
	assigned := list("assigned", spec.CollectionIndexedServerAssigned, "datacenter")
	unmanaged := list("unmanaged", spec.CollectionIndexedPatch, "datacenter")
	unmanaged.Unmanaged = true
	planned := func(field spec.FieldSpec, indexes ...int64) attr.Value {
		if len(indexes) == 0 {
			return nullFor(field)
		}
		var entries []map[string]attr.Value
		for _, index := range indexes {
			value := types.Int64Value(index)
			if index == 0 {
				value = types.Int64Unknown()
			}
			entries = append(entries, map[string]attr.Value{"index": value})
		}
		value, err := listValue(field, entries)
		if err != nil {
			t.Fatal(err)
		}
		return value
	}
	for name, tc := range map[string]struct {
		field   spec.FieldSpec
		plan    []int64
		current string
		want    string
	}{
		"empty list":                       {plain, nil, `[{"index":1}]`, `{"plain":[{"index":1}]}`},
		"fewer rows than defaults":         {plain, []int64{1}, `[{"index":1},{"index":3},{"index":2}]`, `{"plain":[{"index":2},{"index":3}]}`},
		"order in the plan is irrelevant":  {plain, []int64{2, 1}, `[{"index":1},{"index":2},{"index":3}]`, `{"plain":[{"index":3}]}`},
		"nothing extra":                    {plain, []int64{1, 2}, `[{"index":1},{"index":2}]`, `null`},
		"nothing returned":                 {plain, nil, `[]`, `null`},
		"index not consecutive":            {plain, []int64{2}, `[{"index":1},{"index":2}]`, `null`},
		"configured row was renumbered":    {plain, []int64{2}, `[{"index":1}]`, `null`},
		"returned indexes not consecutive": {plain, []int64{1}, `[{"index":2},{"index":3}]`, `null`},
		"rules without an index":           {assigned, []int64{0}, `[{"index":1},{"index":2}]`, `{"assigned":[{"index":2}]}`},
		"list of the other mode":           {list("other", spec.CollectionIndexedPatch, "campus"), nil, `[{"index":1}]`, `null`},
		"unmanaged list":                   {unmanaged, nil, `[{"index":1}]`, `null`},
	} {
		t.Run(name, func(t *testing.T) {
			var current interface{}
			if err := json.Unmarshal([]byte(tc.current), &current); err != nil {
				t.Fatal(err)
			}
			got := "null"
			if counts := plannedRowCounts([]spec.FieldSpec{tc.field}, map[string]attr.Value{tc.field.TerraformName: planned(tc.field, tc.plan...)}, "datacenter"); counts != nil {
				encoded, _ := json.Marshal(counts.surplus(map[string]interface{}{tc.field.APIName: current}))
				got = string(encoded)
			}
			if got != tc.want {
				t.Fatalf("surplus = %s, want %s", got, tc.want)
			}
		})
	}
}
