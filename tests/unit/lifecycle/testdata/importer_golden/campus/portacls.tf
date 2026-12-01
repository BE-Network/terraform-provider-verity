
resource "verity_port_acl" "ex" {
    name = "ex"
    depends_on = [verity_operation_stage.port_acl_stage]
	enable = true
	ipv4_access_list {
		index = 1
		action = "deny"
		enable = true
		filter = "hello-world-ipv4-filter"
		filter_ref_type_ = "ipv4_filter"
	}
	ipv4_access_list {
		index = 2
		action = "permit"
		enable = false
		filter = ""
		filter_ref_type_ = ""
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
}

