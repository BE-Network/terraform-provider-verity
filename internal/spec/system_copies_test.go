package spec_test

import (
	"sort"
	"strings"
	"testing"

	"terraform-provider-verity/internal/registry"
	"terraform-provider-verity/internal/spec"
)

func TestSystemCopiesPolicyIsOnTheSixCopiedTypesOnly(t *testing.T) {
	all, err := registry.Load()
	if err != nil {
		t.Fatal(err)
	}
	var withPolicy []string
	for _, resource := range all {
		if resource.SystemCopies == spec.SystemCopiesIndentured {
			withPolicy = append(withPolicy, resource.TerraformType)
		}
	}
	sort.Strings(withPolicy)
	want := "verity_bundle, verity_device_settings, verity_device_voice_settings, verity_eth_port_profile, verity_eth_port_settings, verity_voice_port_profile"
	if got := strings.Join(withPolicy, ", "); got != want {
		t.Fatalf("system_copies indentured on %s, want %s", got, want)
	}
}

func TestSystemCopiesValidation(t *testing.T) {
	bundle, err := registry.Lookup("verity_bundle")
	if err != nil {
		t.Fatal(err)
	}
	if err := bundle.Validate(); err != nil {
		t.Fatalf("indentured on verity_bundle must be valid: %v", err)
	}
	unknown := bundle
	unknown.SystemCopies = "cloned"
	if err := unknown.Validate(); err == nil || !strings.Contains(err.Error(), "unknown system_copies") {
		t.Fatalf("an unknown system_copies must be rejected, got %v", err)
	}
}

func TestIsSystemCopyName(t *testing.T) {
	for name, want := range map[string]bool{
		"~10G_5 port_indentured_10GRack-1-76_98306_0":                                   true,
		"~(Default)_indentured_10GRack-1-68":                                            true,
		"~Default For Old Spanning Tree_indentured_WallStreet Ste-101_67010_23":         true,
		"~Data-181_indentured_~10G_5 port_indentured_10GRack-1-81-7691_40420_0_76432_6": true,
		"Asterisk1_indentured_4P_Wall_Mount_66189_2":                                    false,
		"Default_indentured_24 Willie Mays Way_55460_14":                                false,
		"customer_indentured_backup":                                                    false,
		"10G_5 port":                                                                    false,
		"":                                                                              false,
		"a~b":                                                                           false,
	} {
		if got := spec.IsSystemCopyName(name); got != want {
			t.Errorf("IsSystemCopyName(%q) = %t, want %t", name, got, want)
		}
	}
}

func TestIndenturedOriginal(t *testing.T) {
	for _, tc := range []struct {
		copyName, owner, original string
		ok                        bool
	}{
		{"~10G_5 port_indentured_10GRack-1-76_98306_0", "10GRack-1-76", "10G_5 port", true},
		{"~10G_5 Port + 2 VOIP_indentured_10GRack-1-82_5136_5", "10GRack-1-82", "10G_5 Port + 2 VOIP", true},
		{"~(Default)_indentured_10GRack-1-71", "10GRack-1-71", "(Default)", true},
		{"10G_5 port_indentured_10GRack-1-76_98306_0", "10GRack-1-76", "10G_5 port", true},
		{"~10G_5 port_indentured_10GRack-1-76_98306_0", "10GRack-1-7", "", false},
		{"~10G_5 port_indentured_10GRack-1-76_98306_0", "10GRack-1-77", "", false},
		{"~10G_5 port_indentured_10GRack-1-76_extra", "10GRack-1-76", "", false},
		{"~_indentured_10GRack-1-76", "10GRack-1-76", "", false},
	} {
		original, ok := spec.IndenturedOriginal(tc.copyName, tc.owner)
		if original != tc.original || ok != tc.ok {
			t.Errorf("IndenturedOriginal(%q, %q) = %q, %t; want %q, %t", tc.copyName, tc.owner, original, ok, tc.original, tc.ok)
		}
	}
}
