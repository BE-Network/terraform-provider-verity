package transport

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestGeneratedAdapterPreservesKnownZeroValues(t *testing.T) {
	value, err := GeneratedAdapters["verity_ipv4_list"].ResourceValue(WireObject{
		"enable":    Bool(false),
		"ipv4_list": String(""),
	})
	if err != nil {
		t.Fatalf("ResourceValue() error = %v", err)
	}
	got, err := json.Marshal(value)
	if err != nil {
		t.Fatalf("marshal request: %v", err)
	}
	want := `{"enable":false,"ipv4_list":""}`
	if string(got) != want {
		t.Fatalf("PUT wire JSON = %s, want %s", got, want)
	}
}

func TestGeneratedAdapterOmitsAbsentFields(t *testing.T) {
	value, err := GeneratedAdapters["verity_ipv4_list"].ResourceValue(WireObject{
		"enable": Bool(false),
	})
	if err != nil {
		t.Fatalf("ResourceValue() error = %v", err)
	}
	got, err := json.Marshal(value)
	if err != nil {
		t.Fatalf("marshal request: %v", err)
	}
	want := `{"enable":false}`
	if string(got) != want {
		t.Fatalf("PATCH wire JSON = %s, want %s", got, want)
	}
}

func TestGeneratedACLAdaptersPreserveIndexedAccessListOperations(t *testing.T) {
	for _, terraformType := range []string{"verity_port_acl", "verity_pb_routing_acl"} {
		t.Run(terraformType, func(t *testing.T) {
			value, err := GeneratedAdapters[terraformType].ResourceValue(WireObject{
				"ipv4_access_list": List([]WireValue{
					Object(WireObject{"index": Int64(1), "action": String("deny")}),
					Object(WireObject{
						"index": Int64(0), "enable": Bool(false),
						"action": String("permit"), "filter": String("v4"), "filter_ref_type_": String("ipv4_filter"),
					}),
					Object(WireObject{"index": Int64(2)}),
				}),
				"ipv6_access_list": List([]WireValue{
					Object(WireObject{"index": Int64(1), "action": String("permit")}),
				}),
			})
			if err != nil {
				t.Fatal(err)
			}
			got, err := json.Marshal(value)
			if err != nil {
				t.Fatal(err)
			}
			want := `{"ipv4_access_list":[{"action":"deny","index":1},{"action":"permit","enable":false,"filter":"v4","filter_ref_type_":"ipv4_filter","index":0},{"index":2}],"ipv6_access_list":[{"action":"permit","index":1}]}`
			if string(got) != want {
				t.Fatalf("ACL wire JSON = %s, want %s", got, want)
			}
		})
	}
}

func TestWireObjectPreservesExplicitNull(t *testing.T) {
	encoded, err := json.Marshal(WireObject{"nullable_field": Null()})
	if err != nil {
		t.Fatalf("marshal wire object: %v", err)
	}
	if got, want := string(encoded), `{"nullable_field":null}`; got != want {
		t.Fatalf("wire JSON = %s, want %s", got, want)
	}

	_, err = GeneratedAdapters["verity_ipv4_list"].ResourceValue(WireObject{"ipv4_list": Null()})
	if err == nil || !strings.Contains(err.Error(), "explicit null") {
		t.Fatalf("ResourceValue() error = %v, want explicit-null diagnostic", err)
	}
}
