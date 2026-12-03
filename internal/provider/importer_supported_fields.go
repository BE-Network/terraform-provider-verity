package provider

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"

	"terraform-provider-verity/internal/importer"
)

func importerSupportedFields(ctx context.Context) map[string]*importer.SchemaFields {
	fields := make(map[string]*importer.SchemaFields)
	for _, factory := range getAllResources() {
		r := factory()
		var metadata resource.MetadataResponse
		r.Metadata(ctx, resource.MetadataRequest{ProviderTypeName: "verity"}, &metadata)
		var schemaResp resource.SchemaResponse
		r.Schema(ctx, resource.SchemaRequest{}, &schemaResp)
		if schemaResp.Diagnostics.HasError() {
			continue
		}
		fields[metadata.TypeName] = schemaFields(schemaResp.Schema.Attributes, schemaResp.Schema.Blocks)
	}
	return fields
}

func schemaFields(attributes map[string]schema.Attribute, blocks map[string]schema.Block) *importer.SchemaFields {
	fields := &importer.SchemaFields{
		Attributes: make(map[string]bool, len(attributes)),
		Blocks:     make(map[string]*importer.SchemaFields, len(blocks)),
	}
	for name := range attributes {
		fields.Attributes[name] = true
	}
	for name, block := range blocks {
		switch b := block.(type) {
		case schema.ListNestedBlock:
			fields.Blocks[name] = schemaFields(b.NestedObject.Attributes, b.NestedObject.Blocks)
		case schema.SetNestedBlock:
			fields.Blocks[name] = schemaFields(b.NestedObject.Attributes, b.NestedObject.Blocks)
		case schema.SingleNestedBlock:
			fields.Blocks[name] = schemaFields(b.Attributes, b.Blocks)
		default:

			fields.Attributes[name] = true
		}
	}
	return fields
}

func unsupportedFieldsWarning(unsupported map[string][]string) string {
	if len(unsupported) == 0 {
		return ""
	}
	types := make([]string, 0, len(unsupported))
	for resourceType := range unsupported {
		types = append(types, resourceType)
	}
	sort.Strings(types)

	var detail strings.Builder
	detail.WriteString("The Verity API returned arguments that this provider version does not support. ")
	detail.WriteString("They were left out of the generated configuration, so Terraform will not manage them:\n")
	for _, resourceType := range types {
		fmt.Fprintf(&detail, "\n  %s: %s", resourceType, strings.Join(unsupported[resourceType], ", "))
	}
	detail.WriteString("\n\nPlease check for a newer provider version that supports them.")
	return detail.String()
}

const unsupportedArgumentsFile = "unsupported_arguments.txt"

func writeUnsupportedArgumentsFile(dir, warning string) error {
	if warning == "" {
		return writeReportFile(dir, unsupportedArgumentsFile, "")
	}
	return writeReportFile(dir, unsupportedArgumentsFile, warning+"\n")
}

func writeReportFile(dir, name, content string) error {
	path := filepath.Join(dir, name)
	if content == "" {
		if err := os.Remove(path); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
		return nil
	}
	return os.WriteFile(path, []byte(content), 0644)
}
