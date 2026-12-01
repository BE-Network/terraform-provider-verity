
resource "verity_pb_routing_acl" "pbr_acl_ipv4_2" {
    name = "pbr_acl_ipv4_2"
    depends_on = [verity_operation_stage.route_map_tenant_stage]
	enable = true
	ip_version = "ipv4"
	ipv4_access_list {
		index = 1
		action = "deny"
		enable = true
		filter = "filter1"
		filter_ref_type_ = "ipv4_filter"
	}
	ipv4_access_list {
		index = 2
		action = "permit"
		enable = false
		filter = "filter2"
		filter_ref_type_ = "ipv4_filter"
	}
	ipv6_access_list {
		index = 1
		action = "deny"
		enable = false
		filter = ""
		filter_ref_type_ = ""
	}
	ipv6_access_list {
		index = 2
		action = "permit"
		enable = false
		filter = ""
		filter_ref_type_ = ""
	}
	next_hop_ips = "20.20.20.20"
}

