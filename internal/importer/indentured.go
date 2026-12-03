package importer

import (
	"bufio"
	"bytes"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"terraform-provider-verity/internal/registry"
	"terraform-provider-verity/internal/spec"
)

const (
	IndenturedMapFile    = "indentured_bundle_map.txt"
	IndenturedReportFile = "indentured_copies.txt"
	AdoptUnresolvedEnv   = "VERITY_IMPORT_ADOPT_UNRESOLVED"

	bundleType   = "verity_bundle"
	endpointType = "verity_switchpoint"
)

type inventory map[string]map[string]map[string]interface{}

type copyCatalog struct {
	copyTypes map[string]spec.ResourceSpec
	fields    map[string][]spec.FieldSpec
	typeByKey map[string]string
}

func loadCopyCatalog() (*copyCatalog, error) {
	resources, err := registry.Load()
	if err != nil {
		return nil, err
	}
	catalog := &copyCatalog{copyTypes: map[string]spec.ResourceSpec{}, fields: map[string][]spec.FieldSpec{}, typeByKey: map[string]string{}}
	for _, resource := range resources {
		catalog.fields[resource.TerraformType] = resource.Fields
		if key := resource.API.ResponseCollectionKey; key != "" {
			catalog.typeByKey[key] = resource.TerraformType
		}
		if resource.SystemCopies == spec.SystemCopiesIndentured {
			catalog.copyTypes[resource.TerraformType] = resource
		}
	}
	return catalog, nil
}

type endpointBundle struct {
	copyName      string
	original      string
	fromMapping   bool
	adopted       bool
	unresolvedWhy string
}

type copyReference struct {
	sourceType string
	sourceName string
	field      string
	copyType   string
	copyName   string
}

func (r copyReference) String() string {
	return fmt.Sprintf("%s %q: %s = %q (%s)", r.sourceType, r.sourceName, r.field, r.copyName, r.copyType)
}

type indenturedPlan struct {
	catalog       *copyCatalog
	adopt         bool
	skip          map[string]map[string]bool
	endpoints     map[string]*endpointBundle
	adoptedRefs   []copyReference
	unusedMapping []string
}

func (p *indenturedPlan) skipped(terraformType, name string) bool {
	return p.skip[terraformType][name]
}

func (p *indenturedPlan) filter(terraformType string, objects map[string]map[string]interface{}) map[string]map[string]interface{} {
	if len(p.skip[terraformType]) == 0 {
		return objects
	}
	kept := make(map[string]map[string]interface{}, len(objects))
	for name, object := range objects {
		if !p.skipped(terraformType, name) {
			kept[name] = object
		}
	}
	return kept
}

func sortedKeys[V any](set map[string]V) []string {
	names := make([]string, 0, len(set))
	for name := range set {
		names = append(names, name)
	}
	sort.Strings(names)
	return names
}

func stringField(object map[string]interface{}, key string) string {
	text, _ := object[key].(string)
	return text
}

func classifyIndentured(inv inventory, catalog *copyCatalog, mapping map[string]string, adopt bool) (*indenturedPlan, error) {
	plan := &indenturedPlan{catalog: catalog, adopt: adopt, skip: map[string]map[string]bool{}, endpoints: map[string]*endpointBundle{}}
	for _, terraformType := range sortedKeys(catalog.copyTypes) {
		for name := range inv[terraformType] {
			if spec.IsSystemCopyName(name) {
				if plan.skip[terraformType] == nil {
					plan.skip[terraformType] = map[string]bool{}
				}
				plan.skip[terraformType][name] = true
			}
		}
	}
	if _, policy := catalog.copyTypes[bundleType]; !policy {
		return plan, nil
	}

	bundles := inv[bundleType]
	endpoints := inv[endpointType]
	used := map[string]bool{}
	var problems []string
	for _, endpoint := range sortedKeys(endpoints) {
		copyName := stringField(endpoints[endpoint], "connected_bundle")
		if !spec.IsSystemCopyName(copyName) {
			continue
		}
		affected := &endpointBundle{copyName: copyName}
		plan.endpoints[endpoint] = affected
		if original, mapped := mapping[copyName]; mapped {
			used[copyName] = true
			if why := originalProblem(original, bundles); why != "" {
				problems = append(problems, fmt.Sprintf("%s %q uses copy %q: %s names %q, %s", endpointType, endpoint, copyName, IndenturedMapFile, original, why))
				continue
			}
			affected.original, affected.fromMapping = original, true
			continue
		}
		derived, _ := spec.IndenturedOriginal(copyName, endpoint)
		if why := originalProblem(derived, bundles); why != "" {
			if derived == "" {
				affected.unresolvedWhy = "the copy name doesn't name this endpoint as its owner"
			} else {
				affected.unresolvedWhy = fmt.Sprintf("original %q from the copy name %s", derived, why)
			}
			if adopt {
				affected.adopted = true
				continue
			}
			problems = append(problems, fmt.Sprintf("%s %q uses copy %q: %s", endpointType, endpoint, copyName, affected.unresolvedWhy))
			continue
		}
		affected.original = derived
	}
	for copyName := range mapping {
		if !used[copyName] {
			plan.unusedMapping = append(plan.unusedMapping, copyName)
		}
	}
	sort.Strings(plan.unusedMapping)

	if len(problems) > 0 {
		return nil, fmt.Errorf("import stopped before writing any file: the original bundle of %d endpoint(s) using a system copy (Override Provisioning) is unknown:\n  %s\nAdd a line \"<copy> = <original bundle>\" for each copy to %s in the output directory and run the import again, or set %s=1 to import these endpoints with the copy name (they can't be re-created from that configuration)",
			len(problems), strings.Join(problems, "\n  "), IndenturedMapFile, AdoptUnresolvedEnv)
	}
	return plan, nil
}

func originalProblem(original string, bundles map[string]map[string]interface{}) string {
	if original == "" {
		return "is empty"
	}
	if _, exists := bundles[original]; !exists {
		return "doesn't exist"
	}
	if spec.IsSystemCopyName(original) {
		return "is itself a copy"
	}
	return ""
}

func (p *indenturedPlan) copyReferences(terraformType, name string, object map[string]interface{}, skip map[string]bool) []copyReference {
	var found []copyReference
	check := func(field spec.FieldSpec, owner map[string]interface{}, value, fieldPath string) {
		if !spec.IsSystemCopyName(value) {
			return
		}
		keys := field.Reference.AllowedTypes
		if declared := stringField(owner, field.Reference.TypeField); declared != "" {
			keys = []string{declared}
		}
		for _, key := range keys {
			target, known := p.catalog.typeByKey[key]
			if _, policy := p.catalog.copyTypes[target]; known && policy {
				found = append(found, copyReference{sourceType: terraformType, sourceName: name, field: fieldPath, copyType: target, copyName: value})
				return
			}
		}
	}
	var walk func(object map[string]interface{}, fields []spec.FieldSpec, skip map[string]bool, path string)
	walk = func(object map[string]interface{}, fields []spec.FieldSpec, skip map[string]bool, path string) {
		for _, field := range fields {
			value, present := object[field.APIName]
			if !present || field.Unmanaged || field.Access == spec.AccessComputed || field.Secret != "" || skip[field.APIName] || skip[field.TerraformName] {
				continue
			}
			fieldPath := field.TerraformName
			if path != "" {
				fieldPath = path + "." + field.TerraformName
			}
			switch v := value.(type) {
			case string:
				if field.Reference != nil {
					check(field, object, v, fieldPath)
				}
			case map[string]interface{}:
				walk(v, field.Fields, nil, fieldPath)
			case []interface{}:
				for _, item := range v {
					switch entry := item.(type) {
					case string:
						if field.Reference != nil {
							check(field, object, entry, fieldPath)
						}
					case map[string]interface{}:
						walk(entry, field.Fields, nil, fieldPath)
					}
				}
			}
		}
	}
	walk(object, p.catalog.fields[terraformType], skip, "")
	return found
}

func (p *indenturedPlan) writtenCopyReferences(config ResourceConfig, terraformType string, objects map[string]map[string]interface{}) []copyReference {
	var found []copyReference
	for _, name := range sortedKeys(objects) {
		skip := config.SkipTopLevelKeys
		if terraformType == endpointType && p.endpoints[name] != nil && p.endpoints[name].adopted {
			skip = map[string]bool{"connected_bundle": true}
			for key := range config.SkipTopLevelKeys {
				skip[key] = true
			}
		}
		found = append(found, p.copyReferences(terraformType, name, config.Annotations[name].apply(objects[name]), skip)...)
	}
	return found
}

func copyReferenceError(references []copyReference) error {
	lines := make([]string, 0, len(references))
	for _, reference := range references {
		lines = append(lines, reference.String())
	}
	return fmt.Errorf("import stopped before writing any file: the generated configuration would reference %d system copies (Override Provisioning) that Terraform leaves out:\n  %s\nThese objects couldn't be re-created from that configuration. Change the references in Verity (for example back to the original object) and run the import again, or set %s=1 to import them as they are (not restorable)",
		len(references), strings.Join(lines, "\n  "), AdoptUnresolvedEnv)
}

func adoptedReferenceComments(references []copyReference) map[string][]string {
	comments := map[string][]string{}
	for _, reference := range references {
		comments[reference.sourceName] = append(comments[reference.sourceName],
			fmt.Sprintf("Import-only: %s references the system copy %q (%s), which Terraform doesn't manage;", reference.field, reference.copyName, reference.copyType),
			fmt.Sprintf("this object can't be re-created as written. See %s.", IndenturedReportFile))
	}
	return comments
}

func readIndenturedMapping(outputDir string) (map[string]string, error) {
	path := filepath.Join(outputDir, IndenturedMapFile)
	content, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("read %s: %w", path, err)
	}
	mapping := map[string]string{}
	scanner := bufio.NewScanner(bytes.NewReader(content))
	for number := 1; scanner.Scan(); number++ {
		line := strings.TrimSpace(scanner.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		copyName, original, found := strings.Cut(line, "=")
		copyName, original = strings.TrimSpace(copyName), strings.TrimSpace(original)
		if !found || copyName == "" || original == "" {
			return nil, fmt.Errorf("%s line %d: expected \"<copy> = <original bundle>\", got %q", path, number, line)
		}
		if _, duplicate := mapping[copyName]; duplicate {
			return nil, fmt.Errorf("%s line %d: copy %q is mapped more than once", path, number, copyName)
		}
		mapping[copyName] = original
	}
	if err := scanner.Err(); err != nil {
		return nil, fmt.Errorf("read %s: %w", path, err)
	}
	return mapping, nil
}

func (p *indenturedPlan) annotations() map[string]resourceAnnotation {
	annotations := make(map[string]resourceAnnotation, len(p.endpoints))
	for endpoint, affected := range p.endpoints {
		if affected.adopted {
			annotations[endpoint] = resourceAnnotation{Comments: []string{
				fmt.Sprintf("Override Provisioning: this endpoint uses the system copy %q.", affected.copyName),
				fmt.Sprintf("Its original bundle is unknown (%s), so this", affected.unresolvedWhy),
				"configuration can't re-create the endpoint: the API rejects creating copies.",
				fmt.Sprintf("Add the copy to %s and import again to make it restorable.", IndenturedMapFile),
			}}
			continue
		}
		annotations[endpoint] = resourceAnnotation{
			Comments:      []string{"This endpoint uses the original bundle on re-create. Reapply Override Provisioning in Verity afterward."},
			Overrides:     map[string]interface{}{"connected_bundle": affected.original},
			IgnoreChanges: []string{"connected_bundle", "connected_bundle_ref_type_"},
		}
	}
	return annotations
}

func (p *indenturedPlan) empty() bool {
	return len(p.skip) == 0 && len(p.endpoints) == 0 && len(p.adoptedRefs) == 0 && len(p.unusedMapping) == 0
}

func (p *indenturedPlan) skippedCount() int {
	count := 0
	for _, names := range p.skip {
		count += len(names)
	}
	return count
}

func (p *indenturedPlan) adoptedEndpoints() int {
	adopted := 0
	for _, affected := range p.endpoints {
		if affected.adopted {
			adopted++
		}
	}
	return adopted
}

func (p *indenturedPlan) summary() string {
	if p.empty() {
		return ""
	}
	adopted := p.adoptedEndpoints()
	text := fmt.Sprintf("Left out %d system copies (Override Provisioning); %d endpoint(s) use their original bundle", p.skippedCount(), len(p.endpoints)-adopted)
	if adopted > 0 {
		text += fmt.Sprintf("; endpoints written with the copy name, which can't be re-created: %d", adopted)
	}
	if len(p.adoptedRefs) > 0 {
		text += fmt.Sprintf("; references to left-out copies written as they are, which can prevent a clean re-create: %d", len(p.adoptedRefs))
	}
	if len(p.unusedMapping) > 0 {
		text += fmt.Sprintf("; unused %s entries: %d", IndenturedMapFile, len(p.unusedMapping))
	}
	return text + ". See " + IndenturedReportFile + "."
}

func (p *indenturedPlan) report() string {
	if p.empty() {
		return ""
	}
	var out strings.Builder
	out.WriteString("System copies (Override Provisioning) found by the importer.\n")
	section := func(title string, lines []string) {
		if len(lines) == 0 {
			return
		}
		fmt.Fprintf(&out, "\n%s\n", title)
		for _, line := range lines {
			fmt.Fprintf(&out, "  %s\n", line)
		}
	}

	owners := map[string][]string{}
	for _, endpoint := range sortedKeys(p.endpoints) {
		owners[p.endpoints[endpoint].copyName] = append(owners[p.endpoints[endpoint].copyName], endpoint)
	}
	var skipped []string
	for _, terraformType := range sortedKeys(p.skip) {
		for _, name := range sortedKeys(p.skip[terraformType]) {
			line := fmt.Sprintf("%s %q", terraformType, name)
			if terraformType == bundleType && len(owners[name]) > 0 {
				line += fmt.Sprintf(" (used by %s %s)", endpointType, strings.Join(owners[name], ", "))
			}
			skipped = append(skipped, line)
		}
	}
	section("Left out (system copies, not managed by Terraform; Verity removes a copy with its device endpoint):", skipped)

	var restorable, adopted []string
	for _, endpoint := range sortedKeys(p.endpoints) {
		affected := p.endpoints[endpoint]
		if affected.adopted {
			adopted = append(adopted, fmt.Sprintf("%s %q: copy %q, %s", endpointType, endpoint, affected.copyName, affected.unresolvedWhy))
			continue
		}
		source := "from the copy name"
		if affected.fromMapping {
			source = "from " + IndenturedMapFile
		}
		restorable = append(restorable, fmt.Sprintf("%s %q: copy %q, original bundle %q (%s)", endpointType, endpoint, affected.copyName, affected.original, source))
	}
	section("Endpoints written with their original bundle and ignore_changes (re-apply the GUI overrides after a re-create):", restorable)
	section(fmt.Sprintf("Endpoints written with the copy name (%s=1), NOT restorable:", AdoptUnresolvedEnv), adopted)

	references := make([]string, 0, len(p.adoptedRefs))
	for _, reference := range p.adoptedRefs {
		references = append(references, reference.String())
	}
	section(fmt.Sprintf("Objects written with a reference to a left-out copy (%s=1), NOT restorable as written:", AdoptUnresolvedEnv), references)

	unused := make([]string, 0, len(p.unusedMapping))
	for _, copyName := range p.unusedMapping {
		unused = append(unused, fmt.Sprintf("%q", copyName))
	}
	section(fmt.Sprintf("Entries in %s that no endpoint uses:", IndenturedMapFile), unused)
	return out.String()
}
