package lifecycle

import (
	"encoding/json"
	"fmt"
	"regexp"
	"sort"
	"strings"
	"testing"
)

func TestGenericMatchesLegacyOnIndexedCollections(t *testing.T) {
	macFilter := func(topType string, entries ...string) string {
		return fmt.Sprintf(`resource "verity_mac_filter" "test" {
  name = "diffmac"
  enable = true
  type = %q
%s}
`, topType, strings.Join(entries, ""))
	}
	filter := func(index, mac string, enable bool) string {
		indexLine := ""
		if index != "" {
			indexLine = "    index = " + index + "\n"
		}
		return fmt.Sprintf("  filters {\n%s    filter_num_mac = %q\n    filter_num_mask = \"ff:ff:ff:00:00:00\"\n    filter_num_enable = %v\n  }\n", indexLine, mac, enable)
	}

	packetBroker := func(ipv4Permit ...string) string {
		fixed := ""
		for _, block := range []string{"ipv4_deny", "ipv6_deny", "ipv6_permit"} {
			fixed += fmt.Sprintf("  %s {\n    index = 1\n    enable = true\n    filter = \"\"\n    filter_ref_type_ = \"\"\n  }\n", block)
		}
		return fmt.Sprintf("resource \"verity_packet_broker\" \"test\" {\n  name = \"diffpb\"\n  enable = true\n%s%s}\n", fixed, strings.Join(ipv4Permit, ""))
	}
	permit := func(index int, filterName, filterType string) string {
		return fmt.Sprintf("  ipv4_permit {\n    index = %d\n    enable = true\n    filter = %q\n    filter_ref_type_ = %q\n  }\n", index, filterName, filterType)
	}

	scenarios := []struct {
		name           string
		terraformType  string
		create, update string
		outcome        lifecycleOutcome

		unordered bool
	}{
		{
			name: "an entry member changes", terraformType: "verity_mac_filter",
			create: macFilter("", filter("1", "00:11:22:33:44:55", true)),
			update: macFilter("", filter("1", "66:77:88:99:aa:bb", true)),
		},
		{
			name: "entry members are cleared", terraformType: "verity_mac_filter",
			create: macFilter("", filter("1", "00:11:22:33:44:55", true)),
			update: macFilter("", filter("1", "", false)),
		},
		{
			name: "an entry is added with its index", terraformType: "verity_mac_filter",
			create: macFilter("", filter("1", "00:11:22:33:44:55", true)),
			update: macFilter("", filter("1", "00:11:22:33:44:55", true), filter("2", "66:77:88:99:aa:bb", false)),
		},
		{
			name: "an entry is removed", terraformType: "verity_mac_filter",
			create: macFilter("", filter("1", "00:11:22:33:44:55", true), filter("2", "66:77:88:99:aa:bb", false)),
			update: macFilter("", filter("1", "00:11:22:33:44:55", true)),
		},
		{
			name: "several entries are removed", terraformType: "verity_mac_filter",
			create:    macFilter("", filter("1", "00:11:22:33:44:55", true), filter("2", "66:77:88:99:aa:bb", false), filter("3", "aa:bb:cc:dd:ee:ff", true)),
			update:    macFilter("", filter("1", "00:11:22:33:44:55", true)),
			unordered: true,
		},
		{
			name: "every entry is removed", terraformType: "verity_mac_filter",
			create: macFilter("", filter("1", "00:11:22:33:44:55", true)),
			update: macFilter(""),
		},
		{
			name: "the list is untouched while another field changes", terraformType: "verity_mac_filter",
			create: macFilter("", filter("1", "00:11:22:33:44:55", true)),
			update: macFilter("white", filter("1", "00:11:22:33:44:55", true)),
		},
		{

			name: "entries are reordered", terraformType: "verity_mac_filter",
			create: macFilter("", filter("1", "00:11:22:33:44:55", true), filter("2", "66:77:88:99:aa:bb", false)),
			update: macFilter("", filter("2", "66:77:88:99:aa:bb", false), filter("1", "00:11:22:33:44:55", true)),
		},
		{

			name: "an entry is added without an index", terraformType: "verity_mac_filter",
			create:  macFilter("", filter("1", "00:11:22:33:44:55", true)),
			update:  macFilter("", filter("1", "00:11:22:33:44:55", true), filter("", "66:77:88:99:aa:bb", false)),
			outcome: lifecycleOutcome{applyError: regexp.MustCompile(`(?s)inconsistent result after apply`)},
		},
		{
			name: "a reference pair inside an entry changes its value", terraformType: "verity_packet_broker",
			create: packetBroker(permit(1, "filter-a", "ipv4_filter")),
			update: packetBroker(permit(1, "filter-b", "ipv4_filter")),
		},
		{
			name: "a reference pair inside an entry is cleared", terraformType: "verity_packet_broker",
			create: packetBroker(permit(1, "filter-a", "ipv4_filter")),
			update: packetBroker(permit(1, "", "")),
		},
		{
			name: "an entry is added to one of several lists", terraformType: "verity_packet_broker",
			create: packetBroker(permit(1, "filter-a", "ipv4_filter")),
			update: packetBroker(permit(1, "filter-a", "ipv4_filter"), permit(2, "filter-b", "ipv4_filter")),
		},
	}

	for _, scenario := range scenarios {
		t.Run(scenario.name, func(t *testing.T) {
			legacy := legacyReference(t)
			generic := runLifecycle(t, scenario.terraformType, scenario.create, scenario.update, scenario.outcome)

			render := canonical
			if scenario.unordered {
				render = canonicalUnordered
			}
			for _, operation := range []string{"PUT", "PATCH"} {
				want, got := render(t, legacy[operation]), render(t, generic[operation])
				if want != got {
					t.Errorf("%s differs from the recorded legacy reference\n  legacy:  %s\n  generic: %s", operation, want, got)
				}
			}
		})
	}
}

func canonicalUnordered(t *testing.T, body map[string]interface{}) string {
	t.Helper()
	if body == nil {
		return "<no request>"
	}
	var sortArrays func(value interface{}) interface{}
	sortArrays = func(value interface{}) interface{} {
		switch typed := value.(type) {
		case map[string]interface{}:
			for key, member := range typed {
				typed[key] = sortArrays(member)
			}
			return typed
		case []interface{}:
			encoded := make([]string, len(typed))
			for i, element := range typed {
				bytes, _ := json.Marshal(sortArrays(element))
				encoded[i] = string(bytes)
			}
			sort.Strings(encoded)
			sorted := make([]interface{}, len(encoded))
			for i, element := range encoded {
				var decoded interface{}
				_ = json.Unmarshal([]byte(element), &decoded)
				sorted[i] = decoded
			}
			return sorted
		default:
			return value
		}
	}
	copied := map[string]interface{}{}
	raw, _ := json.Marshal(body)
	_ = json.Unmarshal(raw, &copied)
	encoded, err := json.Marshal(sortArrays(copied))
	if err != nil {
		t.Fatal(err)
	}
	return string(encoded)
}

func TestAccessListAppendsWithServerAssignedIndex(t *testing.T) {
	const first = `
  ipv4_access_list {
    action = "deny"
  }
`
	const second = `
  ipv4_access_list {
    action = "permit"
  }
`
	for _, resource := range []struct {
		terraformType string
		apiKey        string
	}{
		{"verity_port_acl", "port_acl"},
		{"verity_pb_routing_acl", "pb_routing_acl"},
	} {
		t.Run(resource.terraformType, func(t *testing.T) {
			config := func(rules string) string {
				return fmt.Sprintf("resource %q \"test\" {\n  name = \"access-list-test\"\n%s}\n", resource.terraformType, rules)
			}
			requests := runLifecycle(t, resource.terraformType, config(first), config(first+second))
			want := fmt.Sprintf(`{%q:{"access-list-test":{"ipv4_access_list":[{"action":"permit","index":0}]}}}`, resource.apiKey)
			if got := canonical(t, requests["PATCH"]); got != want {
				t.Fatalf("PATCH = %s, want %s", got, want)
			}
		})
	}
}

func TestAccessListCanRemoveAndAppendInSameApply(t *testing.T) {
	const oldRule = "  ipv4_access_list {\n    index = 1\n    action = \"deny\"\n  }\n"
	const retained = "  ipv4_access_list {\n    index = 2\n    action = \"permit\"\n  }\n"
	const newRule = "  ipv4_access_list {\n    action = \"deny\"\n  }\n"
	for _, resource := range []struct {
		terraformType string
		apiKey        string
	}{
		{"verity_port_acl", "port_acl"},
		{"verity_pb_routing_acl", "pb_routing_acl"},
	} {
		t.Run(resource.terraformType, func(t *testing.T) {
			config := func(rules string) string {
				return fmt.Sprintf("resource %q \"test\" {\n  name = \"access-list-test\"\n%s}\n", resource.terraformType, rules)
			}
			requests := runLifecycle(t, resource.terraformType, config(oldRule+retained), config(retained+newRule))
			want := fmt.Sprintf(`{%q:{"access-list-test":{"ipv4_access_list":[{"action":"deny","index":0},{"index":1}]}}}`, resource.apiKey)
			if got := canonical(t, requests["PATCH"]); got != want {
				t.Fatalf("PATCH = %s, want %s", got, want)
			}
		})
	}
}

func TestAccessListTrailingReplacementNeedsFreshExplicitIndex(t *testing.T) {
	const retained = "  ipv4_access_list {\n    index = 1\n    action = \"deny\"\n  }\n"
	const removed = "  ipv4_access_list {\n    index = 2\n    action = \"permit\"\n  }\n"
	const newRule = "    action = \"permit\"\n    filter = \"replacement\"\n    filter_ref_type_ = \"ipv4_filter\"\n  }\n"
	for _, resource := range []struct {
		terraformType string
		apiKey        string
	}{
		{"verity_port_acl", "port_acl"},
		{"verity_pb_routing_acl", "pb_routing_acl"},
	} {
		t.Run(resource.terraformType, func(t *testing.T) {
			config := func(rules string) string {
				return fmt.Sprintf("resource %q \"test\" {\n  name = \"access-list-test\"\n%s}\n", resource.terraformType, rules)
			}
			create := config(retained + removed)
			t.Run("omitted index", func(t *testing.T) {
				requests := runLifecycle(t, resource.terraformType, create, config(retained+"  ipv4_access_list {\n"+newRule),
					lifecycleOutcome{applyError: regexp.MustCompile(`(?s)Ambiguous ACL rule index.*fresh\s+explicit\s+index`)})
				if request := requests["PATCH"]; request != nil {
					t.Fatalf("ambiguous replacement sent a PATCH: %s", canonical(t, request))
				}
			})
			t.Run("fresh explicit index", func(t *testing.T) {
				requests := runLifecycle(t, resource.terraformType, create, config(retained+"  ipv4_access_list {\n    index = 3\n"+newRule))
				want := fmt.Sprintf(`{%q:{"access-list-test":{"ipv4_access_list":[{"action":"permit","filter":"replacement","filter_ref_type_":"ipv4_filter","index":3},{"index":2}]}}}`, resource.apiKey)
				if got := canonical(t, requests["PATCH"]); got != want {
					t.Fatalf("PATCH = %s, want %s", got, want)
				}
			})
		})
	}
}

func TestAccessListRejectsUnsafePlacementAndExplicitZero(t *testing.T) {
	const first = "  ipv4_access_list {\n    index = 1\n    action = \"deny\"\n  }\n"
	const second = "  ipv4_access_list {\n    index = 2\n    action = \"permit\"\n  }\n"
	const zero = "  ipv4_access_list {\n    index = 0\n    action = \"permit\"\n  }\n"
	const omitted = "  ipv4_access_list {\n    action = \"deny\"\n  }\n"
	config := func(rules string) string {
		return "resource \"verity_port_acl\" \"test\" {\n  name = \"access-list-test\"\n" + rules + "}\n"
	}
	for _, tc := range []struct {
		name       string
		prior      string
		rules      string
		diagnostic string
	}{
		{"reorder", first + second, second + first, "Unsupported ACL rule reorder"},
		{"prepend explicit index", first, second + first, "Unsupported ACL rule reorder"},
		{"append lower explicit index", second, second + first, "Unsupported ACL rule placement"},
		{"append with earlier vacant index", second, second + omitted, "An earlier index is vacant"},
		{"zero", first + second, first + second + zero, "Invalid ACL rule index"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			requests := runLifecycle(t, "verity_port_acl", config(tc.prior), config(tc.rules),
				lifecycleOutcome{applyError: regexp.MustCompile(tc.diagnostic)})
			if request := requests["PATCH"]; request != nil {
				t.Fatalf("an invalid change wrote a PATCH: %s", canonical(t, request))
			}
		})
	}
}

func TestAccessListPatchUpdatesActionAndRemovesByIndex(t *testing.T) {
	for _, resource := range []struct {
		terraformType string
		apiKey        string
	}{
		{"verity_port_acl", "port_acl"},
		{"verity_pb_routing_acl", "pb_routing_acl"},
	} {
		t.Run(resource.terraformType, func(t *testing.T) {
			create := fmt.Sprintf(`
resource %q "test" {
  name = "access-list-test"
  ipv4_access_list {
    index = 1
    action = "deny"
  }
  ipv4_access_list {
    index = 2
    action = "permit"
  }
}
`, resource.terraformType)
			update := fmt.Sprintf(`
resource %q "test" {
  name = "access-list-test"
  ipv4_access_list {
    index = 1
    action = "permit"
  }
}
`, resource.terraformType)
			requests := runLifecycle(t, resource.terraformType, create, update)
			want := fmt.Sprintf(`{%q:{"access-list-test":{"ipv4_access_list":[{"action":"permit","index":1},{"index":2}]}}}`, resource.apiKey)
			if got := canonical(t, requests["PATCH"]); got != want {
				t.Fatalf("PATCH = %s, want %s", got, want)
			}
		})
	}
}
