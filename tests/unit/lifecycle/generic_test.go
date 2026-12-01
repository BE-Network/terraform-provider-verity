package lifecycle

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/terraform"

	"terraform-provider-verity/internal/bulkops"
	"terraform-provider-verity/tests/unit/mock"
)

func TestSwitchpointPostOperationMissingAutoAssignedFields(t *testing.T) {
	oldDelay, oldBackoff := bulkops.ResponseProcessorDelay, bulkops.PostOperationVerificationBackoff
	bulkops.ResponseProcessorDelay, bulkops.PostOperationVerificationBackoff = 0, 0
	t.Cleanup(func() {
		bulkops.ResponseProcessorDelay, bulkops.PostOperationVerificationBackoff = oldDelay, oldBackoff
	})

	ms := mock.NewMockServer("datacenter")
	defer ms.Close()
	if err := ms.LoadResponsesFromDir(mock.ResponsesDir("datacenter")); err != nil {
		t.Fatal(err)
	}
	name := "missing-auto-assigned"
	fields := []string{
		"bgp_as_number_auto_assigned_", "switch_vtep_id_ip_mask_auto_assigned_", "switch_router_id_ip_mask_auto_assigned_",
		"controller_ip_and_mask_auto_assigned_", "switch_ip_and_mask_auto_assigned_",
		"ssh_key_or_password_encrypted_auto_assigned_", "gateway_auto_assigned_", "switch_gateway_auto_assigned_",
		"lldp_search_string_auto_assigned_", "username_auto_assigned_",
	}
	ms.SetPostGetOmissions("/api/switchpoints", "switchpoint", name, fields, 4)

	config := mock.ProviderConfig(ms.URL(), "datacenter") + fmt.Sprintf(`
resource "verity_switchpoint" "test" {
  name = %q
  bgp_as_number_auto_assigned_ = true
  switch_vtep_id_ip_mask_auto_assigned_ = true
  switch_router_id_ip_mask_auto_assigned_ = true
  controller_ip_and_mask_auto_assigned_ = true
  switch_ip_and_mask_auto_assigned_ = false
  ssh_key_or_password_encrypted_auto_assigned_ = true
  gateway_auto_assigned_ = true
  switch_gateway_auto_assigned_ = true
  lldp_search_string_auto_assigned_ = true
  username_auto_assigned_ = true
}
`, name)

	resource.UnitTest(t, resource.TestCase{ProtoV6ProviderFactories: mock.ProtoV6ProviderFactories(), Steps: []resource.TestStep{{
		Config: config,
		Check: resource.ComposeAggregateTestCheckFunc(
			resource.TestCheckResourceAttr("verity_switchpoint.test", "bgp_as_number_auto_assigned_", "true"),
			resource.TestCheckResourceAttr("verity_switchpoint.test", "switch_vtep_id_ip_mask_auto_assigned_", "true"),
			resource.TestCheckResourceAttr("verity_switchpoint.test", "switch_router_id_ip_mask_auto_assigned_", "true"),
			resource.TestCheckResourceAttr("verity_switchpoint.test", "controller_ip_and_mask_auto_assigned_", "true"),
			resource.TestCheckResourceAttr("verity_switchpoint.test", "switch_ip_and_mask_auto_assigned_", "false"),
			resource.TestCheckResourceAttr("verity_switchpoint.test", "ssh_key_or_password_encrypted_auto_assigned_", "true"),
			resource.TestCheckResourceAttr("verity_switchpoint.test", "gateway_auto_assigned_", "true"),
			resource.TestCheckResourceAttr("verity_switchpoint.test", "switch_gateway_auto_assigned_", "true"),
			resource.TestCheckResourceAttr("verity_switchpoint.test", "lldp_search_string_auto_assigned_", "true"),
			resource.TestCheckResourceAttr("verity_switchpoint.test", "username_auto_assigned_", "true"),
		),
	}}})
}

func TestSwitchpointAutoAssignmentUpdateOmitsPairedValues(t *testing.T) {
	oldDelay, oldBackoff := bulkops.ResponseProcessorDelay, bulkops.PostOperationVerificationBackoff
	bulkops.ResponseProcessorDelay, bulkops.PostOperationVerificationBackoff = 0, 0
	t.Cleanup(func() {
		bulkops.ResponseProcessorDelay, bulkops.PostOperationVerificationBackoff = oldDelay, oldBackoff
	})

	ms := mock.NewMockServer("datacenter")
	defer ms.Close()
	if err := ms.LoadResponsesFromDir(mock.ResponsesDir("datacenter")); err != nil {
		t.Fatal(err)
	}

	const name = "switchpoint-auto-update"
	manualConfig := mock.ProviderConfig(ms.URL(), "datacenter") + fmt.Sprintf(`
resource "verity_switchpoint" "test" {
  name = %q
  gateway = "10.9.9.9"
  gateway_auto_assigned_ = false
  switch_gateway = "10.9.9.1"
  switch_gateway_auto_assigned_ = false
  lldp_search_string = "uplink"
  lldp_search_string_auto_assigned_ = false
  username = "operator"
  username_auto_assigned_ = false
  ssh_key_or_password_encrypted = "encrypted-secret"
  ssh_key_or_password_encrypted_auto_assigned_ = false
}
`, name)
	autoConfig := mock.ProviderConfig(ms.URL(), "datacenter") + fmt.Sprintf(`
resource "verity_switchpoint" "test" {
  name = %q
  gateway_auto_assigned_ = true
  switch_gateway_auto_assigned_ = true
  lldp_search_string_auto_assigned_ = true
  username_auto_assigned_ = true
  ssh_key_or_password_encrypted_auto_assigned_ = true
}
`, name)

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: mock.ProtoV6ProviderFactories(),
		Steps: []resource.TestStep{
			{
				PreConfig: func() { mock.WriteTFConfig(t, ms.URL(), manualConfig) },
				Config:    manualConfig,
			},
			{
				PreConfig: func() { mock.WriteTFConfig(t, ms.URL(), autoConfig) },
				Config:    autoConfig,
				Check: func(_ *terraform.State) error {
					patches := ms.GetRequestsByMethodAndPath("PATCH", "/api/switchpoints")
					if len(patches) == 0 {
						return fmt.Errorf("no PATCH request captured for switchpoint auto-assignment update")
					}

					body := patches[len(patches)-1].Body
					basePath := "switchpoint." + name
					for _, pair := range [][2]string{
						{"gateway", "gateway_auto_assigned_"},
						{"switch_gateway", "switch_gateway_auto_assigned_"},
						{"lldp_search_string", "lldp_search_string_auto_assigned_"},
						{"username", "username_auto_assigned_"},
						{"ssh_key_or_password_encrypted", "ssh_key_or_password_encrypted_auto_assigned_"},
					} {
						mock.AssertFieldAbsent(t, body, basePath+"."+pair[0])
						mock.AssertFieldEquals(t, body, basePath+"."+pair[1], true)
					}
					return nil
				},
			},
		},
	})
}

var deleteParamOverrides = map[string]string{
	"endpoint_bundle":     "bundle_name",
	"eth_port_profile_":   "profile_name",
	"eth_port_settings":   "port_name",
	"gateway_profile":     "profile_name",
	"voice_port_profiles": "voice_port_profile_name",
}

func detectRefPairs(rs resourceSchemaInfo) [][2]string {
	refTypeNames := make(map[string]bool)
	for _, fi := range rs.Attributes {
		if strings.HasSuffix(fi.Name, "_ref_type_") {
			refTypeNames[fi.Name] = true
		}
	}
	var pairs [][2]string
	for refType := range refTypeNames {
		base := strings.TrimSuffix(refType, "_ref_type_")
		for _, fi := range rs.Attributes {
			if fi.Name == base {
				pairs = append(pairs, [2]string{base, refType})
				break
			}
		}
	}
	return pairs
}

func detectNullableFields(rs resourceSchemaInfo) []fieldInfo {
	autoAssignedValues := make(map[string]bool)
	for _, fi := range rs.Attributes {
		if strings.HasSuffix(fi.Name, "_auto_assigned_") {
			autoAssignedValues[strings.TrimSuffix(fi.Name, "_auto_assigned_")] = true
		}
	}
	var result []fieldInfo
	for _, fi := range rs.Attributes {
		if fi.Type != "int64" && fi.Type != "number" {
			continue
		}
		if fi.Name == "name" || fi.Name == "index" {
			continue
		}
		if autoAssignedValues[fi.Name] {
			continue
		}
		result = append(result, fi)
	}
	return result
}

func detectAutoAssignedPairs(rs resourceSchemaInfo) map[string]string {
	result := make(map[string]string)
	for _, fi := range rs.Attributes {
		if fi.Type == "bool" && strings.HasSuffix(fi.Name, "_auto_assigned_") {
			valueName := strings.TrimSuffix(fi.Name, "_auto_assigned_")
			for _, vf := range rs.Attributes {
				if vf.Name == valueName {
					result[fi.Name] = valueName
					break
				}
			}
		}
	}
	return result
}

func generateNameOnlyHCL(tfType, resourceName string) string {
	return fmt.Sprintf("resource %q %q {\n  name = %q\n}\n", tfType, "test", resourceName)
}

func generateHCLWithExcludes(t *testing.T, rs resourceSchemaInfo, tfType, resourceName, mode, modeFieldsKey string,
	overrides map[string]string, excludes map[string]bool) string {
	var b strings.Builder
	b.WriteString(fmt.Sprintf("resource %q %q {\n", tfType, "test"))

	for _, fi := range rs.Attributes {
		if excludes != nil && excludes[fi.Name] {
			continue
		}
		if !fieldAppliesToMode(t, modeFieldsKey, fi.Name, mode) {
			continue
		}
		val := defaultHCLValue(fi)
		if fi.Name == "name" {
			val = fmt.Sprintf("%q", resourceName)
		}
		if override, ok := overrides[fi.Name]; ok {
			val = override
		}
		b.WriteString(fmt.Sprintf("  %s = %s\n", fi.Name, val))
	}

	for _, block := range rs.Blocks {
		if excludes != nil && excludes[block.Name] {
			continue
		}
		if !fieldAppliesToMode(t, modeFieldsKey, block.Name, mode) {
			continue
		}
		if len(block.Fields) == 0 {
			continue
		}
		b.WriteString(fmt.Sprintf("\n  %s {\n", block.Name))
		for _, fi := range block.Fields {
			nestedKey := block.Name + "." + fi.Name
			if excludes != nil && excludes[nestedKey] {
				continue
			}
			if !fieldAppliesToMode(t, modeFieldsKey, nestedKey, mode) {
				continue
			}
			val := defaultHCLValue(fi)
			if override, ok := overrides[nestedKey]; ok {
				val = override
			}
			b.WriteString(fmt.Sprintf("    %s = %s\n", fi.Name, val))
		}
		b.WriteString("  }\n")
	}

	b.WriteString("}\n")
	return b.String()
}

func mergeOverrides(base, extra map[string]string) map[string]string {
	result := make(map[string]string)
	for k, v := range base {
		result[k] = v
	}
	for k, v := range extra {
		result[k] = v
	}
	return result
}

func generateHCLWithBlockCount(t *testing.T, rs resourceSchemaInfo, tfType, resourceName, mode, modeFieldsKey string,
	overrides map[string]string, indexedBlockCount int) string {
	var b strings.Builder
	b.WriteString(fmt.Sprintf("resource %q %q {\n", tfType, "test"))

	for _, fi := range rs.Attributes {
		if !fieldAppliesToMode(t, modeFieldsKey, fi.Name, mode) {
			continue
		}
		val := defaultHCLValue(fi)
		if fi.Name == "name" {
			val = fmt.Sprintf("%q", resourceName)
		}
		if override, ok := overrides[fi.Name]; ok {
			val = override
		}
		b.WriteString(fmt.Sprintf("  %s = %s\n", fi.Name, val))
	}

	for _, block := range rs.Blocks {
		if !fieldAppliesToMode(t, modeFieldsKey, block.Name, mode) {
			continue
		}
		if len(block.Fields) == 0 {
			continue
		}

		hasIndex := false
		for _, fi := range block.Fields {
			if fi.Name == "index" {
				hasIndex = true
				break
			}
		}

		count := 1
		if hasIndex && indexedBlockCount > 1 {
			count = indexedBlockCount
		}

		for i := 1; i <= count; i++ {
			b.WriteString(fmt.Sprintf("\n  %s {\n", block.Name))
			for _, fi := range block.Fields {
				nestedKey := block.Name + "." + fi.Name
				if !fieldAppliesToMode(t, modeFieldsKey, nestedKey, mode) {
					continue
				}
				val := defaultHCLValue(fi)
				if fi.Name == "index" {
					val = fmt.Sprintf("%d", i)
				}
				if override, ok := overrides[nestedKey]; ok {
					val = override
				}
				b.WriteString(fmt.Sprintf("    %s = %s\n", fi.Name, val))
			}
			b.WriteString("  }\n")
		}
	}

	b.WriteString("}\n")
	return b.String()
}

func collectExcludedModeFields(t *testing.T, rs resourceSchemaInfo, modeFieldsKey, mode string) []string {
	var excluded []string
	for _, fi := range rs.Attributes {
		if !fieldAppliesToMode(t, modeFieldsKey, fi.Name, mode) {
			excluded = append(excluded, fi.Name)
		}
	}
	for _, block := range rs.Blocks {
		if !fieldAppliesToMode(t, modeFieldsKey, block.Name, mode) {
			excluded = append(excluded, block.Name)
			continue
		}
		for _, fi := range block.Fields {
			nestedKey := block.Name + "." + fi.Name
			if !fieldAppliesToMode(t, modeFieldsKey, nestedKey, mode) {
				excluded = append(excluded, nestedKey)
			}
		}
	}
	return excluded
}

func deleteParamName(wrapperKey string) string {
	if override, ok := deleteParamOverrides[wrapperKey]; ok {
		return override
	}
	return wrapperKey + "_name"
}

func TestGeneric_PutOnlyName(t *testing.T) {
	t.Parallel()
	for _, tc := range allResourceTests {
		t.Run(tc.TerraformType, func(t *testing.T) {
			t.Parallel()
			if tc.SkipCreate {
				t.Skipf("%s is update-only, skipping", tc.TerraformType)
			}

			ms := mock.NewMockServer(tc.Mode)
			defer ms.Close()
			if err := ms.LoadResponsesFromDir(mock.ResponsesDir(tc.Mode)); err != nil {
				t.Fatalf("failed to load responses: %v", err)
			}

			rs := inspectSchema(tc.Factory)
			autoAssigned := detectAutoAssignedPairs(rs)

			resourceName := "nom_" + tc.ResourceName
			hcl := generateNameOnlyHCL(tc.TerraformType, resourceName)
			config := mock.ProviderConfig(ms.URL(), tc.Mode) + hcl

			allowedOptional := make(map[string]bool)
			for flag, value := range autoAssigned {
				allowedOptional[flag] = true
				allowedOptional[value] = true
			}

			resource.UnitTest(t, resource.TestCase{
				ProtoV6ProviderFactories: mock.ProtoV6ProviderFactories(),
				Steps: []resource.TestStep{
					{
						Config: config,
						Check: func(s *terraform.State) error {
							puts := ms.GetRequestsByMethodAndPath("PUT", tc.APIPath)
							if len(puts) == 0 {
								return fmt.Errorf("no PUT request captured for %s", tc.APIPath)
							}
							body := puts[len(puts)-1].Body
							path := tc.WrapperKey + "." + resourceName
							mock.AssertFieldAbsent(t, body, path+".name")

							val, found := body[tc.WrapperKey]
							if !found {
								return fmt.Errorf("wrapper %q not found", tc.WrapperKey)
							}
							wrapper := val.(map[string]interface{})
							obj := wrapper[resourceName].(map[string]interface{})
							for key := range obj {
								if allowedOptional[key] {
									continue
								}
								t.Errorf("unexpected field %q in PUT for name-only create", key)
							}
							return nil
						},
					},
				},
			})
		})
	}
}

func TestGeneric_PatchEnableField(t *testing.T) {
	t.Parallel()
	for _, tc := range allResourceTests {
		t.Run(tc.TerraformType, func(t *testing.T) {
			t.Parallel()
			if tc.SkipCreate {
				t.Skipf("%s is update-only, skipping", tc.TerraformType)
			}

			rs := inspectSchema(tc.Factory)
			hasEnable := false
			for _, attribute := range rs.Attributes {
				hasEnable = hasEnable || attribute.Name == "enable"
			}
			if !hasEnable {
				t.Skipf("%s has no enable field", tc.TerraformType)
			}

			ms := mock.NewMockServer(tc.Mode)
			defer ms.Close()
			if err := ms.LoadResponsesFromDir(mock.ResponsesDir(tc.Mode)); err != nil {
				t.Fatalf("failed to load responses: %v", err)
			}

			resourceName := "pat_" + tc.ResourceName
			modeKey := tc.modeFieldsKey()

			createOverrides := mergeOverrides(tc.Overrides, map[string]string{"enable": "true"})
			updateOverrides := mergeOverrides(tc.Overrides, map[string]string{"enable": "false"})

			createHCL := generateHCLWithExcludes(t, rs, tc.TerraformType, resourceName, tc.Mode, modeKey, createOverrides, nil)
			updateHCL := generateHCLWithExcludes(t, rs, tc.TerraformType, resourceName, tc.Mode, modeKey, updateOverrides, nil)

			createConfig := mock.ProviderConfig(ms.URL(), tc.Mode) + createHCL
			updateConfig := mock.ProviderConfig(ms.URL(), tc.Mode) + updateHCL

			resource.UnitTest(t, resource.TestCase{
				ProtoV6ProviderFactories: mock.ProtoV6ProviderFactories(),
				Steps: []resource.TestStep{
					{
						PreConfig: func() { mock.WriteTFConfig(t, ms.URL(), createConfig) },
						Config:    createConfig,
						Check: func(s *terraform.State) error {
							ms.Reset()
							return nil
						},
					},
					{
						PreConfig: func() { mock.WriteTFConfig(t, ms.URL(), updateConfig) },
						Config:    updateConfig,
						Check: func(s *terraform.State) error {
							patches := ms.GetRequestsByMethodAndPath("PATCH", tc.APIPath)
							if len(patches) == 0 {
								return fmt.Errorf("no PATCH request captured for %s", tc.APIPath)
							}
							body := patches[len(patches)-1].Body
							path := tc.WrapperKey + "." + resourceName
							mock.AssertFieldEquals(t, body, path+".enable", false)
							mock.AssertOnlyFields(t, body, path, []string{"enable"})
							return nil
						},
					},
				},
			})
		})
	}
}

func TestGeneric_RequiredQueryParams(t *testing.T) {
	t.Parallel()
	for _, tc := range allResourceTests {
		if len(tc.RequiredQueryParams) == 0 {
			continue
		}
		t.Run(tc.TerraformType, func(t *testing.T) {
			t.Parallel()

			ms := mock.NewMockServer(tc.Mode)
			defer ms.Close()
			if err := ms.LoadResponsesFromDir(mock.ResponsesDir(tc.Mode)); err != nil {
				t.Fatalf("failed to load responses: %v", err)
			}

			rs := inspectSchema(tc.Factory)
			modeKey := tc.modeFieldsKey()
			resourceName := "qp_" + tc.ResourceName
			basePath := tc.WrapperKey + "." + resourceName

			createOverrides := mergeOverrides(tc.Overrides, map[string]string{"enable": "true"})
			updateOverrides := mergeOverrides(tc.Overrides, map[string]string{"enable": "false"})

			createHCL := generateHCLWithExcludes(t, rs, tc.TerraformType, resourceName, tc.Mode, modeKey, createOverrides, nil)
			updateHCL := generateHCLWithExcludes(t, rs, tc.TerraformType, resourceName, tc.Mode, modeKey, updateOverrides, nil)

			createConfig := mock.ProviderConfig(ms.URL(), tc.Mode) + createHCL
			updateConfig := mock.ProviderConfig(ms.URL(), tc.Mode) + updateHCL

			resource.UnitTest(t, resource.TestCase{
				ProtoV6ProviderFactories: mock.ProtoV6ProviderFactories(),
				Steps: []resource.TestStep{
					{
						PreConfig: func() { mock.WriteTFConfig(t, ms.URL(), createConfig) },
						Config:    createConfig,
						Check: func(s *terraform.State) error {
							ms.Reset()
							return nil
						},
					},
					{
						PreConfig: func() { mock.WriteTFConfig(t, ms.URL(), updateConfig) },
						Config:    updateConfig,
						Check: func(s *terraform.State) error {
							patches := ms.GetRequestsByMethodAndPath("PATCH", tc.APIPath)
							if len(patches) == 0 {
								return fmt.Errorf("no PATCH request captured for %s", tc.APIPath)
							}
							patch := patches[len(patches)-1]

							mock.AssertFieldEquals(t, patch.Body, basePath+".enable", false)
							mock.AssertOnlyFields(t, patch.Body, basePath, []string{"enable"})

							for param, expected := range tc.RequiredQueryParams {
								values := patch.QueryParams[param]
								if len(values) == 0 || values[0] != expected {
									t.Errorf("PATCH query param %q = %v, want [%s]", param, values, expected)
								}
							}
							return nil
						},
					},
				},
			})
		})
	}
}

func TestGeneric_RefFieldPairsInPut(t *testing.T) {
	t.Parallel()
	for _, tc := range allResourceTests {
		t.Run(tc.TerraformType, func(t *testing.T) {
			t.Parallel()
			if tc.SkipCreate {
				t.Skipf("%s is update-only, skipping", tc.TerraformType)
			}

			rs := inspectSchema(tc.Factory)
			modeKey := tc.modeFieldsKey()
			refPairs := detectRefPairs(rs)

			var applicablePairs [][2]string
			for _, pair := range refPairs {
				if fieldAppliesToMode(t, modeKey, pair[0], tc.Mode) {
					applicablePairs = append(applicablePairs, pair)
				}
			}
			if len(applicablePairs) == 0 {
				t.Skipf("%s has no ref_type_ fields, skipping", tc.TerraformType)
			}

			ms := mock.NewMockServer(tc.Mode)
			defer ms.Close()
			if err := ms.LoadResponsesFromDir(mock.ResponsesDir(tc.Mode)); err != nil {
				t.Fatalf("failed to load responses: %v", err)
			}

			resourceName := "ref_" + tc.ResourceName
			overrides := mergeOverrides(tc.Overrides, nil)
			for _, pair := range applicablePairs {
				overrides[pair[0]] = `"TestRefValue"`
				overrides[pair[1]] = `"test_ref_type"`
			}

			hcl := generateHCLWithExcludes(t, rs, tc.TerraformType, resourceName, tc.Mode, modeKey, overrides, nil)
			config := mock.ProviderConfig(ms.URL(), tc.Mode) + hcl

			resource.UnitTest(t, resource.TestCase{
				ProtoV6ProviderFactories: mock.ProtoV6ProviderFactories(),
				Steps: []resource.TestStep{
					{
						PreConfig: func() { mock.WriteTFConfig(t, ms.URL(), config) },
						Config:    config,
						Check: func(s *terraform.State) error {
							puts := ms.GetRequestsByMethodAndPath("PUT", tc.APIPath)
							if len(puts) == 0 {
								return fmt.Errorf("no PUT request captured for %s", tc.APIPath)
							}
							body := puts[len(puts)-1].Body
							basePath := tc.WrapperKey + "." + resourceName

							for _, pair := range applicablePairs {
								mock.AssertFieldEquals(t, body, basePath+"."+pair[0], "TestRefValue")
								mock.AssertFieldEquals(t, body, basePath+"."+pair[1], "test_ref_type")
							}
							return nil
						},
					},
				},
			})
		})
	}
}

func TestGeneric_NullableFieldTransitions(t *testing.T) {
	t.Parallel()
	for _, tc := range allResourceTests {
		t.Run(tc.TerraformType, func(t *testing.T) {
			t.Parallel()
			if tc.SkipCreate {
				t.Skipf("%s is update-only, skipping", tc.TerraformType)
			}

			rs := inspectSchema(tc.Factory)
			modeKey := tc.modeFieldsKey()

			nullableFields := detectNullableFields(rs)
			var applicable []fieldInfo
			for _, fi := range nullableFields {
				if fieldAppliesToMode(t, modeKey, fi.Name, tc.Mode) {
					applicable = append(applicable, fi)
				}
			}
			if len(applicable) == 0 {
				t.Skipf("%s has no nullable fields, skipping", tc.TerraformType)
			}

			target := applicable[0]
			ms := mock.NewMockServer(tc.Mode)
			defer ms.Close()
			if err := ms.LoadResponsesFromDir(mock.ResponsesDir(tc.Mode)); err != nil {
				t.Fatalf("failed to load responses: %v", err)
			}

			resourceName := "nul_" + tc.ResourceName
			basePath := tc.WrapperKey + "." + resourceName

			initVal := "42"
			if target.Type == "number" {
				initVal = "1.5"
			}

			createOverrides := mergeOverrides(tc.Overrides, map[string]string{target.Name: initVal})
			nullOverrides := mergeOverrides(tc.Overrides, map[string]string{target.Name: "null"})
			zeroOverrides := mergeOverrides(tc.Overrides, map[string]string{target.Name: "0"})

			createHCL := generateHCLWithExcludes(t, rs, tc.TerraformType, resourceName, tc.Mode, modeKey, createOverrides, nil)
			nullHCL := generateHCLWithExcludes(t, rs, tc.TerraformType, resourceName, tc.Mode, modeKey, nullOverrides, nil)
			zeroHCL := generateHCLWithExcludes(t, rs, tc.TerraformType, resourceName, tc.Mode, modeKey, zeroOverrides, nil)

			createConfig := mock.ProviderConfig(ms.URL(), tc.Mode) + createHCL
			nullConfig := mock.ProviderConfig(ms.URL(), tc.Mode) + nullHCL
			zeroConfig := mock.ProviderConfig(ms.URL(), tc.Mode) + zeroHCL

			t.Logf("Testing nullable transitions for field %q (%s)", target.Name, target.Type)

			resource.UnitTest(t, resource.TestCase{
				ProtoV6ProviderFactories: mock.ProtoV6ProviderFactories(),
				Steps: []resource.TestStep{

					{
						PreConfig: func() { mock.WriteTFConfig(t, ms.URL(), createConfig) },
						Config:    createConfig,
						Check: func(s *terraform.State) error {
							ms.Reset()
							return nil
						},
					},

					{
						PreConfig: func() { mock.WriteTFConfig(t, ms.URL(), nullConfig) },
						Config:    nullConfig,
						Check: func(s *terraform.State) error {
							patches := ms.GetRequestsByMethodAndPath("PATCH", tc.APIPath)
							if len(patches) == 0 {
								return fmt.Errorf("no PATCH for %s after %s→null", tc.APIPath, target.Name)
							}
							body := patches[len(patches)-1].Body
							mock.AssertFieldNull(t, body, basePath+"."+target.Name)
							ms.Reset()
							return nil
						},
					},

					{
						PreConfig: func() { mock.WriteTFConfig(t, ms.URL(), zeroConfig) },
						Config:    zeroConfig,
						Check: func(s *terraform.State) error {
							patches := ms.GetRequestsByMethodAndPath("PATCH", tc.APIPath)
							if len(patches) == 0 {
								return fmt.Errorf("no PATCH for %s after null→0", tc.APIPath)
							}
							body := patches[len(patches)-1].Body
							mock.AssertFieldEquals(t, body, basePath+"."+target.Name, 0)
							return nil
						},
					},
				},
			})
		})
	}
}

func TestGeneric_AutoAssignedFieldsExcluded(t *testing.T) {
	t.Parallel()
	for _, tc := range allResourceTests {
		t.Run(tc.TerraformType, func(t *testing.T) {
			t.Parallel()
			if tc.SkipCreate {
				t.Skipf("%s is update-only, skipping", tc.TerraformType)
			}

			rs := inspectSchema(tc.Factory)
			autoAssigned := detectAutoAssignedPairs(rs)
			if len(autoAssigned) == 0 {
				t.Skipf("%s has no auto-assigned fields, skipping", tc.TerraformType)
			}

			ms := mock.NewMockServer(tc.Mode)
			defer ms.Close()
			if err := ms.LoadResponsesFromDir(mock.ResponsesDir(tc.Mode)); err != nil {
				t.Fatalf("failed to load responses: %v", err)
			}

			resourceName := "aut_" + tc.ResourceName
			modeKey := tc.modeFieldsKey()
			overrides := make(map[string]string)
			excludes := make(map[string]bool)
			for k, v := range tc.Overrides {
				overrides[k] = v
			}
			for flag, valueField := range autoAssigned {
				overrides[flag] = "true"
				excludes[valueField] = true
			}

			enrichment := make(map[string]interface{})
			for _, valueField := range autoAssigned {
				for _, fi := range rs.Attributes {
					if fi.Name == valueField {
						switch fi.Type {
						case "int64":
							enrichment[valueField] = float64(99999)
						case "number":
							enrichment[valueField] = float64(99.99)
						case "string":
							enrichment[valueField] = "auto_generated"
						}
						break
					}
				}
			}
			ms.SetPostPutEnrichment(tc.APIPath, tc.WrapperKey, resourceName, enrichment)

			hcl := generateHCLWithExcludes(t, rs, tc.TerraformType, resourceName, tc.Mode, modeKey, overrides, excludes)
			config := mock.ProviderConfig(ms.URL(), tc.Mode) + hcl

			t.Logf("Auto-assigned pairs: %v", autoAssigned)

			resource.UnitTest(t, resource.TestCase{
				ProtoV6ProviderFactories: mock.ProtoV6ProviderFactories(),
				Steps: []resource.TestStep{
					{
						PreConfig: func() { mock.WriteTFConfig(t, ms.URL(), config) },
						Config:    config,
						Check: func(s *terraform.State) error {
							puts := ms.GetRequestsByMethodAndPath("PUT", tc.APIPath)
							if len(puts) == 0 {
								return fmt.Errorf("no PUT request captured for %s", tc.APIPath)
							}
							body := puts[len(puts)-1].Body
							basePath := tc.WrapperKey + "." + resourceName

							for flag := range autoAssigned {
								mock.AssertFieldEquals(t, body, basePath+"."+flag, true)
							}
							for _, valueField := range autoAssigned {
								mock.AssertFieldAbsent(t, body, basePath+"."+valueField)
							}
							return nil
						},
					},
				},
			})
		})
	}
}

func TestGeneric_Delete(t *testing.T) {
	t.Parallel()
	for _, tc := range allResourceTests {
		t.Run(tc.TerraformType, func(t *testing.T) {
			t.Parallel()
			if tc.SkipCreate {
				t.Skipf("%s is update-only (no delete), skipping", tc.TerraformType)
			}

			ms := mock.NewMockServer(tc.Mode)
			defer ms.Close()
			if err := ms.LoadResponsesFromDir(mock.ResponsesDir(tc.Mode)); err != nil {
				t.Fatalf("failed to load responses: %v", err)
			}

			resourceName := "del_" + tc.ResourceName
			hcl := generateNameOnlyHCL(tc.TerraformType, resourceName)
			createConfig := mock.ProviderConfig(ms.URL(), tc.Mode) + hcl
			emptyConfig := mock.ProviderConfig(ms.URL(), tc.Mode)

			resource.UnitTest(t, resource.TestCase{
				ProtoV6ProviderFactories: mock.ProtoV6ProviderFactories(),
				Steps: []resource.TestStep{
					{
						Config: createConfig,
						Check: func(s *terraform.State) error {
							ms.Reset()
							return nil
						},
					},
					{
						Config: emptyConfig,
						Check: func(s *terraform.State) error {
							deletes := ms.GetRequestsByMethodAndPath("DELETE", tc.APIPath)
							if len(deletes) == 0 {
								return fmt.Errorf("no DELETE requests captured for %s", tc.APIPath)
							}
							del := deletes[len(deletes)-1]
							paramName := deleteParamName(tc.WrapperKey)
							mock.AssertDeleteQueryParams(t, del, paramName, []string{resourceName})
							return nil
						},
					},
				},
			})
		})
	}
}

func TestGeneric_PatchRefFieldPairs(t *testing.T) {
	t.Parallel()
	for _, tc := range allResourceTests {
		t.Run(tc.TerraformType, func(t *testing.T) {
			t.Parallel()
			if tc.SkipCreate {
				t.Skipf("%s is update-only, skipping", tc.TerraformType)
			}

			rs := inspectSchema(tc.Factory)
			modeKey := tc.modeFieldsKey()

			refPairs := detectRefPairs(rs)
			var applicablePairs [][2]string
			for _, pair := range refPairs {
				if fieldAppliesToMode(t, modeKey, pair[0], tc.Mode) {
					applicablePairs = append(applicablePairs, pair)
				}
			}
			if len(applicablePairs) == 0 {
				t.Skipf("%s has no ref_type_ fields, skipping", tc.TerraformType)
			}

			ms := mock.NewMockServer(tc.Mode)
			defer ms.Close()
			if err := ms.LoadResponsesFromDir(mock.ResponsesDir(tc.Mode)); err != nil {
				t.Fatalf("failed to load responses: %v", err)
			}

			resourceName := "prf_" + tc.ResourceName
			basePath := tc.WrapperKey + "." + resourceName

			createOverrides := mergeOverrides(tc.Overrides, nil)
			for _, pair := range applicablePairs {
				createOverrides[pair[0]] = `"OldRefValue"`
				createOverrides[pair[1]] = `"old_ref_type"`
			}

			updateOverrides := mergeOverrides(tc.Overrides, nil)
			for i, pair := range applicablePairs {
				if i == 0 {
					updateOverrides[pair[0]] = `"NewRefValue"`
					updateOverrides[pair[1]] = `"new_ref_type"`
				} else {
					updateOverrides[pair[0]] = `"OldRefValue"`
					updateOverrides[pair[1]] = `"old_ref_type"`
				}
			}

			createHCL := generateHCLWithExcludes(t, rs, tc.TerraformType, resourceName, tc.Mode, modeKey, createOverrides, nil)
			updateHCL := generateHCLWithExcludes(t, rs, tc.TerraformType, resourceName, tc.Mode, modeKey, updateOverrides, nil)

			createConfig := mock.ProviderConfig(ms.URL(), tc.Mode) + createHCL
			updateConfig := mock.ProviderConfig(ms.URL(), tc.Mode) + updateHCL

			resource.UnitTest(t, resource.TestCase{
				ProtoV6ProviderFactories: mock.ProtoV6ProviderFactories(),
				Steps: []resource.TestStep{
					{
						PreConfig: func() { mock.WriteTFConfig(t, ms.URL(), createConfig) },
						Config:    createConfig,
						Check: func(s *terraform.State) error {
							ms.Reset()
							return nil
						},
					},
					{
						PreConfig: func() { mock.WriteTFConfig(t, ms.URL(), updateConfig) },
						Config:    updateConfig,
						Check: func(s *terraform.State) error {
							patches := ms.GetRequestsByMethodAndPath("PATCH", tc.APIPath)
							if len(patches) == 0 {
								return fmt.Errorf("no PATCH request for %s after ref field change", tc.APIPath)
							}
							body := patches[len(patches)-1].Body

							mock.AssertFieldEquals(t, body, basePath+"."+applicablePairs[0][0], "NewRefValue")
							mock.AssertFieldEquals(t, body, basePath+"."+applicablePairs[0][1], "new_ref_type")

							mock.AssertOnlyFields(t, body, basePath, []string{applicablePairs[0][0], applicablePairs[0][1]})
							return nil
						},
					},
				},
			})
		})
	}
}

func TestGeneric_PatchSingleStringField(t *testing.T) {
	t.Parallel()
	for _, tc := range allResourceTests {
		t.Run(tc.TerraformType, func(t *testing.T) {
			t.Parallel()
			if tc.SkipCreate {
				t.Skipf("%s is update-only, skipping", tc.TerraformType)
			}

			rs := inspectSchema(tc.Factory)
			modeKey := tc.modeFieldsKey()
			autoAssigned := detectAutoAssignedPairs(rs)

			refBases := make(map[string]bool)
			for _, pair := range detectRefPairs(rs) {
				refBases[pair[0]] = true
			}

			var target string
			for _, fi := range rs.Attributes {
				if fi.Type != "string" || fi.Name == "name" {
					continue
				}
				if strings.HasSuffix(fi.Name, "_ref_type_") {
					continue
				}
				if refBases[fi.Name] {
					continue
				}
				if !fieldAppliesToMode(t, modeKey, fi.Name, tc.Mode) {
					continue
				}
				target = fi.Name
				break
			}
			if target == "" {
				t.Skipf("%s has no patchable string field, skipping", tc.TerraformType)
			}

			ms := mock.NewMockServer(tc.Mode)
			defer ms.Close()
			if err := ms.LoadResponsesFromDir(mock.ResponsesDir(tc.Mode)); err != nil {
				t.Fatalf("failed to load responses: %v", err)
			}

			resourceName := "pss_" + tc.ResourceName
			basePath := tc.WrapperKey + "." + resourceName

			createOverrides := mergeOverrides(tc.Overrides, map[string]string{target: `"initial_value"`})
			updateOverrides := mergeOverrides(tc.Overrides, map[string]string{target: `"updated_value"`})

			createHCL := generateHCLWithExcludes(t, rs, tc.TerraformType, resourceName, tc.Mode, modeKey, createOverrides, nil)
			updateHCL := generateHCLWithExcludes(t, rs, tc.TerraformType, resourceName, tc.Mode, modeKey, updateOverrides, nil)

			createConfig := mock.ProviderConfig(ms.URL(), tc.Mode) + createHCL
			updateConfig := mock.ProviderConfig(ms.URL(), tc.Mode) + updateHCL

			resource.UnitTest(t, resource.TestCase{
				ProtoV6ProviderFactories: mock.ProtoV6ProviderFactories(),
				Steps: []resource.TestStep{
					{
						PreConfig: func() { mock.WriteTFConfig(t, ms.URL(), createConfig) },
						Config:    createConfig,
						Check: func(s *terraform.State) error {
							ms.Reset()
							return nil
						},
					},
					{
						PreConfig: func() { mock.WriteTFConfig(t, ms.URL(), updateConfig) },
						Config:    updateConfig,
						Check: func(s *terraform.State) error {
							patches := ms.GetRequestsByMethodAndPath("PATCH", tc.APIPath)
							if len(patches) == 0 {
								return fmt.Errorf("no PATCH for %s after string field %s change", tc.APIPath, target)
							}
							body := patches[len(patches)-1].Body
							mock.AssertFieldEquals(t, body, basePath+"."+target, "updated_value")
							allowedFields := []string{target}
							for flag, value := range autoAssigned {
								if value == target {
									mock.AssertFieldEquals(t, body, basePath+"."+flag, false)
									allowedFields = append(allowedFields, flag)
									break
								}
							}
							mock.AssertOnlyFields(t, body, basePath, allowedFields)
							return nil
						},
					},
				},
			})
		})
	}
}

func TestGeneric_EdgeCaseZeroValues(t *testing.T) {
	t.Parallel()
	for _, tc := range allResourceTests {
		t.Run(tc.TerraformType, func(t *testing.T) {
			t.Parallel()
			if tc.SkipCreate {
				t.Skipf("%s is update-only, skipping", tc.TerraformType)
			}

			rs := inspectSchema(tc.Factory)
			modeKey := tc.modeFieldsKey()

			var intField, boolField string
			autoAssigned := detectAutoAssignedPairs(rs)
			autoValues := make(map[string]bool)
			for _, v := range autoAssigned {
				autoValues[v] = true
			}

			for _, fi := range rs.Attributes {
				if fi.Name == "name" || fi.Name == "index" {
					continue
				}
				if !fieldAppliesToMode(t, modeKey, fi.Name, tc.Mode) {
					continue
				}
				if fi.Type == "int64" && intField == "" && !autoValues[fi.Name] {
					intField = fi.Name
				}
				if fi.Type == "bool" && boolField == "" && !strings.HasSuffix(fi.Name, "_auto_assigned_") && fi.Name != "enable" {
					boolField = fi.Name
				}
			}

			if intField == "" && boolField == "" {
				t.Skipf("%s has no testable zero-value fields, skipping", tc.TerraformType)
			}

			ms := mock.NewMockServer(tc.Mode)
			defer ms.Close()
			if err := ms.LoadResponsesFromDir(mock.ResponsesDir(tc.Mode)); err != nil {
				t.Fatalf("failed to load responses: %v", err)
			}

			resourceName := "zer_" + tc.ResourceName

			overrides := mergeOverrides(tc.Overrides, nil)
			if intField != "" {
				overrides[intField] = "0"
			}
			if boolField != "" {
				overrides[boolField] = "false"
			}

			hcl := generateHCLWithExcludes(t, rs, tc.TerraformType, resourceName, tc.Mode, modeKey, overrides, nil)
			config := mock.ProviderConfig(ms.URL(), tc.Mode) + hcl

			resource.UnitTest(t, resource.TestCase{
				ProtoV6ProviderFactories: mock.ProtoV6ProviderFactories(),
				Steps: []resource.TestStep{
					{
						PreConfig: func() { mock.WriteTFConfig(t, ms.URL(), config) },
						Config:    config,
						Check: func(s *terraform.State) error {
							puts := ms.GetRequestsByMethodAndPath("PUT", tc.APIPath)
							if len(puts) == 0 {
								return fmt.Errorf("no PUT request captured for %s", tc.APIPath)
							}
							body := puts[len(puts)-1].Body
							basePath := tc.WrapperKey + "." + resourceName

							if intField != "" {
								mock.AssertFieldEquals(t, body, basePath+"."+intField, 0)
							}
							if boolField != "" {
								mock.AssertFieldEquals(t, body, basePath+"."+boolField, false)
							}
							return nil
						},
					},
				},
			})
		})
	}
}

func TestGeneric_EmptyStringInPut(t *testing.T) {
	t.Parallel()
	for _, tc := range allResourceTests {
		t.Run(tc.TerraformType, func(t *testing.T) {
			t.Parallel()
			if tc.SkipCreate {
				t.Skipf("%s is update-only, skipping", tc.TerraformType)
			}

			rs := inspectSchema(tc.Factory)
			modeKey := tc.modeFieldsKey()

			refBases := make(map[string]bool)
			for _, pair := range detectRefPairs(rs) {
				refBases[pair[0]] = true
			}

			var target string
			for _, fi := range rs.Attributes {
				if fi.Type != "string" || fi.Name == "name" {
					continue
				}
				if strings.HasSuffix(fi.Name, "_ref_type_") {
					continue
				}
				if refBases[fi.Name] {
					continue
				}
				if !fieldAppliesToMode(t, modeKey, fi.Name, tc.Mode) {
					continue
				}
				target = fi.Name
				break
			}
			if target == "" {
				t.Skipf("%s has no non-name string field, skipping", tc.TerraformType)
			}

			ms := mock.NewMockServer(tc.Mode)
			defer ms.Close()
			if err := ms.LoadResponsesFromDir(mock.ResponsesDir(tc.Mode)); err != nil {
				t.Fatalf("failed to load responses: %v", err)
			}

			resourceName := "emp_" + tc.ResourceName
			overrides := mergeOverrides(tc.Overrides, map[string]string{target: `""`})
			hcl := generateHCLWithExcludes(t, rs, tc.TerraformType, resourceName, tc.Mode, modeKey, overrides, nil)
			config := mock.ProviderConfig(ms.URL(), tc.Mode) + hcl

			resource.UnitTest(t, resource.TestCase{
				ProtoV6ProviderFactories: mock.ProtoV6ProviderFactories(),
				Steps: []resource.TestStep{
					{
						PreConfig: func() { mock.WriteTFConfig(t, ms.URL(), config) },
						Config:    config,
						Check: func(s *terraform.State) error {
							puts := ms.GetRequestsByMethodAndPath("PUT", tc.APIPath)
							if len(puts) == 0 {
								return fmt.Errorf("no PUT request captured for %s", tc.APIPath)
							}
							body := puts[len(puts)-1].Body
							basePath := tc.WrapperKey + "." + resourceName

							mock.AssertFieldEquals(t, body, basePath+"."+target, "")
							return nil
						},
					},
				},
			})
		})
	}
}

func TestGeneric_Import(t *testing.T) {
	t.Parallel()
	for _, tc := range allResourceTests {
		t.Run(tc.TerraformType, func(t *testing.T) {
			t.Parallel()
			if tc.SkipCreate {
				t.Skipf("%s is update-only, skipping import", tc.TerraformType)
			}

			ms := mock.NewMockServer(tc.Mode)
			defer ms.Close()
			ms.SetTestLogger(t)
			if err := ms.LoadResponsesFromDir(mock.ResponsesDir(tc.Mode)); err != nil {
				t.Fatalf("failed to load responses: %v", err)
			}

			rs := inspectSchema(tc.Factory)
			modeKey := tc.modeFieldsKey()
			resourceName := "imp_" + tc.ResourceName

			hcl := generateCoverageHCL(t, rs, tc.TerraformType, resourceName, tc.Mode, modeKey, tc.Overrides)
			config := mock.ProviderConfig(ms.URL(), tc.Mode) + hcl

			resource.UnitTest(t, resource.TestCase{
				ProtoV6ProviderFactories: mock.ProtoV6ProviderFactories(),
				Steps: []resource.TestStep{
					{
						PreConfig: func() { mock.WriteTFConfig(t, ms.URL(), config) },
						Config:    config,
					},
					{
						PreConfig:                            func() { mock.WriteTFConfig(t, ms.URL(), config) },
						ResourceName:                         tc.TerraformType + ".test",
						ImportState:                          true,
						ImportStateId:                        resourceName,
						ImportStateVerify:                    true,
						ImportStateVerifyIdentifierAttribute: "name",
					},
				},
			})
		})
	}
}

func TestGeneric_NestedBlockOperations(t *testing.T) {
	t.Parallel()
	for _, tc := range allResourceTests {
		t.Run(tc.TerraformType, func(t *testing.T) {
			t.Parallel()
			if tc.SkipCreate {
				t.Skipf("%s is update-only, skipping", tc.TerraformType)
			}

			rs := inspectSchema(tc.Factory)
			modeKey := tc.modeFieldsKey()

			type modifiableBlock struct {
				block        blockInfo
				modField     string
				modFieldType string
			}
			var blocks []modifiableBlock
			for _, block := range rs.Blocks {
				if block.Name == "object_properties" {
					continue
				}
				if !fieldAppliesToMode(t, modeKey, block.Name, tc.Mode) {
					continue
				}
				hasIndex := false
				for _, fi := range block.Fields {
					if fi.Name == "index" {
						hasIndex = true
						break
					}
				}
				if !hasIndex {
					continue
				}

				refPairedFields := make(map[string]bool)
				for _, fi := range block.Fields {
					if strings.HasSuffix(fi.Name, "_ref_type_") {
						refPairedFields[strings.TrimSuffix(fi.Name, "_ref_type_")] = true
					}
				}

				for _, fi := range block.Fields {
					if fi.Name == "index" {
						continue
					}
					if strings.HasSuffix(fi.Name, "_ref_type_") {
						continue
					}
					if refPairedFields[fi.Name] {
						continue
					}
					nestedKey := block.Name + "." + fi.Name
					if !fieldAppliesToMode(t, modeKey, nestedKey, tc.Mode) {
						continue
					}
					if _, ok := tc.Overrides[nestedKey]; ok {
						continue
					}
					blocks = append(blocks, modifiableBlock{
						block:        block,
						modField:     fi.Name,
						modFieldType: fi.Type,
					})
					break
				}
			}
			if len(blocks) == 0 {
				t.Skipf("%s has no indexed nested blocks with modifiable fields, skipping", tc.TerraformType)
			}

			modifiedOverrides := make(map[string]string)
			for k, v := range tc.Overrides {
				modifiedOverrides[k] = v
			}
			mb := blocks[0]
			{
				nestedKey := mb.block.Name + "." + mb.modField
				switch mb.modFieldType {
				case "string":
					modifiedOverrides[nestedKey] = `"modified"`
				case "bool":
					modifiedOverrides[nestedKey] = "false"
				case "int64":
					modifiedOverrides[nestedKey] = "43"
				case "number":
					modifiedOverrides[nestedKey] = "2.5"
				default:
					modifiedOverrides[nestedKey] = `"modified"`
				}
			}

			ms := mock.NewMockServer(tc.Mode)
			defer ms.Close()
			ms.SetTestLogger(t)
			if err := ms.LoadResponsesFromDir(mock.ResponsesDir(tc.Mode)); err != nil {
				t.Fatalf("failed to load responses: %v", err)
			}

			resourceName := "blk_" + tc.ResourceName
			providerCfg := mock.ProviderConfig(ms.URL(), tc.Mode)

			config1 := providerCfg + generateHCLWithBlockCount(t, rs, tc.TerraformType, resourceName, tc.Mode, modeKey, tc.Overrides, 1)

			config2 := providerCfg + generateHCLWithBlockCount(t, rs, tc.TerraformType, resourceName, tc.Mode, modeKey, tc.Overrides, 2)

			config3 := providerCfg + generateHCLWithBlockCount(t, rs, tc.TerraformType, resourceName, tc.Mode, modeKey, modifiedOverrides, 2)

			config4 := providerCfg + generateHCLWithBlockCount(t, rs, tc.TerraformType, resourceName, tc.Mode, modeKey, modifiedOverrides, 1)

			blockNames := make([]string, len(blocks))
			for i, mb := range blocks {
				blockNames[i] = fmt.Sprintf("%s (modify: %s)", mb.block.Name, mb.modField)
			}
			t.Logf("Testing %d indexed blocks: %v", len(blocks), blockNames)

			resource.UnitTest(t, resource.TestCase{
				ProtoV6ProviderFactories: mock.ProtoV6ProviderFactories(),
				Steps: []resource.TestStep{

					{
						PreConfig: func() { mock.WriteTFConfig(t, ms.URL(), config1) },
						Config:    config1,
						Check: func(s *terraform.State) error {
							puts := ms.GetRequestsByMethodAndPath("PUT", tc.APIPath)
							if len(puts) == 0 {
								return fmt.Errorf("step 1: no PUT for %s", tc.APIPath)
							}
							return nil
						},
					},

					{
						PreConfig: func() { ms.Reset(); mock.WriteTFConfig(t, ms.URL(), config2) },
						Config:    config2,
						Check: func(s *terraform.State) error {
							patches := ms.GetRequestsByMethodAndPath("PATCH", tc.APIPath)
							if len(patches) == 0 {
								return fmt.Errorf("step 2: no PATCH for %s", tc.APIPath)
							}
							body := patches[len(patches)-1].Body
							res, err := extractResourceFromBody(body, tc.WrapperKey, resourceName)
							if err != nil {
								return fmt.Errorf("step 2: %w", err)
							}
							for _, mb := range blocks {
								arr, ok := res[mb.block.Name].([]interface{})
								if !ok {
									return fmt.Errorf("step 2: block %q not found or not array in PATCH", mb.block.Name)
								}

								if len(arr) != 1 {
									return fmt.Errorf("step 2: block %q expected 1 new item in PATCH, got %d", mb.block.Name, len(arr))
								}
								item, ok := arr[0].(map[string]interface{})
								if !ok {
									return fmt.Errorf("step 2: block %q[0] not a map", mb.block.Name)
								}
								if item["index"] != float64(2) {
									return fmt.Errorf("step 2: block %q new item index = %v, want 2", mb.block.Name, item["index"])
								}

								if len(item) < 2 {
									return fmt.Errorf("step 2: block %q new item should have all fields (CreateNew), got only %d", mb.block.Name, len(item))
								}
							}
							return nil
						},
					},

					{
						PreConfig: func() { ms.Reset(); mock.WriteTFConfig(t, ms.URL(), config3) },
						Config:    config3,
						Check: func(s *terraform.State) error {
							patches := ms.GetRequestsByMethodAndPath("PATCH", tc.APIPath)
							if len(patches) == 0 {
								return fmt.Errorf("step 3: no PATCH for %s", tc.APIPath)
							}
							body := patches[len(patches)-1].Body
							res, err := extractResourceFromBody(body, tc.WrapperKey, resourceName)
							if err != nil {
								return fmt.Errorf("step 3: %w", err)
							}

							mb := blocks[0]
							arr, ok := res[mb.block.Name].([]interface{})
							if !ok {
								return fmt.Errorf("step 3: block %q not found or not array in PATCH", mb.block.Name)
							}
							for i, rawItem := range arr {
								item, ok := rawItem.(map[string]interface{})
								if !ok {
									return fmt.Errorf("step 3: block %q[%d] not a map", mb.block.Name, i)
								}
								if _, hasIndex := item["index"]; !hasIndex {
									return fmt.Errorf("step 3: block %q[%d] missing index", mb.block.Name, i)
								}
								if _, hasModField := item[mb.modField]; !hasModField {
									return fmt.Errorf("step 3: block %q[%d] missing modified field %q", mb.block.Name, i, mb.modField)
								}

								if len(item) > 3 {
									t.Logf("step 3 note: block %q[%d] has %d fields (expected ~2: index + %s), fields: %v",
										mb.block.Name, i, len(item), mb.modField, fieldKeys(item))
								}
							}
							return nil
						},
					},

					{
						PreConfig: func() { ms.Reset(); mock.WriteTFConfig(t, ms.URL(), config4) },
						Config:    config4,
						Check: func(s *terraform.State) error {
							patches := ms.GetRequestsByMethodAndPath("PATCH", tc.APIPath)
							if len(patches) == 0 {
								return fmt.Errorf("step 4: no PATCH for %s", tc.APIPath)
							}
							body := patches[len(patches)-1].Body
							res, err := extractResourceFromBody(body, tc.WrapperKey, resourceName)
							if err != nil {
								return fmt.Errorf("step 4: %w", err)
							}
							for _, mb := range blocks {
								arr, ok := res[mb.block.Name].([]interface{})
								if !ok {
									return fmt.Errorf("step 4: block %q not found or not array in PATCH", mb.block.Name)
								}

								if len(arr) != 1 {
									return fmt.Errorf("step 4: block %q expected 1 deleted item in PATCH, got %d", mb.block.Name, len(arr))
								}
								item, ok := arr[0].(map[string]interface{})
								if !ok {
									return fmt.Errorf("step 4: block %q[0] not a map", mb.block.Name)
								}
								if item["index"] != float64(2) {
									return fmt.Errorf("step 4: block %q deleted item index = %v, want 2", mb.block.Name, item["index"])
								}

								if len(item) != 1 {
									return fmt.Errorf("step 4: block %q deleted item should have only index (CreateDeleted), got %d fields: %v",
										mb.block.Name, len(item), fieldKeys(item))
								}
							}
							return nil
						},
					},
				},
			})
		})
	}
}

func extractResourceFromBody(body map[string]interface{}, wrapperKey, resourceName string) (map[string]interface{}, error) {
	wrapper, ok := body[wrapperKey].(map[string]interface{})
	if !ok {
		return nil, fmt.Errorf("wrapper %q not found", wrapperKey)
	}
	res, ok := wrapper[resourceName].(map[string]interface{})
	if !ok {
		return nil, fmt.Errorf("resource %q not found", resourceName)
	}
	return res, nil
}

func fieldKeys(m map[string]interface{}) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	return keys
}

func TestGeneric_ModeFieldExclusion(t *testing.T) {
	t.Parallel()
	for _, tc := range allResourceTests {
		t.Run(tc.TerraformType, func(t *testing.T) {
			t.Parallel()
			if tc.SkipCreate {
				t.Skipf("%s is update-only, skipping", tc.TerraformType)
			}

			modeKey := tc.modeFieldsKey()
			rs := inspectSchema(tc.Factory)

			excluded := collectExcludedModeFields(t, rs, modeKey, tc.Mode)
			if len(excluded) > 0 {
				t.Run(tc.Mode, func(t *testing.T) {
					verifyModeExclusion(t, tc, rs, tc.Mode, "mfe_"+tc.ResourceName, excluded)
				})
			}

			altMode := "campus"
			if tc.Mode == "campus" {
				altMode = "datacenter"
			}

			altExcluded := collectExcludedModeFields(t, rs, modeKey, altMode)
			if len(altExcluded) == 0 {
				if len(excluded) == 0 {
					t.Skipf("%s has no mode-specific fields, skipping", tc.TerraformType)
				}
				return
			}

			hasApplicableFields := false
			for _, fi := range rs.Attributes {
				if fieldAppliesToMode(t, modeKey, fi.Name, altMode) {
					hasApplicableFields = true
					break
				}
			}
			if !hasApplicableFields {
				return
			}

			pathSuffix := strings.TrimPrefix(tc.APIPath, "/api/")
			filename := pathSuffix + ".json"
			if tc.APIPath == "/api/acls" {
				if tc.TerraformType == "verity_acl_v4" {
					filename = "acls_ipv4.json"
				} else {
					filename = "acls_ipv6.json"
				}
			}
			if _, err := mock.LoadResponse(altMode, filename); err != nil {
				t.Logf("No %s response for %s, skipping alternate mode test", altMode, tc.TerraformType)
				return
			}

			t.Run(altMode, func(t *testing.T) {
				altTC := tc
				altTC.Mode = altMode
				verifyModeExclusion(t, altTC, rs, altMode, "alt_"+tc.ResourceName, altExcluded)
			})
		})
	}
}

func verifyModeExclusion(t *testing.T, tc ResourceCoverageEntry, rs resourceSchemaInfo, mode, resourceName string, excluded []string) {
	t.Helper()

	ms := mock.NewMockServer(mode)
	defer ms.Close()
	if err := ms.LoadResponsesFromDir(mock.ResponsesDir(mode)); err != nil {
		t.Fatalf("failed to load responses: %v", err)
	}

	modeKey := tc.modeFieldsKey()
	hcl := generateCoverageHCL(t, rs, tc.TerraformType, resourceName, mode, modeKey, tc.Overrides)
	config := mock.ProviderConfig(ms.URL(), mode) + hcl

	t.Logf("Mode: %s, excluded: %v", mode, excluded)

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: mock.ProtoV6ProviderFactories(),
		Steps: []resource.TestStep{
			{
				PreConfig: func() { mock.WriteTFConfig(t, ms.URL(), config) },
				Config:    config,
				Check: func(s *terraform.State) error {
					puts := ms.GetRequestsByMethodAndPath("PUT", tc.APIPath)
					if len(puts) == 0 {
						return fmt.Errorf("no PUT for %s", tc.APIPath)
					}
					body := puts[len(puts)-1].Body

					wrapper, ok := body[tc.WrapperKey].(map[string]interface{})
					if !ok {
						return fmt.Errorf("wrapper %q not found", tc.WrapperKey)
					}
					res, ok := wrapper[resourceName].(map[string]interface{})
					if !ok {
						return fmt.Errorf("resource %q not found", resourceName)
					}

					for _, field := range excluded {
						if strings.Contains(field, ".") {
							parts := strings.SplitN(field, ".", 2)
							blockName, fieldName := parts[0], parts[1]
							if arr, ok := res[blockName].([]interface{}); ok {
								for i, item := range arr {
									if m, ok := item.(map[string]interface{}); ok {
										if _, exists := m[fieldName]; exists {
											t.Errorf("excluded field %s present in %s[%d]", field, blockName, i)
										}
									}
								}
							} else if obj, ok := res[blockName].(map[string]interface{}); ok {
								if _, exists := obj[fieldName]; exists {
									t.Errorf("excluded field %s present in %s object", field, blockName)
								}
							}
						} else {
							if _, exists := res[field]; exists {
								t.Errorf("excluded field %q present in PUT body (%s mode)", field, mode)
							}
						}
					}
					return nil
				},
			},
		},
	})
}

func TestObjectNamesWithoutInnerField(t *testing.T) {
	for _, tc := range []struct{ mode, resourceType, path, wrapper, name, query string }{
		{"datacenter", "verity_gateway", "/api/gateways", "gateway", "111111", ""},
		{"campus", "verity_acl_v4", "/api/acls", "ipv4_filter", "Gateway / Łódź \"edge\"", "?ip_version=4"},
		{"datacenter", "verity_acl_v6", "/api/acls", "ipv6_filter", "Gateway / London", "?ip_version=6"},
	} {
		t.Run(tc.mode+"/"+tc.resourceType, func(t *testing.T) {
			ms := mock.NewMockServer(tc.mode)
			defer ms.Close()
			config := func(enable bool) string {
				return mock.ProviderConfig(ms.URL(), tc.mode) + fmt.Sprintf(`
resource %q "test" {
 name = %q
 enable = %t
}
`, tc.resourceType, tc.name, enable)
			}
			create, update := config(true), config(false)
			address := tc.resourceType + ".test"
			check := func(_ *terraform.State) error {
				resp, err := http.Get(ms.URL() + tc.path + tc.query)
				if err != nil {
					return err
				}
				defer resp.Body.Close()
				var decoded map[string]map[string]map[string]interface{}
				if err := json.NewDecoder(resp.Body).Decode(&decoded); err != nil {
					return err
				}
				object, exists := decoded[tc.wrapper][tc.name]
				if !exists {
					return fmt.Errorf("missing API key %q", tc.name)
				}
				if _, present := object["name"]; present {
					return fmt.Errorf("GET returned an inner name")
				}
				puts := ms.GetRequestsByMethodAndPath(http.MethodPut, tc.path)
				if len(puts) != 1 {
					return fmt.Errorf("got %d PUTs, expected one create", len(puts))
				}
				body := puts[0].Body
				for _, raw := range body {
					collection, ok := raw.(map[string]interface{})
					if !ok {
						continue
					}
					if submitted, ok := collection[tc.name].(map[string]interface{}); ok {
						if _, present := submitted["name"]; present {
							return fmt.Errorf("PUT body carries name; it must only be the collection key")
						}
						return nil
					}
				}
				return fmt.Errorf("PUT did not use the original name %q as its collection key", tc.name)
			}
			resource.UnitTest(t, resource.TestCase{ProtoV6ProviderFactories: mock.ProtoV6ProviderFactories(), Steps: []resource.TestStep{
				{PreConfig: func() { mock.WriteTFConfig(t, ms.URL(), create) }, Config: create, Check: resource.ComposeAggregateTestCheckFunc(resource.TestCheckResourceAttr(address, "name", tc.name), check)},
				{Config: create, PlanOnly: true},
				{ResourceName: address, ImportState: true, ImportStateId: tc.name, ImportStateVerify: true, ImportStateVerifyIdentifierAttribute: "name"},
				{PreConfig: func() { mock.WriteTFConfig(t, ms.URL(), update) }, Config: update, Check: resource.ComposeAggregateTestCheckFunc(resource.TestCheckResourceAttr(address, "name", tc.name), resource.TestCheckResourceAttr(address, "enable", "false"), check)},
				{Config: update, PlanOnly: true},
			}})
		})
	}
}

func TestCampusServiceMTUCanBeSetAndCleared(t *testing.T) {
	ms := mock.NewMockServer("campus")
	defer ms.Close()
	config := func(mtu string) string {
		return mock.ProviderConfig(ms.URL(), "campus") + fmt.Sprintf(`
resource "verity_service" "test" {
  name = "campus-mtu-test"
  mtu = %s
}
`, mtu)
	}
	create, clear := config("1500"), config("null")
	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: mock.ProtoV6ProviderFactories(),
		Steps: []resource.TestStep{
			{
				PreConfig: func() { mock.WriteTFConfig(t, ms.URL(), create) },
				Config:    create,
				Check:     resource.TestCheckResourceAttr("verity_service.test", "mtu", "1500"),
			},
			{
				PreConfig: func() { mock.WriteTFConfig(t, ms.URL(), clear) },
				Config:    clear,
				Check:     resource.TestCheckNoResourceAttr("verity_service.test", "mtu"),
			},
		},
	})
	puts := ms.GetRequestsByMethodAndPath("PUT", "/api/services")
	if len(puts) != 1 {
		t.Fatalf("got %d PUT requests, want one", len(puts))
	}
	mock.AssertFieldEquals(t, puts[0].Body, "service.campus-mtu-test.mtu", 1500)
	patches := ms.GetRequestsByMethodAndPath("PATCH", "/api/services")
	if len(patches) != 1 {
		t.Fatalf("got %d PATCH requests, want one", len(patches))
	}
	mock.AssertFieldNull(t, patches[0].Body, "service.campus-mtu-test.mtu")
}
