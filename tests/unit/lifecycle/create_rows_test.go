package lifecycle

import (
	"reflect"
	"regexp"
	"strings"
	"testing"

	fwresource "github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
	"github.com/hashicorp/terraform-plugin-testing/terraform"

	"terraform-provider-verity/internal/bulkops"
	"terraform-provider-verity/tests/unit/mock"
)

const (
	prefixListPath = "/api/ipv6prefixlists"
	portACLPath    = "/api/portacls"
)

const twoRowPrefixList = `
resource "verity_ipv6_prefix_list" "test" {
  name   = "rows_pl"
  enable = true
  lists {
    index                 = 1
    enable                = true
    permit_deny           = "permit"
    ipv6_prefix           = "fd00:10:210::/64"
    less_than_equal_value = 128
  }
  lists {
    index                 = 2
    enable                = true
    permit_deny           = "deny"
    ipv6_prefix           = "fd00:10:210:1::/64"
    less_than_equal_value = 128
  }
}
`

func newCreateRowsServer(t *testing.T) *mock.MockServer {
	t.Helper()
	ms := mock.NewMockServer("datacenter")
	t.Cleanup(ms.Close)
	ms.SetTestLogger(t)
	if err := ms.LoadResponsesFromDir(mock.ResponsesDir("datacenter")); err != nil {
		t.Fatal(err)
	}
	ms.SetDefaultRows(prefixListPath, "lists", 1)
	ms.SetDefaultRows(portACLPath, "ipv4_access_list", 1)
	ms.SetDefaultRows(portACLPath, "ipv6_access_list", 1)
	return ms
}

func rowsIn(t *testing.T, request mock.CapturedRequest, wrapper, name, field string) ([]interface{}, bool) {
	t.Helper()
	objects, _ := request.Body[wrapper].(map[string]interface{})
	object, ok := objects[name].(map[string]interface{})
	if !ok {
		t.Fatalf("%s %s doesn't carry %s", request.Method, request.Path, name)
	}
	rows, present := object[field].([]interface{})
	return rows, present
}

func twoRowChecks() fwresource.TestCheckFunc {
	return fwresource.ComposeTestCheckFunc(
		fwresource.TestCheckResourceAttr("verity_ipv6_prefix_list.test", "lists.#", "2"),
		fwresource.TestCheckResourceAttr("verity_ipv6_prefix_list.test", "lists.0.ipv6_prefix", "fd00:10:210::/64"),
		fwresource.TestCheckResourceAttr("verity_ipv6_prefix_list.test", "lists.0.permit_deny", "permit"),
		fwresource.TestCheckResourceAttr("verity_ipv6_prefix_list.test", "lists.1.ipv6_prefix", "fd00:10:210:1::/64"),
		fwresource.TestCheckResourceAttr("verity_ipv6_prefix_list.test", "lists.1.permit_deny", "deny"),
	)
}

func TestCreateKeepsEveryRow(t *testing.T) {
	ms := newCreateRowsServer(t)
	config := mock.ProviderConfig(ms.URL(), "datacenter") + twoRowPrefixList

	fwresource.UnitTest(t, fwresource.TestCase{
		ProtoV6ProviderFactories: mock.ProtoV6ProviderFactories(),
		Steps: []fwresource.TestStep{
			{PreConfig: func() { mock.WriteTFConfig(t, ms.URL(), config) }, Config: config, Check: twoRowChecks()},
			{Config: config, PlanOnly: true},
		},
	})

	puts := ms.GetRequestsByMethodAndPath("PUT", prefixListPath)
	if len(puts) != 1 {
		t.Fatalf("PUTs = %d, want one", len(puts))
	}
	if _, present := rowsIn(t, puts[0], "ipv6_prefix_list", "rows_pl", "lists"); present {
		t.Error("the PUT still carries the rows that belong in the PATCH")
	}
	patches := ms.GetRequestsByMethodAndPath("PATCH", prefixListPath)
	if len(patches) != 1 {
		t.Fatalf("PATCHes = %d, want one", len(patches))
	}
	if rows, _ := rowsIn(t, patches[0], "ipv6_prefix_list", "rows_pl", "lists"); len(rows) != 2 {
		t.Errorf("PATCH carries %d rows, want both", len(rows))
	}
}

// Not parallel: it changes a package setting.
func TestCreateInOneRequest(t *testing.T) {
	bulkops.SeparateCreateRows = false
	t.Cleanup(func() { bulkops.SeparateCreateRows = true })
	ms := newCreateRowsServer(t)
	config := mock.ProviderConfig(ms.URL(), "datacenter") + twoRowPrefixList

	fwresource.UnitTest(t, fwresource.TestCase{
		ProtoV6ProviderFactories: mock.ProtoV6ProviderFactories(),
		Steps: []fwresource.TestStep{{
			PreConfig:   func() { mock.WriteTFConfig(t, ms.URL(), config) },
			Config:      config,
			ExpectError: regexp.MustCompile(`(?s)inconsistent result after apply.*block count changed from 2 to 1`),
		}},
	})
	if patches := ms.GetRequestsByMethodAndPath("PATCH", prefixListPath); len(patches) != 0 {
		t.Fatalf("PATCHes = %d, want none when the setting is off", len(patches))
	}
}

func TestSingleRowStaysInTheCreate(t *testing.T) {
	ms := newCreateRowsServer(t)
	second := strings.LastIndex(twoRowPrefixList, "  lists {")
	config := mock.ProviderConfig(ms.URL(), "datacenter") + twoRowPrefixList[:second] + "}\n"

	fwresource.UnitTest(t, fwresource.TestCase{
		ProtoV6ProviderFactories: mock.ProtoV6ProviderFactories(),
		Steps: []fwresource.TestStep{
			{PreConfig: func() { mock.WriteTFConfig(t, ms.URL(), config) }, Config: config},
			{Config: config, PlanOnly: true},
		},
	})
	if patches := ms.GetRequestsByMethodAndPath("PATCH", prefixListPath); len(patches) != 0 {
		t.Fatalf("PATCHes = %d, want none for a single row", len(patches))
	}
}

func TestObjectWithFailedRowsIsReplacedByTheNextApply(t *testing.T) {
	ms := newCreateRowsServer(t)
	config := mock.ProviderConfig(ms.URL(), "datacenter") + twoRowPrefixList

	fwresource.UnitTest(t, fwresource.TestCase{
		ProtoV6ProviderFactories: mock.ProtoV6ProviderFactories(),
		Steps: []fwresource.TestStep{
			{
				PreConfig: func() {
					mock.WriteTFConfig(t, ms.URL(), config)
					ms.FailRequests("PATCH", prefixListPath, 1, "rows rejected by the test")
				},
				Config:      config,
				ExpectError: regexp.MustCompile(`(?s)object was created.*rows\s+rejected\s+by\s+the\s+test`),
			},
			{
				Config: config,
				Check:  twoRowChecks(),
				ConfigPlanChecks: fwresource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{
					plancheck.ExpectResourceAction("verity_ipv6_prefix_list.test", plancheck.ResourceActionDestroyBeforeCreate),
				}},
			},
			{Config: config, PlanOnly: true},
		},
	})

	want := "PUT, PATCH, DELETE, PUT, PATCH, DELETE"
	if got := prefixListWrites(ms); got != want {
		t.Fatalf("writes = %s, want %s (the last DELETE is the test's cleanup)", got, want)
	}
}

func TestACLWithFailedRulesIsReplacedByTheNextApply(t *testing.T) {
	ms := newCreateRowsServer(t)
	rule := func(action string) string {
		return "  ipv4_access_list {\n    enable = true\n    action = \"" + action + "\"\n    filter = \"\"\n    filter_ref_type_ = \"\"\n  }\n"
	}
	config := mock.ProviderConfig(ms.URL(), "datacenter") + "resource \"verity_port_acl\" \"test\" {\n  name = \"rows_acl\"\n  enable = true\n" +
		rule("permit") + rule("deny") + strings.ReplaceAll(rule("permit"), "ipv4", "ipv6") + "}\n"

	fwresource.UnitTest(t, fwresource.TestCase{
		ProtoV6ProviderFactories: mock.ProtoV6ProviderFactories(),
		Steps: []fwresource.TestStep{
			{
				PreConfig: func() {
					mock.WriteTFConfig(t, ms.URL(), config)
					ms.FailRequests("PATCH", portACLPath, 1, "rules rejected")
				},
				Config:      config,
				ExpectError: regexp.MustCompile(`(?s)object was created.*rules\s+rejected`),
			},
			{
				Config: config,
				Check: fwresource.ComposeTestCheckFunc(
					fwresource.TestCheckResourceAttr("verity_port_acl.test", "ipv4_access_list.#", "2"),
					fwresource.TestCheckResourceAttr("verity_port_acl.test", "ipv4_access_list.0.action", "permit"),
					fwresource.TestCheckResourceAttr("verity_port_acl.test", "ipv4_access_list.1.action", "deny"),
				),
			},
			{Config: config, PlanOnly: true},
		},
	})
}

func TestCreateLeavesAnExistingObjectAlone(t *testing.T) {
	ms := newCreateRowsServer(t)
	ms.SetGetResponse(prefixListPath, []byte(`{"ipv6_prefix_list": {"rows_pl": {"enable": true, "lists": [
		{"index": 1, "enable": true, "permit_deny": "deny", "ipv6_prefix": "2001:db8::/32", "greater_than_equal_value": null, "less_than_equal_value": null}
	], "object_properties": {"notes": "made by hand"}}}}`))
	config := mock.ProviderConfig(ms.URL(), "datacenter") + twoRowPrefixList

	var writes string
	fwresource.UnitTest(t, fwresource.TestCase{
		ProtoV6ProviderFactories: mock.ProtoV6ProviderFactories(),
		Steps: []fwresource.TestStep{{
			PreConfig: func() { mock.WriteTFConfig(t, ms.URL(), config) },
			Config:    config,
			Check: func(*terraform.State) error {
				writes = prefixListWrites(ms)
				return nil
			},
			ExpectNonEmptyPlan: true,
		}},
	})
	if writes != "" {
		t.Fatalf("the create wrote to an object it didn't create: %s", writes)
	}
}

func prefixListWrites(ms *mock.MockServer) string {
	var methods []string
	for _, request := range ms.GetRequests() {
		if request.Path == prefixListPath && request.Method != "GET" {
			methods = append(methods, request.Method)
		}
	}
	return strings.Join(methods, ", ")
}

func TestCreateKeepsACLRulesWithoutIndexes(t *testing.T) {
	ms := newCreateRowsServer(t)
	config := mock.ProviderConfig(ms.URL(), "datacenter") + `
resource "verity_port_acl" "test" {
  name   = "rows_acl"
  enable = true
  ipv4_access_list {
    enable           = true
    action           = "permit"
    filter           = ""
    filter_ref_type_ = ""
  }
  ipv4_access_list {
    enable           = true
    action           = "deny"
    filter           = ""
    filter_ref_type_ = ""
  }
  ipv6_access_list {
    enable           = false
    action           = "permit"
    filter           = ""
    filter_ref_type_ = ""
  }
}
`
	fwresource.UnitTest(t, fwresource.TestCase{
		ProtoV6ProviderFactories: mock.ProtoV6ProviderFactories(),
		Steps: []fwresource.TestStep{
			{
				PreConfig: func() { mock.WriteTFConfig(t, ms.URL(), config) },
				Config:    config,
				Check: fwresource.ComposeTestCheckFunc(
					fwresource.TestCheckResourceAttr("verity_port_acl.test", "ipv4_access_list.#", "2"),
					fwresource.TestCheckResourceAttr("verity_port_acl.test", "ipv4_access_list.0.index", "1"),
					fwresource.TestCheckResourceAttr("verity_port_acl.test", "ipv4_access_list.0.action", "permit"),
					fwresource.TestCheckResourceAttr("verity_port_acl.test", "ipv4_access_list.1.index", "2"),
					fwresource.TestCheckResourceAttr("verity_port_acl.test", "ipv4_access_list.1.action", "deny"),
					fwresource.TestCheckResourceAttr("verity_port_acl.test", "ipv6_access_list.#", "1"),
				),
			},
			{Config: config, PlanOnly: true},
		},
	})
	puts := ms.GetRequestsByMethodAndPath("PUT", portACLPath)
	if rows, _ := rowsIn(t, puts[0], "port_acl", "rows_acl", "ipv6_access_list"); len(rows) != 1 {
		t.Errorf("the single IPv6 rule should stay in the PUT, got %d", len(rows))
	}
}

func TestCreatePreservesEmptyPortACLLists(t *testing.T) {
	ms := newCreateRowsServer(t)
	config := mock.ProviderConfig(ms.URL(), "datacenter") + `
resource "verity_port_acl" "empty_ipv6" {
  name = "empty_ipv6"
  ipv4_access_list {
    enable           = false
    action           = "deny"
    filter           = ""
    filter_ref_type_ = ""
  }
}

resource "verity_port_acl" "empty_ipv4" {
  name = "empty_ipv4"
  ipv6_access_list {
    enable           = false
    action           = "permit"
    filter           = ""
    filter_ref_type_ = ""
  }
}
`
	fwresource.UnitTest(t, fwresource.TestCase{
		ProtoV6ProviderFactories: mock.ProtoV6ProviderFactories(),
		Steps: []fwresource.TestStep{
			{
				PreConfig: func() { mock.WriteTFConfig(t, ms.URL(), config) },
				Config:    config,
				Check: fwresource.ComposeTestCheckFunc(
					fwresource.TestCheckResourceAttr("verity_port_acl.empty_ipv6", "ipv6_access_list.#", "0"),
					fwresource.TestCheckResourceAttr("verity_port_acl.empty_ipv6", "ipv4_access_list.0.action", "deny"),
					fwresource.TestCheckResourceAttr("verity_port_acl.empty_ipv4", "ipv4_access_list.#", "0"),
					fwresource.TestCheckResourceAttr("verity_port_acl.empty_ipv4", "ipv6_access_list.0.action", "permit"),
				),
			},
			{Config: config, PlanOnly: true},
		},
	})
	patches := ms.GetRequestsByMethodAndPath("PATCH", portACLPath)
	if len(patches) != 1 {
		t.Fatalf("got %d PATCH requests, want one bulk cleanup", len(patches))
	}
	for acl, family := range map[string]string{"empty_ipv4": "ipv4_access_list", "empty_ipv6": "ipv6_access_list"} {
		rows, ok := rowsIn(t, patches[0], "port_acl", acl, family)
		if !ok || len(rows) != 1 {
			t.Fatalf("%s cleanup rows = %v, want one deletion", acl, rows)
		}
		entry, ok := rows[0].(map[string]interface{})
		if !ok || len(entry) != 1 || entry["index"] != float64(1) {
			t.Errorf("%s cleanup row = %v, want index-only deletion", acl, rows[0])
		}
	}
}

func listedIndexes(t *testing.T, request mock.CapturedRequest, wrapper, name, field string) []float64 {
	t.Helper()
	rows, _ := rowsIn(t, request, wrapper, name, field)
	var indexes []float64
	for _, raw := range rows {
		row := raw.(map[string]interface{})
		if len(row) != 1 {
			t.Errorf("%s.%s row = %v, want only its index", name, field, row)
		}
		indexes = append(indexes, row["index"].(float64))
	}
	return indexes
}

func TestCreateRemovesDefaultRowsOnEveryEndpoint(t *testing.T) {
	for name, tc := range map[string]struct {
		path, wrapper string
		defaults      map[string]int
		config        string
		rows          map[string]string
		removed       map[string][]float64
	}{
		"tenant": {
			path: "/api/tenants", wrapper: "tenant",
			defaults: map[string]int{"hgx_hostnames": 1, "route_aggregators": 1, "route_tenants": 1},
			config: `
resource "verity_tenant" "test" {
  name = "trimmed"
  route_tenants {
    index  = 1
    enable = true
    tenant = ""
  }
}
`,
			rows:    map[string]string{"hgx_hostnames.#": "0", "route_aggregators.#": "0", "route_tenants.#": "1", "route_tenants.0.enable": "true"},
			removed: map[string][]float64{"hgx_hostnames": {1}, "route_aggregators": {1}},
		},
		"packet broker": {
			path: "/api/packetbroker", wrapper: "pb_egress_profile",
			defaults: map[string]int{"ipv4_permit": 1, "ipv4_deny": 1, "ipv6_permit": 1, "ipv6_deny": 1},
			config: `
resource "verity_packet_broker" "test" {
  name = "trimmed"
  ipv4_permit {
    index            = 1
    enable           = true
    filter           = ""
    filter_ref_type_ = ""
  }
}
`,
			rows:    map[string]string{"ipv4_permit.#": "1", "ipv4_permit.0.enable": "true", "ipv4_deny.#": "0", "ipv6_permit.#": "0", "ipv6_deny.#": "0"},
			removed: map[string][]float64{"ipv4_deny": {1}, "ipv6_permit": {1}, "ipv6_deny": {1}},
		},
		"port profile with one of four rows": {
			path: "/api/ethportprofiles", wrapper: "eth_port_profile_",
			defaults: map[string]int{"services": 4},
			config: `
resource "verity_eth_port_profile" "test" {
  name = "trimmed"
  services {
    index          = 1
    row_num_enable = true
  }
}
`,
			rows:    map[string]string{"services.#": "1", "services.0.row_num_enable": "true"},
			removed: map[string][]float64{"services": {2, 3, 4}},
		},
	} {
		t.Run(name, func(t *testing.T) {
			ms := newCreateRowsServer(t)
			ms.SetGetResponse(tc.path, []byte(`{}`))
			for field, count := range tc.defaults {
				ms.SetDefaultRows(tc.path, field, count)
			}
			config := mock.ProviderConfig(ms.URL(), "datacenter") + tc.config
			address := regexp.MustCompile(`"(verity_\w+)"`).FindStringSubmatch(tc.config)[1] + ".test"
			var checks []fwresource.TestCheckFunc
			for attribute, value := range tc.rows {
				checks = append(checks, fwresource.TestCheckResourceAttr(address, attribute, value))
			}
			fwresource.UnitTest(t, fwresource.TestCase{
				ProtoV6ProviderFactories: mock.ProtoV6ProviderFactories(),
				Steps: []fwresource.TestStep{
					{
						PreConfig: func() { mock.WriteTFConfig(t, ms.URL(), config) },
						Config:    config,
						Check:     fwresource.ComposeTestCheckFunc(checks...),
					},
					{Config: config, PlanOnly: true},
				},
			})
			patches := ms.GetRequestsByMethodAndPath("PATCH", tc.path)
			if len(patches) != 1 {
				t.Fatalf("PATCHes = %d, want one cleanup", len(patches))
			}
			for field := range tc.defaults {
				if got := listedIndexes(t, patches[0], tc.wrapper, "trimmed", field); !reflect.DeepEqual(got, tc.removed[field]) {
					t.Errorf("%s: removed %v, want %v", field, got, tc.removed[field])
				}
			}
		})
	}
}

func TestRowsAreSetBeforeDependentTypesAreCreated(t *testing.T) {
	ms := newCreateRowsServer(t)
	config := mock.ProviderConfig(ms.URL(), "datacenter") + twoRowPrefixList + `
resource "verity_ipv6_prefix_list" "plain" {
  name   = "plain_pl"
  enable = true
}

resource "verity_tenant" "later" {
  name = "rows_tenant"
}
`
	fwresource.UnitTest(t, fwresource.TestCase{
		ProtoV6ProviderFactories: mock.ProtoV6ProviderFactories(),
		Steps: []fwresource.TestStep{{
			PreConfig: func() { mock.WriteTFConfig(t, ms.URL(), config) },
			Config:    config,
			Check:     fwresource.TestCheckResourceAttr("verity_ipv6_prefix_list.plain", "lists.#", "0"),
		}},
	})
	var writes []string
	for _, request := range ms.GetRequests() {
		if request.Method == "PUT" || request.Method == "PATCH" {
			writes = append(writes, request.Method+" "+request.Path)
		}
	}
	want := "PUT /api/ipv6prefixlists, PATCH /api/ipv6prefixlists, PATCH /api/ipv6prefixlists, PUT /api/tenants"
	if got := strings.Join(writes, ", "); got != want {
		t.Fatalf("writes = %s\nwant     %s", got, want)
	}
}
