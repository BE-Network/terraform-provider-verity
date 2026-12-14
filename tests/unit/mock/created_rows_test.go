package mock

import (
	"reflect"
	"testing"
)

func TestCreatedRowsWithDefaultRows(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		defaults int
		sent     []string
		want     []string
	}{
		"prefix list with two rows":         {1, []string{"permit", "deny"}, []string{"deny"}},
		"prefix list with one row":          {1, []string{"permit"}, []string{"permit"}},
		"port profile with five services":   {4, []string{"a", "b", "c", "d", "svc"}, []string{"svc", "b", "c", "d"}},
		"gateway profile with six gateways": {4, []string{"a", "b", "c", "d", "v4", "v6"}, []string{"v4", "b", "c", "d", "v6"}},
		"mac filter with five entries":      {2, []string{"04", "03", "05", "06", "07"}, []string{"05", "03", "06", "07"}},
		"port profile with two services":    {4, []string{"a", "b"}, []string{"a", "b", "", ""}},
		"empty access list":                 {1, nil, []string{""}},
	} {
		t.Run(name, func(t *testing.T) {
			var sent []interface{}
			for position, value := range tc.sent {
				sent = append(sent, map[string]interface{}{"index": float64(position + 1), "value": value})
			}
			var got []string
			for position, row := range createdRows(sent, tc.defaults) {
				object := row.(map[string]interface{})
				if object["index"] != float64(position+1) {
					t.Errorf("row %d has index %v", position+1, object["index"])
				}
				value, _ := object["value"].(string)
				got = append(got, value)
			}
			if !reflect.DeepEqual(got, tc.want) {
				t.Fatalf("read back %q, want %q", got, tc.want)
			}
		})
	}
}
