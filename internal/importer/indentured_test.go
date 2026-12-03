package importer

import (
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
	"testing"
)

const (
	campusCopy     = "~10G_5 port_indentured_10GRack-1-76_98306_0"
	nestedDevice   = "~Default For Old Spanning Tree_indentured_10GRack-1-76_98306_0"
	nestedVoice    = "~(Default)_indentured_10GRack-1-76_98306_0"
	nestedProfile  = "~Data-181_indentured_~10G_5 port_indentured_10GRack-1-76_98306_0_76432_6"
	nestedSettings = "~(Default)_indentured_Data-181"
	nestedVoicePP  = "Asterisk1_indentured_4P_Wall_Mount_66189_2"
)

func object(fields map[string]interface{}) map[string]interface{} { return fields }

func campusInventory() inventory {
	return inventory{
		"verity_bundle": {
			"10G_5 port": object(map[string]interface{}{"device_settings": "Default For Old Spanning Tree"}),
			campusCopy: object(map[string]interface{}{
				"device_settings":                 nestedDevice,
				"device_settings_ref_type_":       "eth_device_profiles",
				"device_voice_settings":           nestedVoice,
				"device_voice_settings_ref_type_": "device_voice_settings",
				"eth_port_paths": []interface{}{
					map[string]interface{}{
						"eth_port_num_eth_port_profile":            nestedProfile,
						"eth_port_num_eth_port_profile_ref_type_":  "eth_port_profile_",
						"eth_port_num_eth_port_settings":           nestedSettings,
						"eth_port_num_eth_port_settings_ref_type_": "eth_port_settings",
					},
					map[string]interface{}{
						"eth_port_num_eth_port_profile":           "Shared",
						"eth_port_num_eth_port_profile_ref_type_": "eth_port_profile_",
					},
					map[string]interface{}{
						"eth_port_num_eth_port_profile":           "~Lag_indentured_Port_1_2",
						"eth_port_num_eth_port_profile_ref_type_": "lag",
					},
				},
				"voice_port_profile_paths": []interface{}{
					map[string]interface{}{
						"voice_port_num_voice_port_profiles":           nestedVoicePP,
						"voice_port_num_voice_port_profiles_ref_type_": "voice_port_profiles",
					},
				},
			}),
			"customer_indentured_backup":  object(map[string]interface{}{}),
			"~Orphan_indentured_Gone_1_2": object(map[string]interface{}{}),
		},
		"verity_device_settings":       {"Default For Old Spanning Tree": object(nil), nestedDevice: object(nil)},
		"verity_device_voice_settings": {"(Default)": object(nil), nestedVoice: object(nil)},
		"verity_eth_port_profile":      {"Data-181": object(nil), nestedProfile: object(nil), "Shared": object(nil), "~Lag_indentured_Port_1_2": object(nil)},
		"verity_eth_port_settings":     {"(Default)": object(nil), nestedSettings: object(nil)},
		"verity_voice_port_profile":    {"Asterisk1": object(nil), nestedVoicePP: object(nil)},
		"verity_switchpoint": {
			"10GRack-1-76": object(map[string]interface{}{"connected_bundle": campusCopy, "connected_bundle_ref_type_": "endpoint_bundle"}),
			"10GRack-1-90": object(map[string]interface{}{"connected_bundle": "10G_5 port", "connected_bundle_ref_type_": "endpoint_bundle"}),
		},
	}
}

func classify(t *testing.T, inv inventory, mapping map[string]string, adopt bool) (*indenturedPlan, error) {
	t.Helper()
	return classifyIndentured(inv, testCatalog(t), mapping, adopt)
}

func testCatalog(t *testing.T) *copyCatalog {
	t.Helper()
	catalog, err := loadCopyCatalog()
	if err != nil {
		t.Fatal(err)
	}
	return catalog
}

func skippedNames(plan *indenturedPlan) []string {
	var names []string
	for terraformType, set := range plan.skip {
		for name := range set {
			names = append(names, terraformType+" "+name)
		}
	}
	sort.Strings(names)
	return names
}

func TestClassifyLeavesOutEveryCopy(t *testing.T) {
	plan, err := classify(t, campusInventory(), nil, false)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{
		"verity_bundle " + campusCopy,
		"verity_bundle ~Orphan_indentured_Gone_1_2",
		"verity_device_settings " + nestedDevice,
		"verity_device_voice_settings " + nestedVoice,
		"verity_eth_port_profile " + nestedProfile,
		"verity_eth_port_profile ~Lag_indentured_Port_1_2",
		"verity_eth_port_settings " + nestedSettings,
	}
	if got := skippedNames(plan); !reflect.DeepEqual(got, want) {
		t.Fatalf("left out\n  %s\nwant\n  %s", strings.Join(got, "\n  "), strings.Join(want, "\n  "))
	}
	for _, kept := range []string{nestedVoicePP, "customer_indentured_backup", "Shared"} {
		for terraformType := range plan.skip {
			if plan.skipped(terraformType, kept) {
				t.Errorf("%s has no ~ and must be imported as an ordinary object", kept)
			}
		}
	}
	affected := plan.endpoints["10GRack-1-76"]
	if affected == nil || affected.original != "10G_5 port" || affected.fromMapping || affected.adopted {
		t.Fatalf("endpoint 10GRack-1-76 = %+v, want original 10G_5 port from the name", affected)
	}
	if _, unrelated := plan.endpoints["10GRack-1-90"]; unrelated {
		t.Fatal("an endpoint on the original bundle must not be changed")
	}
	report := plan.report()
	for _, line := range []string{
		`verity_bundle "~Orphan_indentured_Gone_1_2"`,
		`verity_bundle "` + campusCopy + `" (used by verity_switchpoint 10GRack-1-76)`,
		`verity_switchpoint "10GRack-1-76": copy "` + campusCopy + `", original bundle "10G_5 port" (from the copy name)`,
	} {
		if !strings.Contains(report, line) {
			t.Errorf("report misses %q:\n%s", line, report)
		}
	}
	for _, absent := range []string{"customer_indentured_backup", nestedVoicePP, "Shared"} {
		if strings.Contains(report, absent) {
			t.Errorf("an ordinary object must not be reported (%s):\n%s", absent, report)
		}
	}
}

func TestClassifyLeavesTypesWithoutThePolicyAlone(t *testing.T) {
	inv := campusInventory()
	inv["verity_tenant"] = map[string]map[string]interface{}{"~T_indentured_Owner_1_2": {}}
	plan, err := classify(t, inv, nil, false)
	if err != nil {
		t.Fatal(err)
	}
	if plan.skipped("verity_tenant", "~T_indentured_Owner_1_2") {
		t.Fatal("only types with system_copies can have copies")
	}
}

func TestClassifyGivesEveryEndpointOfACopyTheOriginal(t *testing.T) {
	inv := campusInventory()
	inv["verity_switchpoint"]["10GRack-1-91"] = map[string]interface{}{"connected_bundle": campusCopy}
	plan, err := classify(t, inv, nil, true)
	if err != nil {
		t.Fatal(err)
	}
	if affected := plan.endpoints["10GRack-1-91"]; affected == nil || !affected.adopted || !strings.Contains(affected.unresolvedWhy, "doesn't name this endpoint") {
		t.Fatalf("an endpoint on another endpoint's copy is affected and needs a mapping, got %+v", affected)
	}
	_, err = classify(t, inv, nil, false)
	if err == nil || !strings.Contains(err.Error(), `verity_switchpoint "10GRack-1-91" uses copy "`+campusCopy+`"`) {
		t.Fatalf("without a mapping the import stops, got %v", err)
	}
	plan, err = classify(t, inv, map[string]string{campusCopy: "10G_5 port"}, false)
	if err != nil {
		t.Fatal(err)
	}
	for _, endpoint := range []string{"10GRack-1-76", "10GRack-1-91"} {
		if affected := plan.endpoints[endpoint]; affected == nil || affected.original != "10G_5 port" || !affected.fromMapping {
			t.Fatalf("%s = %+v, want the mapped original", endpoint, affected)
		}
	}
}

func TestClassifyStopsWhenTheOriginalIsUnknown(t *testing.T) {
	for name, original := range map[string]string{
		"missing":       "",
		"itself a copy": "~10G_5 port_indentured_Rack_1_2",
	} {
		t.Run(name, func(t *testing.T) {
			inv := campusInventory()
			delete(inv["verity_bundle"], "10G_5 port")
			copyName := campusCopy
			if original != "" {
				copyName = "~" + original + "_indentured_10GRack-1-76_98306_0"
				inv["verity_bundle"][original] = map[string]interface{}{}
				inv["verity_bundle"][copyName] = inv["verity_bundle"][campusCopy]
				delete(inv["verity_bundle"], campusCopy)
				inv["verity_switchpoint"]["10GRack-1-76"]["connected_bundle"] = copyName
			}
			_, err := classify(t, inv, nil, false)
			if err == nil || !strings.Contains(err.Error(), "before writing any file") || !strings.Contains(err.Error(), `verity_switchpoint "10GRack-1-76" uses copy "`+copyName+`"`) || !strings.Contains(err.Error(), IndenturedMapFile) {
				t.Fatalf("want a stop naming the endpoint, its copy and the mapping file, got %v", err)
			}

			plan, err := classify(t, inv, nil, true)
			if err != nil {
				t.Fatal(err)
			}
			affected := plan.endpoints["10GRack-1-76"]
			if affected == nil || !affected.adopted || affected.original != "" {
				t.Fatalf("adopt option: endpoint = %+v, want adopted with the copy name", affected)
			}
			if !plan.skipped("verity_bundle", copyName) {
				t.Fatal("a copy stays out even when its original is unknown")
			}
			annotation := plan.annotations()["10GRack-1-76"]
			if len(annotation.Overrides) != 0 || len(annotation.IgnoreChanges) != 0 || !strings.Contains(strings.Join(annotation.Comments, " "), "can't re-create") {
				t.Fatalf("adopted endpoint annotation = %+v", annotation)
			}
			if !strings.Contains(plan.report(), "NOT restorable") {
				t.Fatalf("report must list the adopted endpoint as not restorable:\n%s", plan.report())
			}
		})
	}
}

func TestClassifyUsesAValidMapping(t *testing.T) {
	for _, target := range []string{"10G 5 port renamed", "Ordinary_indentured_Backup_1_2"} {
		inv := campusInventory()
		delete(inv["verity_bundle"], "10G_5 port")
		inv["verity_bundle"][target] = map[string]interface{}{}
		plan, err := classify(t, inv, map[string]string{campusCopy: target, "~Stale_indentured_X": target}, false)
		if err != nil {
			t.Fatal(err)
		}
		affected := plan.endpoints["10GRack-1-76"]
		if affected == nil || affected.original != target || !affected.fromMapping {
			t.Fatalf("endpoint = %+v, want the mapped original %q", affected, target)
		}
		if plan.skipped("verity_bundle", target) {
			t.Fatalf("%s is an ordinary bundle and stays imported", target)
		}
		annotation := plan.annotations()["10GRack-1-76"]
		if annotation.Overrides["connected_bundle"] != target || !reflect.DeepEqual(annotation.IgnoreChanges, []string{"connected_bundle", "connected_bundle_ref_type_"}) {
			t.Fatalf("annotation = %+v", annotation)
		}
		if !reflect.DeepEqual(plan.unusedMapping, []string{"~Stale_indentured_X"}) {
			t.Fatalf("unusedMapping = %v", plan.unusedMapping)
		}
	}
}

func TestClassifyRejectsAnInvalidMapping(t *testing.T) {
	for name, original := range map[string]string{
		"unknown bundle": "No such bundle",
		"an orphan copy": "~Orphan_indentured_Gone_1_2",
		"the copy":       campusCopy,
	} {
		t.Run(name, func(t *testing.T) {
			_, err := classify(t, campusInventory(), map[string]string{campusCopy: original}, true)
			if err == nil || !strings.Contains(err.Error(), IndenturedMapFile+` names "`+original+`"`) {
				t.Fatalf("want a stop for the mapping, got %v", err)
			}
		})
	}
}

func writtenReferences(t *testing.T, inv inventory, mapping map[string]string, adopt bool, terraformType string) []copyReference {
	t.Helper()
	plan, err := classify(t, inv, mapping, adopt)
	if err != nil {
		t.Fatal(err)
	}
	importer := &Importer{Mode: "campus"}
	config, err := importer.resourceConfig(terraformType)
	if err != nil {
		t.Fatal(err)
	}
	if terraformType == endpointType {
		config.Annotations = plan.annotations()
	}
	return plan.writtenCopyReferences(config, terraformType, plan.filter(terraformType, inv[terraformType]))
}

func TestWrittenReferencesFindAKeptObjectThatReferencesACopy(t *testing.T) {
	inv := campusInventory()
	inv["verity_lag"] = map[string]map[string]interface{}{"l": {"name": "l", "eth_port_profile": nestedProfile, "eth_port_profile_ref_type_": "eth_port_profile_"}}
	got := writtenReferences(t, inv, nil, false, "verity_lag")
	want := []copyReference{{sourceType: "verity_lag", sourceName: "l", field: "eth_port_profile", copyType: "verity_eth_port_profile", copyName: nestedProfile}}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("references = %+v, want %+v", got, want)
	}

	inv["verity_bundle"]["10G_5 port"]["eth_port_paths"] = []interface{}{map[string]interface{}{"eth_port_num_eth_port_profile": nestedProfile, "eth_port_num_eth_port_profile_ref_type_": "eth_port_profile_"}}
	got = writtenReferences(t, inv, nil, false, "verity_bundle")
	if len(got) != 1 || got[0].sourceName != "10G_5 port" || got[0].field != "eth_port_paths.eth_port_num_eth_port_profile" {
		t.Fatalf("a nested reference of the original bundle must be found with its path, got %+v", got)
	}
	if err := copyReferenceError(got); !strings.Contains(err.Error(), `verity_bundle "10G_5 port": eth_port_paths.eth_port_num_eth_port_profile = "`+nestedProfile+`" (verity_eth_port_profile)`) || !strings.Contains(err.Error(), "before writing any file") {
		t.Fatalf("error = %v", err)
	}
}

func TestWrittenReferencesMatchTypeAndName(t *testing.T) {
	inv := campusInventory()
	inv["verity_pair"] = map[string]map[string]interface{}{"p": {"name": "p", "lag": nestedProfile, "lag_ref_type_": "lag"}}
	if got := writtenReferences(t, inv, nil, false, "verity_pair"); len(got) != 0 {
		t.Fatalf("a LAG reference with a copied profile's name is not a copy reference, got %+v", got)
	}
	inv["verity_bundle"]["10G_5 port"]["eth_port_paths"] = []interface{}{map[string]interface{}{"eth_port_num_eth_port_profile": nestedProfile, "eth_port_num_eth_port_profile_ref_type_": "lag"}}
	if got := writtenReferences(t, inv, nil, false, "verity_bundle"); len(got) != 0 {
		t.Fatalf("a port path declared as a LAG doesn't reference the copied profile, got %+v", got)
	}
	inv["verity_badge"] = map[string]map[string]interface{}{"b": {"name": "b", "color": campusCopy}}
	if got := writtenReferences(t, inv, nil, false, "verity_badge"); len(got) != 0 {
		t.Fatalf("free text naming a copy is not a reference, got %+v", got)
	}
}

func TestWrittenReferencesSkipRewrittenAndAdoptedEndpoints(t *testing.T) {
	if got := writtenReferences(t, campusInventory(), nil, false, endpointType); len(got) != 0 {
		t.Fatalf("an affected endpoint is written with its original bundle, got %+v", got)
	}
	inv := campusInventory()
	delete(inv["verity_bundle"], "10G_5 port")
	if got := writtenReferences(t, inv, nil, true, endpointType); len(got) != 0 {
		t.Fatalf("an adopted endpoint is reported as an endpoint, not again as a reference, got %+v", got)
	}
}

func TestAdoptedReferencesAreCommentedAndReported(t *testing.T) {
	reference := copyReference{sourceType: "verity_lag", sourceName: "l", field: "eth_port_profile", copyType: "verity_eth_port_profile", copyName: nestedProfile}
	comments := adoptedReferenceComments([]copyReference{reference})["l"]
	if len(comments) != 2 || !strings.Contains(comments[0], "Import-only: eth_port_profile references the system copy") || !strings.Contains(comments[1], "can't be re-created as written") {
		t.Fatalf("comments = %q", comments)
	}
	plan, err := classify(t, campusInventory(), nil, true)
	if err != nil {
		t.Fatal(err)
	}
	plan.adoptedRefs = []copyReference{reference}
	if !strings.Contains(plan.report(), "NOT restorable as written") || !strings.Contains(plan.report(), reference.String()) || !strings.Contains(plan.summary(), "can prevent a clean re-create: 1") {
		t.Fatalf("report:\n%s\nsummary: %s", plan.report(), plan.summary())
	}
}

func TestReadIndenturedMapping(t *testing.T) {
	dir := t.TempDir()
	mapping, err := readIndenturedMapping(dir)
	if err != nil || mapping != nil {
		t.Fatalf("no file: %v, %v", mapping, err)
	}
	write := func(content string) {
		if err := os.WriteFile(filepath.Join(dir, IndenturedMapFile), []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("# copies\n\n" + campusCopy + " = 10G_5 port\n  ~(Default)_indentured_X =  (Default) \n")
	mapping, err = readIndenturedMapping(dir)
	if err != nil {
		t.Fatal(err)
	}
	if want := map[string]string{campusCopy: "10G_5 port", "~(Default)_indentured_X": "(Default)"}; !reflect.DeepEqual(mapping, want) {
		t.Fatalf("mapping = %v, want %v", mapping, want)
	}
	for content, problem := range map[string]string{
		"a = b\na = c\n": "mapped more than once",
		"just a name\n":  "line 1",
		" = original\n":  "line 1",
		"copy = \n":      "line 1",
	} {
		write(content)
		if _, err := readIndenturedMapping(dir); err == nil || !strings.Contains(err.Error(), problem) {
			t.Errorf("%q: want %q, got %v", content, problem, err)
		}
	}
}

func TestRendererWritesTheEndpointAnnotation(t *testing.T) {
	importer := &Importer{Mode: "campus"}
	config, err := importer.resourceConfig("verity_switchpoint")
	if err != nil {
		t.Fatal(err)
	}
	plan, err := classify(t, campusInventory(), nil, false)
	if err != nil {
		t.Fatal(err)
	}
	config.Annotations = plan.annotations()
	objects := campusInventory()["verity_switchpoint"]
	tf, _, err := importer.generateResourceTF(objects, config)
	if err != nil {
		t.Fatal(err)
	}
	affected := tf[strings.Index(tf, `"_10GRack-1-76"`):strings.Index(tf, `"_10GRack-1-90"`)]
	for _, want := range []string{
		"\t# This endpoint uses the original bundle on re-create. Reapply Override Provisioning in Verity afterward.\n",
		"\tconnected_bundle = \"10G_5 port\"\n",
		"\tconnected_bundle_ref_type_ = \"endpoint_bundle\"\n",
		"\tlifecycle {\n\t\tignore_changes = [connected_bundle, connected_bundle_ref_type_]\n\t}\n}\n",
	} {
		if !strings.Contains(affected, want) {
			t.Errorf("affected endpoint misses %q:\n%s", want, affected)
		}
	}
	if strings.Contains(affected, "connected_bundle = \""+campusCopy) {
		t.Errorf("the copy name must not be written:\n%s", affected)
	}
	unaffected := tf[strings.Index(tf, `"_10GRack-1-90"`):]
	if strings.Contains(unaffected, "lifecycle") || strings.Contains(unaffected, "#") {
		t.Errorf("an unaffected endpoint must be written unchanged:\n%s", unaffected)
	}
	if objects["10GRack-1-76"]["connected_bundle"] != campusCopy {
		t.Error("the override must not change the fetched object")
	}
}

func TestWrittenReferencesFindACopyMissingFromTheInventory(t *testing.T) {
	const missing = "~Gone_indentured_10GRack-1-99_1_2"
	inv := campusInventory()
	inv["verity_lag"] = map[string]map[string]interface{}{"l": {"name": "l", "eth_port_profile": missing, "eth_port_profile_ref_type_": "eth_port_profile_"}}
	got := writtenReferences(t, inv, nil, false, "verity_lag")
	want := []copyReference{{sourceType: "verity_lag", sourceName: "l", field: "eth_port_profile", copyType: "verity_eth_port_profile", copyName: missing}}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("a copy the profile GET didn't return is still a copy: references = %+v, want %+v", got, want)
	}

	inv["verity_pair"] = map[string]map[string]interface{}{"p": {"name": "p", "lag": "~Lag_indentured_x", "lag_ref_type_": "lag"}}
	if got := writtenReferences(t, inv, nil, false, "verity_pair"); len(got) != 0 {
		t.Fatalf("a ~ name of a type without the copy policy is not a copy reference, got %+v", got)
	}
}

func TestReferencesAreCheckedAfterUnsupportedFieldsArePruned(t *testing.T) {
	inv := campusInventory()
	inv["verity_lag"] = map[string]map[string]interface{}{"l": {"name": "l", "enable": true, "eth_port_profile": nestedProfile, "eth_port_profile_ref_type_": "eth_port_profile_"}}
	plan, err := classify(t, inv, nil, false)
	if err != nil {
		t.Fatal(err)
	}
	task := importTask{name: "lags", terraformResourceType: "verity_lag"}
	lagObjects := func() map[string]map[string]interface{} {
		return map[string]map[string]interface{}{"l": {"name": "l", "enable": true, "eth_port_profile": nestedProfile, "eth_port_profile_ref_type_": "eth_port_profile_"}}
	}

	full := &Importer{Mode: "campus"}
	_, references, _, err := full.generateTask(plan, nil, task, lagObjects(), t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if len(references) != 1 {
		t.Fatalf("a supported reference to a copy must be found, got %+v", references)
	}

	pruned := (&Importer{Mode: "campus"}).WithSupportedFields(map[string]*SchemaFields{
		"verity_lag": {Attributes: map[string]bool{"name": true, "enable": true}},
	})
	file, references, written, err := pruned.generateTask(plan, nil, task, lagObjects(), t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if len(references) != 0 {
		t.Fatalf("a reference the supported schema prunes is never written and must not stop the import, got %+v", references)
	}
	if !written || strings.Contains(file.content, "eth_port_profile") {
		t.Fatalf("the pruned field must not be written:\n%s", file.content)
	}
}
