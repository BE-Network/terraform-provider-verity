package lifecycle

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	fwresource "github.com/hashicorp/terraform-plugin-testing/helper/resource"

	"terraform-provider-verity/tests/unit/mock"
)

const (
	indenturedEndpoint = "10GRack-1-76"
	indenturedCopy     = "~10G_5 port_indentured_10GRack-1-76_98306_0"
	indenturedOriginal = "10G_5 port"
	indenturedProfile  = "~Data-181_indentured_~10G_5 port_indentured_10GRack-1-76_98306_0_76432_6"
	indenturedDevice   = "~(Device Settings)_indentured_10GRack-1-76_98306_0"
	ownerlessCopy      = "~Orphan_indentured_Gone_1_2"
	migrationName      = "Asterisk1_indentured_4P_Wall_Mount_66189_2"
)

func TestEndpointWithACopiedBundleKeepsTheOverrideAndRestoresTheOriginal(t *testing.T) {
	ms := mock.NewMockServer("campus")
	defer ms.Close()
	ms.SetTestLogger(t)
	if err := ms.LoadResponsesFromDir(mock.ResponsesDir("campus")); err != nil {
		t.Fatal(err)
	}
	endpoint := func(enable string) string {
		return mock.ProviderConfig(ms.URL(), "campus") + `
resource "verity_switchpoint" "test" {
  name = "` + indenturedEndpoint + `"
  enable = ` + enable + `
  connected_bundle = "` + indenturedOriginal + `"
  connected_bundle_ref_type_ = "endpoint_bundle"
  lifecycle {
    ignore_changes = [connected_bundle, connected_bundle_ref_type_]
  }
}
`
	}
	create, update := endpoint("true"), endpoint("false")

	fwresource.UnitTest(t, fwresource.TestCase{
		ProtoV6ProviderFactories: mock.ProtoV6ProviderFactories(),
		Steps: []fwresource.TestStep{
			{
				PreConfig: func() { mock.WriteTFConfig(t, ms.URL(), create) },
				Config:    create,
			},
			{
				PreConfig: func() {
					overridden := ms.ChangeOutsideTerraform("/api/switchpoints", "switchpoint", indenturedEndpoint, map[string]interface{}{
						"connected_bundle":           indenturedCopy,
						"connected_bundle_ref_type_": "endpoint_bundle",
					})
					if !overridden {
						t.Fatal("the mock has no endpoint to override")
					}
				},
				Config:             create,
				PlanOnly:           true,
				ExpectNonEmptyPlan: false,
			},
			{
				PreConfig: func() { mock.WriteTFConfig(t, ms.URL(), update) },
				Config:    update,
				Check:     fwresource.TestCheckResourceAttr("verity_switchpoint.test", "connected_bundle", indenturedCopy),
			},
			{
				PreConfig: func() { mock.WriteTFConfig(t, ms.URL(), update) },
				Config:    update,
				Taint:     []string{"verity_switchpoint.test"},
			},
		},
	})

	puts := ms.GetRequestsByMethodAndPath("PUT", "/api/switchpoints")
	if len(puts) != 2 {
		t.Fatalf("got %d PUT requests, want the create and the re-create", len(puts))
	}
	for index, put := range puts {
		object := switchpointObject(t, put.Body, indenturedEndpoint)
		if object["connected_bundle"] != indenturedOriginal || object["connected_bundle_ref_type_"] != "endpoint_bundle" {
			t.Errorf("PUT %d sends connected_bundle %v (%v), want the original bundle", index+1, object["connected_bundle"], object["connected_bundle_ref_type_"])
		}
	}
	patches := ms.GetRequestsByMethodAndPath("PATCH", "/api/switchpoints")
	if len(patches) != 1 {
		t.Fatalf("got %d PATCH requests, want exactly the enable update", len(patches))
	}
	if got, want := canonical(t, patches[0].Body), `{"switchpoint":{"`+indenturedEndpoint+`":{"enable":false}}}`; got != want {
		t.Fatalf("PATCH = %s\nwant %s\nan unrelated update must send neither bundle field", got, want)
	}
}

func switchpointObject(t *testing.T, body map[string]interface{}, name string) map[string]interface{} {
	t.Helper()
	wrapper, _ := body["switchpoint"].(map[string]interface{})
	object, _ := wrapper[name].(map[string]interface{})
	if object == nil {
		t.Fatalf("request body has no switchpoint %q: %v", name, body)
	}
	return object
}

func newIndenturedImporterServer(t *testing.T) *mock.MockServer {
	t.Helper()
	ms := newImporterServer(t, "campus")
	addObjects(t, ms, "bundles", "endpoint_bundle", map[string]interface{}{
		indenturedOriginal: map[string]interface{}{"name": indenturedOriginal, "enable": true, "device_settings": "(Device Settings)", "device_settings_ref_type_": "eth_device_profiles"},
		ownerlessCopy:      map[string]interface{}{"name": ownerlessCopy, "enable": true},
		indenturedCopy: map[string]interface{}{
			"name":                      indenturedCopy,
			"enable":                    true,
			"device_settings":           indenturedDevice,
			"device_settings_ref_type_": "eth_device_profiles",
			"eth_port_paths": []interface{}{map[string]interface{}{
				"index":                         1,
				"eth_port_num_eth_port_profile": indenturedProfile,
				"eth_port_num_eth_port_profile_ref_type_": "eth_port_profile_",
			}},
		},
	})
	addObjects(t, ms, "ethportprofiles", "eth_port_profile_", map[string]interface{}{
		indenturedProfile: map[string]interface{}{"name": indenturedProfile, "enable": true},
	})
	addObjects(t, ms, "voiceportprofiles", "voice_port_profiles", map[string]interface{}{
		migrationName: map[string]interface{}{"name": migrationName, "enable": true},
	})
	addObjects(t, ms, "devicesettings", "eth_device_profiles", map[string]interface{}{
		indenturedDevice: map[string]interface{}{"name": indenturedDevice, "enable": true},
	})
	addObjects(t, ms, "switchpoints", "switchpoint", map[string]interface{}{
		indenturedEndpoint: map[string]interface{}{
			"name":                       indenturedEndpoint,
			"enable":                     true,
			"connected_bundle":           indenturedCopy,
			"connected_bundle_ref_type_": "endpoint_bundle",
		},
	})
	return ms
}

func addObjects(t *testing.T, ms *mock.MockServer, file, key string, objects map[string]interface{}) {
	t.Helper()
	content, err := os.ReadFile(filepath.Join(mock.ResponsesDir("campus"), file+".json"))
	if err != nil {
		t.Fatal(err)
	}
	var collection map[string]map[string]interface{}
	if err := json.Unmarshal(content, &collection); err != nil {
		t.Fatal(err)
	}
	for name, object := range objects {
		collection[key][name] = object
	}
	body, err := json.Marshal(collection)
	if err != nil {
		t.Fatal(err)
	}
	ms.SetGetResponse("/api/"+file, body)
	ms.SetGetResponse("/api/"+file+":"+file, body)
}

func TestImporterLeavesOutSystemCopies(t *testing.T) {
	ms := newIndenturedImporterServer(t)
	outputDir := t.TempDir()
	applyImporter(t, ms, "campus", outputDir)
	files := readDir(t, outputDir)

	for name, content := range files {
		if strings.Contains(string(content), `"~`) && name != "indentured_copies.txt" && name != "switchpoints.tf" {
			t.Errorf("%s still mentions a copy:\n%s", name, content)
		}
	}
	for _, name := range []string{"voiceportprofiles.tf", "import_blocks.tf"} {
		if !strings.Contains(string(files[name]), `"`+migrationName+`"`) {
			t.Errorf("%s must keep the ordinary object %s (no ~):\n%s", name, migrationName, files[name])
		}
	}
	if !strings.Contains(string(files["bundles.tf"]), `name = "`+indenturedOriginal+`"`) {
		t.Errorf("bundles.tf lost the original bundle:\n%s", files["bundles.tf"])
	}

	endpoint := resourceBlock(t, string(files["switchpoints.tf"]), "_10GRack-1-76")
	for _, want := range []string{
		"# This endpoint uses the original bundle on re-create. Reapply Override Provisioning in Verity afterward.\n",
		"connected_bundle = \"" + indenturedOriginal + "\"\n",
		"connected_bundle_ref_type_ = \"endpoint_bundle\"\n",
		"ignore_changes = [connected_bundle, connected_bundle_ref_type_]",
	} {
		if !strings.Contains(endpoint, want) {
			t.Errorf("the affected endpoint misses %q:\n%s", want, endpoint)
		}
	}
	if strings.Contains(endpoint, `connected_bundle = "`+indenturedCopy) {
		t.Errorf("the affected endpoint still points at the copy:\n%s", endpoint)
	}
	if other := strings.Replace(string(files["switchpoints.tf"]), endpoint, "", 1); strings.Contains(other, "lifecycle") {
		t.Errorf("only the affected endpoint gets ignore_changes:\n%s", other)
	}

	report := string(files["indentured_copies.txt"])
	for _, want := range []string{
		`verity_bundle "` + indenturedCopy + `"`,
		`verity_device_settings "` + indenturedDevice + `"`,
		`verity_eth_port_profile "` + indenturedProfile + `"`,
		`verity_switchpoint "` + indenturedEndpoint + `": copy "` + indenturedCopy + `", original bundle "` + indenturedOriginal + `" (from the copy name)`,
		`verity_bundle "` + ownerlessCopy + `"`,
	} {
		if !strings.Contains(report, want) {
			t.Errorf("indentured_copies.txt misses %q:\n%s", want, report)
		}
	}

	second := t.TempDir()
	applyImporter(t, newImporterServer(t, "campus"), "campus", second)
	if _, err := os.Stat(filepath.Join(second, "indentured_copies.txt")); !os.IsNotExist(err) {
		t.Errorf("a system without copies must not get indentured_copies.txt: %v", err)
	}
}

func resourceBlock(t *testing.T, tf, label string) string {
	t.Helper()
	block := regexp.MustCompile(`(?s)resource "[a-z_]+" "` + regexp.QuoteMeta(label) + `" \{\n.*?\n\}\n`).FindString(tf)
	if block == "" {
		t.Fatalf("no resource %q in:\n%s", label, tf)
	}
	return block
}

type fileSnapshot struct {
	content string
	modTime time.Time
}

func snapshot(t *testing.T, dir string) map[string]fileSnapshot {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	files := make(map[string]fileSnapshot, len(entries))
	for _, entry := range entries {
		info, err := entry.Info()
		if err != nil {
			t.Fatal(err)
		}
		content, err := os.ReadFile(filepath.Join(dir, entry.Name()))
		if err != nil {
			t.Fatal(err)
		}
		files[entry.Name()] = fileSnapshot{content: string(content), modTime: info.ModTime()}
	}
	return files
}

func TestImporterStopsBeforeWritingWhenTheOriginalIsUnknown(t *testing.T) {
	ms := newIndenturedImporterServer(t)
	content, err := os.ReadFile(filepath.Join(mock.ResponsesDir("campus"), "bundles.json"))
	if err != nil {
		t.Fatal(err)
	}
	var bundles map[string]map[string]interface{}
	if err := json.Unmarshal(content, &bundles); err != nil {
		t.Fatal(err)
	}
	bundles["endpoint_bundle"]["10G 5 port renamed"] = map[string]interface{}{"name": "10G 5 port renamed", "enable": true}
	bundles["endpoint_bundle"][indenturedCopy] = map[string]interface{}{"name": indenturedCopy, "enable": true}
	body, err := json.Marshal(bundles)
	if err != nil {
		t.Fatal(err)
	}
	ms.SetGetResponse("/api/bundles", body)
	ms.SetGetResponse("/api/bundles:bundles", body)

	outputDir := t.TempDir()
	applyImporter(t, newImporterServer(t, "campus"), "campus", outputDir)
	before := snapshot(t, outputDir)
	if _, written := before["stages.tf"]; !written {
		t.Fatal("the first import wrote no stages.tf")
	}

	config := mock.ProviderConfig(ms.URL(), "campus") + `
data "verity_state_importer" "test" {
  output_dir = "` + filepath.ToSlash(outputDir) + `"
}
`
	fwresource.UnitTest(t, fwresource.TestCase{
		ProtoV6ProviderFactories: mock.ProtoV6ProviderFactories(),
		Steps: []fwresource.TestStep{{
			Config:      config,
			ExpectError: regexp.MustCompile(`(?s)before writing any file.*10GRack-1-76.*indentured_bundle_map\.txt`),
		}},
	})
	after := snapshot(t, outputDir)
	if len(after) != len(before) {
		t.Fatalf("a stopped import changed the file set: %d files before, %d after", len(before), len(after))
	}
	for name, file := range before {
		if after[name] != file {
			t.Errorf("a stopped import changed %s", name)
		}
	}

	mapping := filepath.Join(outputDir, "indentured_bundle_map.txt")
	if err := os.WriteFile(mapping, []byte(indenturedCopy+" = 10G 5 port renamed\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	applyImporter(t, ms, "campus", outputDir)
	endpoint := resourceBlock(t, string(readDir(t, outputDir)["switchpoints.tf"]), "_10GRack-1-76")
	if !strings.Contains(endpoint, `connected_bundle = "10G 5 port renamed"`) {
		t.Fatalf("the mapping was not used:\n%s", endpoint)
	}
	if report := string(readDir(t, outputDir)["indentured_copies.txt"]); !strings.Contains(report, `original bundle "10G 5 port renamed" (from indentured_bundle_map.txt)`) {
		t.Fatalf("the report must say the original came from the mapping file:\n%s", report)
	}

	if err := os.WriteFile(mapping, []byte(indenturedCopy+" = No such bundle\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	fwresource.UnitTest(t, fwresource.TestCase{
		ProtoV6ProviderFactories: mock.ProtoV6ProviderFactories(),
		Steps: []fwresource.TestStep{{
			Config:      config,
			ExpectError: regexp.MustCompile(`indentured_bundle_map\.txt names "No such bundle", doesn't exist`),
		}},
	})

	if err := os.Remove(mapping); err != nil {
		t.Fatal(err)
	}
	t.Setenv("VERITY_IMPORT_ADOPT_UNRESOLVED", "1")
	applyImporter(t, ms, "campus", outputDir)
	files := readDir(t, outputDir)
	endpoint = resourceBlock(t, string(files["switchpoints.tf"]), "_10GRack-1-76")
	if !strings.Contains(endpoint, `connected_bundle = "`+indenturedCopy+`"`) || !strings.Contains(endpoint, "can't re-create the endpoint") || strings.Contains(endpoint, "lifecycle") {
		t.Fatalf("the adopt option must write the copy name with the warning:\n%s", endpoint)
	}
	if !strings.Contains(string(files["indentured_copies.txt"]), "NOT restorable") {
		t.Fatalf("the report must list the endpoint as not restorable:\n%s", files["indentured_copies.txt"])
	}
	if strings.Contains(string(files["bundles.tf"]), indenturedCopy) {
		t.Fatalf("the copy stays out with the adopt option:\n%s", files["bundles.tf"])
	}
}

func TestImporterStopsWhenAKeptObjectReferencesACopy(t *testing.T) {
	ms := newIndenturedImporterServer(t)
	addObjects(t, ms, "lags", "lag", map[string]interface{}{
		"uplink": map[string]interface{}{"name": "uplink", "enable": true, "eth_port_profile": indenturedProfile, "eth_port_profile_ref_type_": "eth_port_profile_"},
	})

	outputDir := t.TempDir()
	applyImporter(t, newImporterServer(t, "campus"), "campus", outputDir)
	before := snapshot(t, outputDir)

	config := mock.ProviderConfig(ms.URL(), "campus") + `
data "verity_state_importer" "test" {
  output_dir = "` + filepath.ToSlash(outputDir) + `"
}
`
	fwresource.UnitTest(t, fwresource.TestCase{
		ProtoV6ProviderFactories: mock.ProtoV6ProviderFactories(),
		Steps: []fwresource.TestStep{{
			Config:      config,
			ExpectError: regexp.MustCompile(`(?s)before writing any file.*verity_lag "uplink": eth_port_profile = "` + regexp.QuoteMeta(indenturedProfile) + `" \(verity_eth_port_profile\)`),
		}},
	})
	after := snapshot(t, outputDir)
	if len(after) != len(before) {
		t.Fatalf("a stopped import changed the file set: %d files before, %d after", len(before), len(after))
	}
	for name, file := range before {
		if after[name] != file {
			t.Errorf("a stopped import changed %s", name)
		}
	}

	t.Setenv("VERITY_IMPORT_ADOPT_UNRESOLVED", "1")
	applyImporter(t, ms, "campus", outputDir)
	files := readDir(t, outputDir)
	lag := resourceBlock(t, string(files["lags.tf"]), "uplink")
	if !strings.Contains(lag, "# Import-only: eth_port_profile references the system copy") || !strings.Contains(lag, `eth_port_profile = "`+indenturedProfile+`"`) {
		t.Fatalf("the adopt option writes the reference with a warning comment:\n%s", lag)
	}
	if !strings.Contains(string(files["indentured_copies.txt"]), "NOT restorable as written") {
		t.Fatalf("the report lists the reference as not restorable:\n%s", files["indentured_copies.txt"])
	}
	if strings.Contains(string(files["ethportprofiles.tf"]), indenturedProfile) || strings.Contains(string(files["import_blocks.tf"]), indenturedProfile) {
		t.Fatal("the copy itself stays out with the adopt option")
	}
}

func TestSystemCopiesCantBeCreatedOrImported(t *testing.T) {
	ms := mock.NewMockServer("campus")
	defer ms.Close()
	ms.SetTestLogger(t)
	if err := ms.LoadResponsesFromDir(mock.ResponsesDir("campus")); err != nil {
		t.Fatal(err)
	}
	provider := mock.ProviderConfig(ms.URL(), "campus")
	profile := func(name string) string {
		return provider + `
resource "verity_eth_port_profile" "test" {
  name = ` + name + `
  enable = true
}
`
	}
	known := profile(`"` + indenturedProfile + `"`)
	unknown := `
resource "terraform_data" "suffix" {
  input = "late"
}
` + profile(`"~copy_indentured_${terraform_data.suffix.output}"`)
	ordinary := profile(`"` + migrationName + `"`)
	copyError := regexp.MustCompile(`System copy can't be managed by Terraform`)

	fwresource.UnitTest(t, fwresource.TestCase{
		ProtoV6ProviderFactories: mock.ProtoV6ProviderFactories(),
		Steps: []fwresource.TestStep{
			{PreConfig: func() { mock.WriteTFConfig(t, ms.URL(), known) }, Config: known, PlanOnly: true, ExpectError: copyError},
			{PreConfig: func() { mock.WriteTFConfig(t, ms.URL(), unknown) }, Config: unknown, ExpectError: copyError},
			{PreConfig: func() { mock.WriteTFConfig(t, ms.URL(), ordinary) }, Config: ordinary, ResourceName: "verity_eth_port_profile.test", ImportState: true, ImportStateId: indenturedProfile, ExpectError: copyError},
			{PreConfig: func() { mock.WriteTFConfig(t, ms.URL(), ordinary) }, Config: ordinary},
		},
	})

	puts := ms.GetRequestsByMethodAndPath("PUT", "/api/ethportprofiles")
	if len(puts) != 1 {
		t.Fatalf("got %d PUT requests, want only the ordinary profile", len(puts))
	}
	if wrapper, _ := puts[0].Body["eth_port_profile_"].(map[string]interface{}); wrapper[migrationName] == nil || len(wrapper) != 1 {
		t.Fatalf("the PUT must create only %s: %v", migrationName, puts[0].Body)
	}
	if deletes := ms.GetRequestsByMethodAndPath("DELETE", "/api/ethportprofiles"); len(deletes) != 1 || !strings.Contains(fmt.Sprint(deletes[0].QueryParams), migrationName) {
		t.Fatalf("the ordinary profile must be deleted normally at the end, got %+v", deletes)
	}
}
