# State Importer Data Source

The `verity_state_importer` data source provides functionality to import existing Verity resources into Terraform state. It automatically fetches resources from the Verity API, creates Terraform configuration files, and generates the appropriate import blocks for each resource.

## Example Usage

```hcl
data "verity_state_importer" "import" {
  output_dir = "/path/to/dir" # defaults to current working directory if not specified
}
```

## Schema

### Optional

- `output_dir` (String) - Directory where the Terraform configuration files will be saved. The directory will be created if it doesn't exist. If not specified or empty, files will be created in the current working directory.

### Read-only

- `id` (String) - Identifier for this import operation.
- `imported_files` (List of String) - Terraform files written by the current run,
  including `stages.tf` and `import_blocks.tf` once each.

## Files generated

The importer writes multiple `.tf` files into the output directory. The importer always writes `stages.tf` and then may write any of the following files:

- `deviceaaaprofiles.tf`
- `ldapprofiles.tf`
- `acls_ipv4.tf`
- `acls_ipv6.tf`
- `aspathaccesslists.tf`
- `authenticatedethports.tf`
- `badges.tf`
- `bundles.tf`
- `communitylists.tf`
- `devicesettings.tf`
- `devicevoicesettings.tf`
- `diagnosticsportprofiles.tf`
- `diagnosticsprofiles.tf`
- `ethportprofiles.tf`
- `ethportsettings.tf`
- `extendedcommunitylists.tf`
- `gatewayprofiles.tf`
- `gateways.tf`
- `groupingrules.tf`
- `ipv4lists.tf`
- `ipv4prefixlists.tf`
- `ipv6lists.tf`
- `ipv6prefixlists.tf`
- `lags.tf`
- `macfilters.tf`
- `packetbroker.tf`
- `packetqueues.tf`
- `pairs.tf`
- `policybasedrouting.tf`
- `policybasedroutingacl.tf`
- `pods.tf`
- `portacls.tf`
- `routemapclauses.tf`
- `routemaps.tf`
- `services.tf`
- `serviceportprofiles.tf`
- `sflowcollectors.tf`
- `sfpbreakouts.tf`
- `fabrics.tf`
- `planes.tf`
- `racks.tf`
- `spineplanes.tf`
- `sspgroups.tf`
- `switchpoints.tf`
- `sus.tf`
- `tacacsprofiles.tf`
- `tenants.tf`
- `thresholdgroups.tf`
- `thresholds.tf`
- `voiceportprofiles.tf`
- `import_blocks.tf` - Import blocks for all resources in the correct dependency order
- `stages.tf` - Resource dependency ordering

Note: Not all files will be created. Tasks are filtered by provider mode and API version compatibility, and the importer skips writing a file if the generated Terraform configuration is empty.

`import_blocks.tf` uses the addresses and API names recorded when the importer
generates resource files. Import IDs are escaped as literal HCL, and blocks follow
the resource dependency order. Generated operation stages also receive import
blocks with ID `"stage"`, avoiding the waits in stage creation. This preserves
bulk batching settings and stage dependencies. Stages already in state are
unchanged. Existing user-authored or stale `.tf` files are
not scanned for imports or included in `imported_files`.

If a known resource output file exists but was not regenerated, the importer
fails instead of leaving stale configuration available for the import apply.
The error identifies the file and asks you to review and move or remove it before
rerunning generation. This includes known resource files excluded by the current
mode or API compatibility policy. The import scripts stop on that error; files
are not automatically deleted.

User-authored files with other names remain untouched and still participate in
Terraform plans. They do not receive automatically generated import blocks.

## Arguments not supported by this provider version

A Verity system can run a newer API than this provider supports and return arguments the provider's schema does not have. Terraform would reject a generated file containing even one of them. The importer checks every argument, including those inside nested blocks, against the provider's resource schemas. It leaves out the ones the schemas don't have and reports them in a single warning:

```
Warning: Some arguments are not supported by this provider version

The Verity API returned arguments that this provider version does not support.
They were left out of the generated configuration, so Terraform will not manage them:

  verity_switchpoint: traffic_mirrors.traffic_mirror_num_monitoring_acl, traffic_mirrors.traffic_mirror_num_monitoring_acl_ref_type_
  verity_tenant: maximum_ebgp_paths, maximum_ebgp_paths_mode

Please check for a newer provider version that supports them.
```

Terraform leaves those arguments unmanaged, and the resources import normally. Upgrade the provider to manage them.

The importer also writes the warning to `unsupported_arguments.txt` in the output directory. The `tools/import_verity_state.sh` and `tools/import_verity_state.ps1` scripts print it at the end of the import, where it isn't buried under the second apply's output. An import that leaves nothing out removes the file.

## Override Provisioning copies (campus)

Objects whose name starts with `~` are copies that Verity creates for "Override
Provisioning" on a device endpoint. The importer leaves them out (no resource
block and no import block) and writes each endpoint that uses a copied bundle
with its original bundle and `ignore_changes` on `connected_bundle` and
`connected_bundle_ref_type_`. It also writes:

- `indentured_copies.txt`: the copies left out, the endpoints written with their
  original bundle, and anything that needs attention. Removed when there are no
  copies. A Terraform warning summarises it.
- It reads `indentured_bundle_map.txt` from the output directory, if present:
  one `<copy> = <original bundle>` line per copy whose original can't be taken
  from its name.

The import stops before writing any file when an endpoint's original bundle is
unknown, or when another object would still reference a copy. Set
`VERITY_IMPORT_ADOPT_UNRESOLVED=1` to import such objects as they are; the
report lists them as not restorable. See
[Override Provisioning Copies](../index.md#override-provisioning-copies-campus).

## Next Steps

After running the data source:

1. Review the generated configuration files
2. Run `terraform plan` to see what Terraform would change
3. Run `terraform apply` to import the resources into the Terraform state (via import_blocks.tf)

Note: The import operation does not modify the actual resources in Verity; it only creates Terraform configuration to manage those resources.
