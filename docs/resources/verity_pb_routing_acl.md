# verity_pb_routing_acl (Resource)

Manages a Policy-Based Routing ACL resource.

Supported modes: Datacenter.

## Example Usage

```hcl
resource "verity_pb_routing_acl" "example" {
  name = "example"
  enable = false
  ip_version = ""
  next_hop_ips = ""

  ipv4_access_list {
    index = 1
    action = ""
    enable = false
    filter = ""
    filter_ref_type_ = "ipv4_filter"
  }

  ipv6_access_list {
    index = 1
    action = ""
    enable = false
    filter = ""
    filter_ref_type_ = "ipv6_filter"
  }
}
```

## Argument Reference

### Required

* `name` (String) - Object name. Identifies the object in the API and must be unique within its type. Changing it replaces the resource.

### Optional

* `enable` (Boolean) - Enable object.
* `ip_version` (String) - IPv4 or IPv6.
* `ipv4_access_list` (Block List) - Ordered IPv4 access list. Entries are matched by `index`.
  * `action` (String) - Action to take when the rule matches. Use "permit" or "deny". The API defaults to "permit" for new entries.
  * `enable` (Boolean) - Enable.
  * `filter` (String) - Filter. Set together with `filter_ref_type_`.
  * `filter_ref_type_` (String) - Object type for filter field.
  * `index` (Integer) - Verity rule index. Omit it when appending a rule to let Verity assign it. Set the current positive index before editing an existing rule.
* `ipv6_access_list` (Block List) - Ordered IPv6 access list. Entries are matched by `index`.
  * `action` (String) - Action to take when the rule matches. Use "permit" or "deny". The API defaults to "permit" for new entries.
  * `enable` (Boolean) - Enable.
  * `filter` (String) - Filter. Set together with `filter_ref_type_`.
  * `filter_ref_type_` (String) - Object type for filter field.
  * `index` (Integer) - Verity rule index. Omit it when appending a rule to let Verity assign it. Set the current positive index before editing an existing rule.
* `next_hop_ips` (String) - Next hop IP addresses.

## Reference Fields

A reference names another Verity object. Set the reference and its type field together. When your configuration sets neither, Terraform leaves the reference to the server, including one set in the Verity UI.

| Field | Type field | Allowed types |
| --- | --- | --- |
| `ipv4_access_list.filter` | `filter_ref_type_` | `ipv4_filter` |
| `ipv6_access_list.filter` | `filter_ref_type_` | `ipv6_filter` |

## Import

Import an existing object by its `name`:

```sh
terraform import verity_pb_routing_acl.<resource_name> <name>
```
