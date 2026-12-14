package genericresource

import (
	"encoding/json"
	"testing"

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
