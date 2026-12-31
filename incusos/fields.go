package incusos

import (
	"fmt"
	"reflect"
	"slices"
	"strings"
)

// place says where a topology has a field of the IncusOS configuration.
type place int

const (
	inHardware place = iota // in the hardware of a node
	outside                 // nowhere, so a value that differs from a plain install is named
	unnamed                 // outside hardware and never named: every install makes its own, or the topology has it in its drives and sections
)

// field is one field of the IncusOS configuration.
type field struct {
	path   string // by the names in JSON, with [] for an element of a list and * for a key of a map
	secret bool
	place  place
	plain  any // the value after a plain install, for a field outside hardware. nil is the zero value
}

// fields are the fields of the IncusOS configuration that ReadHardware reads. Nothing in IncusOS's types marks a secret, so this table does. A string of hardware that has no row here counts as a secret, such as a key of the provider's config that a later IncusOS adds.
var fields = []field{
	{path: "applications.applications[].name"},
	{path: "applications.version"},
	{path: "install.force_install"},
	{path: "install.force_install_confirmation"},
	{path: "install.force_reboot"},
	{path: "install.security.missing_secure_boot"},
	{path: "install.security.missing_tpm"},
	{path: "install.target.bus"},
	{path: "install.target.id"},
	{path: "install.target.max_size"},
	{path: "install.target.min_size"},
	{path: "install.target.sort_order"},
	{path: "install.version"},
	{path: "network.bonds[].addresses"},
	{path: "network.bonds[].bridge.disable_multicast_snooping"},
	{path: "network.bonds[].bridge.stp"},
	{path: "network.bonds[].ethernet.advertise"},
	{path: "network.bonds[].ethernet.disable_energy_efficient"},
	{path: "network.bonds[].ethernet.disable_gro"},
	{path: "network.bonds[].ethernet.disable_gso"},
	{path: "network.bonds[].ethernet.disable_ipv4_tso"},
	{path: "network.bonds[].ethernet.disable_ipv6_tso"},
	{path: "network.bonds[].ethernet.half_duplex"},
	{path: "network.bonds[].ethernet.rx_buffer_size"},
	{path: "network.bonds[].ethernet.rx_coalesce"},
	{path: "network.bonds[].ethernet.rx_jumbo_buffer_size"},
	{path: "network.bonds[].ethernet.rx_mini_buffer_size"},
	{path: "network.bonds[].ethernet.speed"},
	{path: "network.bonds[].ethernet.tx_buffer_size"},
	{path: "network.bonds[].ethernet.tx_coalesce"},
	{path: "network.bonds[].ethernet.wakeonlan"},
	{path: "network.bonds[].ethernet.wakeonlan_modes"},
	{path: "network.bonds[].ethernet.wakeonlan_password", secret: true},
	{path: "network.bonds[].firewall_rules[].action"},
	{path: "network.bonds[].firewall_rules[].port"},
	{path: "network.bonds[].firewall_rules[].protocol"},
	{path: "network.bonds[].firewall_rules[].source"},
	{path: "network.bonds[].hwaddr"},
	{path: "network.bonds[].lldp"},
	{path: "network.bonds[].lldp_receive_only"},
	{path: "network.bonds[].members"},
	{path: "network.bonds[].mode"},
	{path: "network.bonds[].mtu"},
	{path: "network.bonds[].name"},
	{path: "network.bonds[].options.arp_interval"},
	{path: "network.bonds[].options.arp_ip_targets"},
	{path: "network.bonds[].options.down_delay"},
	{path: "network.bonds[].options.lacp_rate"},
	{path: "network.bonds[].options.mii_monitor_interval"},
	{path: "network.bonds[].options.transmit_hash_policy"},
	{path: "network.bonds[].options.up_delay"},
	{path: "network.bonds[].required_for_online"},
	{path: "network.bonds[].roles"},
	{path: "network.bonds[].routes[].onlink"},
	{path: "network.bonds[].routes[].to"},
	{path: "network.bonds[].routes[].via"},
	{path: "network.bonds[].vlan_tags"},
	{path: "network.confirmation_timeout"},
	{path: "network.default_confirmation_timeout"},
	{path: "network.dns.dns_over_tls"},
	{path: "network.dns.domain"},
	{path: "network.dns.hostname"},
	{path: "network.dns.nameservers"},
	{path: "network.dns.search_domains"},
	{path: "network.ignore_service_checks"},
	{path: "network.interfaces[].addresses"},
	{path: "network.interfaces[].bridge.disable_multicast_snooping"},
	{path: "network.interfaces[].bridge.stp"},
	{path: "network.interfaces[].ethernet.advertise"},
	{path: "network.interfaces[].ethernet.disable_energy_efficient"},
	{path: "network.interfaces[].ethernet.disable_gro"},
	{path: "network.interfaces[].ethernet.disable_gso"},
	{path: "network.interfaces[].ethernet.disable_ipv4_tso"},
	{path: "network.interfaces[].ethernet.disable_ipv6_tso"},
	{path: "network.interfaces[].ethernet.half_duplex"},
	{path: "network.interfaces[].ethernet.rx_buffer_size"},
	{path: "network.interfaces[].ethernet.rx_coalesce"},
	{path: "network.interfaces[].ethernet.rx_jumbo_buffer_size"},
	{path: "network.interfaces[].ethernet.rx_mini_buffer_size"},
	{path: "network.interfaces[].ethernet.speed"},
	{path: "network.interfaces[].ethernet.tx_buffer_size"},
	{path: "network.interfaces[].ethernet.tx_coalesce"},
	{path: "network.interfaces[].ethernet.wakeonlan"},
	{path: "network.interfaces[].ethernet.wakeonlan_modes"},
	{path: "network.interfaces[].ethernet.wakeonlan_password", secret: true},
	{path: "network.interfaces[].firewall_rules[].action"},
	{path: "network.interfaces[].firewall_rules[].port"},
	{path: "network.interfaces[].firewall_rules[].protocol"},
	{path: "network.interfaces[].firewall_rules[].source"},
	{path: "network.interfaces[].hwaddr"},
	{path: "network.interfaces[].lldp"},
	{path: "network.interfaces[].lldp_receive_only"},
	{path: "network.interfaces[].mtu"},
	{path: "network.interfaces[].name"},
	{path: "network.interfaces[].required_for_online"},
	{path: "network.interfaces[].roles"},
	{path: "network.interfaces[].routes[].onlink"},
	{path: "network.interfaces[].routes[].to"},
	{path: "network.interfaces[].routes[].via"},
	{path: "network.interfaces[].strict_hwaddr"},
	{path: "network.interfaces[].vlan_tags"},
	{path: "network.loopbacks[].addresses"},
	{path: "network.loopbacks[].dns.nameservers"},
	{path: "network.loopbacks[].dns.search_domains"},
	{path: "network.loopbacks[].name"},
	{path: "network.proxy.rules[].destination"},
	{path: "network.proxy.rules[].target"},
	{path: "network.proxy.servers.*.auth"},
	{path: "network.proxy.servers.*.host"},
	{path: "network.proxy.servers.*.password", secret: true},
	{path: "network.proxy.servers.*.realm"},
	{path: "network.proxy.servers.*.use_tls"},
	{path: "network.proxy.servers.*.username"},
	{path: "network.time.ntp_servers"},
	{path: "network.time.timezone"},
	{path: "network.version"},
	{path: "network.vlans[].addresses"},
	{path: "network.vlans[].firewall_rules[].action"},
	{path: "network.vlans[].firewall_rules[].port"},
	{path: "network.vlans[].firewall_rules[].protocol"},
	{path: "network.vlans[].firewall_rules[].source"},
	{path: "network.vlans[].id"},
	{path: "network.vlans[].mtu"},
	{path: "network.vlans[].name"},
	{path: "network.vlans[].parent"},
	{path: "network.vlans[].required_for_online"},
	{path: "network.vlans[].roles"},
	{path: "network.vlans[].routes[].onlink"},
	{path: "network.vlans[].routes[].to"},
	{path: "network.vlans[].routes[].via"},
	{path: "network.wireguard[].addresses"},
	{path: "network.wireguard[].firewall_rules[].action"},
	{path: "network.wireguard[].firewall_rules[].port"},
	{path: "network.wireguard[].firewall_rules[].protocol"},
	{path: "network.wireguard[].firewall_rules[].source"},
	{path: "network.wireguard[].mtu"},
	{path: "network.wireguard[].name"},
	{path: "network.wireguard[].peers[].allowed_ips"},
	{path: "network.wireguard[].peers[].endpoint"},
	{path: "network.wireguard[].peers[].persistent_keepalive"},
	{path: "network.wireguard[].peers[].preshared_key", secret: true},
	{path: "network.wireguard[].peers[].public_key"},
	{path: "network.wireguard[].port"},
	{path: "network.wireguard[].private_key", secret: true},
	{path: "network.wireguard[].required_for_online"},
	{path: "network.wireguard[].roles"},
	{path: "network.wireguard[].routes[].onlink"},
	{path: "network.wireguard[].routes[].to"},
	{path: "network.wireguard[].routes[].via"},
	{path: "provider.config.authentication_by_query_param"},
	{path: "provider.config.server_certificate"},
	{path: "provider.config.server_token", secret: true},
	{path: "provider.config.server_url"},
	{path: "provider.config.token", secret: true},
	{path: "provider.config.update_ca"},
	{path: "provider.name"},
	{path: "provider.version"},
	{path: "services.iscsi.enabled"},
	{path: "services.iscsi.targets[].address"},
	{path: "services.iscsi.targets[].port"},
	{path: "services.iscsi.targets[].target"},
	{path: "services.lvm.enabled"},
	{path: "services.lvm.io_timeout"},
	{path: "services.lvm.skip_discards"},
	{path: "services.lvm.system_id"},
	{path: "services.lvm.watchdog_timeout"},
	{path: "services.multipath.automatic_transports"},
	{path: "services.multipath.automatic_wwn_prefixes"},
	{path: "services.multipath.enabled"},
	{path: "services.multipath.wwns"},
	{path: "services.netbird.admin_url"},
	{path: "services.netbird.anonymize"},
	{path: "services.netbird.block_inbound"},
	{path: "services.netbird.block_lan_access"},
	{path: "services.netbird.disable_client_routes"},
	{path: "services.netbird.disable_dns"},
	{path: "services.netbird.disable_firewall"},
	{path: "services.netbird.disable_server_routes"},
	{path: "services.netbird.dns_resolver_address"},
	{path: "services.netbird.enabled"},
	{path: "services.netbird.external_ip_map"},
	{path: "services.netbird.extra_dns_labels"},
	{path: "services.netbird.management_url"},
	{path: "services.netbird.setup_key", secret: true},
	{path: "services.nvme.enabled"},
	{path: "services.nvme.io_policy"},
	{path: "services.nvme.targets[].address"},
	{path: "services.nvme.targets[].host_address"},
	{path: "services.nvme.targets[].nqn"},
	{path: "services.nvme.targets[].port"},
	{path: "services.nvme.targets[].transport"},
	{path: "services.ovn.database"},
	{path: "services.ovn.enabled"},
	{path: "services.ovn.ic_chassis"},
	{path: "services.ovn.tls_ca_certificate"},
	{path: "services.ovn.tls_client_certificate"},
	{path: "services.ovn.tls_client_key", secret: true},
	{path: "services.ovn.tunnel_address"},
	{path: "services.ovn.tunnel_protocol"},
	{path: "services.tailscale.accept_dns"},
	{path: "services.tailscale.accept_routes"},
	{path: "services.tailscale.advertise_exit_node"},
	{path: "services.tailscale.advertised_routes"},
	{path: "services.tailscale.auth_key", secret: true},
	{path: "services.tailscale.enabled"},
	{path: "services.tailscale.exit_node"},
	{path: "services.tailscale.exit_node_allow_lan_access"},
	{path: "services.tailscale.login_server"},
	{path: "services.tailscale.port"},
	{path: "services.tailscale.serve_enabled"},
	{path: "services.tailscale.serve_port"},
	{path: "services.tailscale.serve_service"},
	{path: "services.usbip.enabled"},
	{path: "services.usbip.targets[].address"},
	{path: "services.usbip.targets[].bus_id"},
	{path: "services.version"},
	{path: "update.auto_reboot"},
	{path: "update.channel"},
	{path: "update.check_frequency"},
	{path: "update.maintenance_windows[].end_day_of_week"},
	{path: "update.maintenance_windows[].end_hour"},
	{path: "update.maintenance_windows[].end_minute"},
	{path: "update.maintenance_windows[].start_day_of_week"},
	{path: "update.maintenance_windows[].start_hour"},
	{path: "update.maintenance_windows[].start_minute"},
	{path: "update.skip_startup_check"},
	{path: "update.version"},

	{path: "fallback_listener.listen_address", place: outside},
	{path: "fallback_listener.persistent", place: outside},
	{path: "fallback_listener.trusted_client_certificates", place: unnamed},
	{path: "kernel.blacklist_modules", place: outside},
	{path: "kernel.console[].baud_rate", place: outside},
	{path: "kernel.console[].device", place: outside},
	{path: "kernel.cpu.disable_thermal_protection", place: outside},
	{path: "kernel.cpu.interrupt_balancing", place: outside},
	{path: "kernel.memory.numa_balancing", place: outside},
	{path: "kernel.memory.persistent_hugepages", place: outside},
	{path: "kernel.memory.transparent_hugepages", place: outside},
	{path: "kernel.memory.zram_swap_size", place: outside},
	{path: "kernel.network.buffer_size", place: outside},
	{path: "kernel.network.netdev_max_backlog", place: outside},
	{path: "kernel.network.queuing_discipline", place: outside},
	{path: "kernel.network.tcp_congestion_algorithm", place: outside},
	{path: "kernel.network.tcp_mtu_probing", place: outside},
	{path: "kernel.pci.passthrough[].pci_address", place: outside},
	{path: "kernel.pci.passthrough[].product_id", place: outside},
	{path: "kernel.pci.passthrough[].vendor_id", place: outside},
	{path: "kernel.pci.sriov[].pci_address", place: outside},
	{path: "kernel.pci.sriov[].switchdev", place: outside},
	{path: "kernel.pci.sriov[].vf_count", place: outside},
	{path: "kernel.zfs.arc_max_size", place: outside},
	{path: "logging.journal_upload.tls_ca_certificate", place: outside},
	{path: "logging.journal_upload.tls_client_certificate", place: outside},
	{path: "logging.journal_upload.tls_client_key", secret: true, place: outside},
	{path: "logging.journal_upload.url", place: outside},
	{path: "logging.syslog.address", place: outside},
	{path: "logging.syslog.log_format", place: outside},
	{path: "logging.syslog.protocol", place: outside},
	{path: "power.cpu.energy_performance_preference", place: outside},
	{path: "power.cpu.frequency_boosting", place: outside},
	{path: "power.cpu.halt_polling", place: outside},
	{path: "power.cpu.max_idle_state", place: outside},
	{path: "power.cpu.scaling_governor", place: outside},
	{path: "power.screen.blank_timeout", place: outside},
	{path: "security.custom_ca_certs", place: outside},
	{path: "security.encryption_recovery_keys", secret: true, place: unnamed},
	{path: "services.ceph.clusters.*.client_config.*", place: outside},
	{path: "services.ceph.clusters.*.fsid", place: outside},
	{path: "services.ceph.clusters.*.keyrings.*.key", secret: true, place: outside},
	{path: "services.ceph.clusters.*.monitors", place: outside},
	{path: "services.ceph.enabled", place: outside},
	{path: "services.ceph.osd_trim_on_boot", place: outside},
	{path: "services.linstor.enabled", place: outside},
	{path: "services.linstor.listen_address", place: outside},
	{path: "services.linstor.tls_server_certificate", place: outside},
	{path: "services.linstor.tls_server_key", secret: true, place: outside},
	{path: "services.linstor.tls_trusted_certificates", place: outside},
	{path: "storage.device_rules[].match.model", place: outside},
	{path: "storage.device_rules[].match.transport", place: outside},
	{path: "storage.device_rules[].match.vendor", place: outside},
	{path: "storage.device_rules[].match.wwn_prefix", place: outside},
	{path: "storage.device_rules[].max_sectors_kb", place: outside},
	{path: "storage.device_rules[].nr_requests", place: outside},
	{path: "storage.device_rules[].queue_depth", place: outside},
	{path: "storage.device_rules[].scheduler", place: outside},
	{path: "storage.device_rules[].write_cache", place: outside},
	{path: "storage.pools", place: unnamed},
	{path: "storage.scrub_schedule", place: outside, plain: "0 4 * * 0"},
	{path: "storage.trim_schedule", place: outside, plain: "0 4 * * 6"},
}

// rows has the fields by their path.
var rows = func() map[string]field {
	rows := map[string]field{}
	for _, f := range fields {
		rows[f.path] = f
	}

	return rows
}()

// differs reports whether v is another value than f has after a plain install. IncusOS gives some lists and maps that nobody set as empty ones.
func (f field) differs(v reflect.Value) bool {
	if f.plain != nil {
		return !reflect.DeepEqual(v.Interface(), f.plain)
	}

	if v.Kind() == reflect.Slice || v.Kind() == reflect.Map {
		return v.Len() > 0
	}

	return !v.IsZero()
}

// value is what a node has for one field.
type value struct {
	reflect.Value

	path string // on the node, such as network.wireguard[0].private_key
	row  string // in the table, such as network.wireguard[].private_key
}

// under is the value of, which v has by name, on the row that ends in last.
func (v value) under(name, last string, of reflect.Value) value {
	return value{Value: of, path: strings.TrimPrefix(v.path+"."+name, "."), row: strings.TrimPrefix(v.row+"."+last, ".")}
}

// element is the value at i of the list v.
func (v value) element(i int) value {
	return value{Value: v.Index(i), path: fmt.Sprintf("%s[%d]", v.path, i), row: v.row + "[]"}
}

// walk calls visit with what v has for each field, in the order of the types and of the keys, and with each map before what is in it. visit can set the value of a field, so v has to be settable.
func (v value) walk(visit func(value)) {
	_, listed := rows[v.row]

	switch {
	case v.Kind() == reflect.Pointer:
		if !v.IsNil() {
			value{Value: v.Elem(), path: v.path, row: v.row}.walk(visit)
		}

	case listed:
		visit(v)
	case v.Kind() == reflect.Struct:
		v.walkStruct(visit)
	case v.Kind() == reflect.Map:
		visit(v)
		v.walkMap(visit)
	case v.Kind() == reflect.Slice:
		for i := range v.Len() {
			v.element(i).walk(visit)
		}

	default:
		visit(v)
	}
}

// walkStruct is walk for a struct. An embedded one has the path of v.
func (v value) walkStruct(visit func(value)) {
	for i := range v.NumField() {
		field := v.Type().Field(i)
		name, _, _ := strings.Cut(field.Tag.Get("json"), ",")

		part := v.under(name, name, v.Field(i))
		if field.Anonymous && name == "" {
			part = value{Value: v.Field(i), path: v.path, row: v.row}
		}

		part.walk(visit)
	}
}

// walkMap is walk for a map with text as its keys. Only a text in it can have a row for its own key, so no name of a struct passes for a row. A map's values can't be set in place, so a changed one is put back.
func (v value) walkMap(visit func(value)) {
	keys := v.MapKeys()
	slices.SortFunc(keys, func(a, b reflect.Value) int { return strings.Compare(a.String(), b.String()) })

	for _, key := range keys {
		entry := reflect.New(v.Type().Elem()).Elem()
		entry.Set(v.MapIndex(key))

		part := v.under(key.String(), "*", entry)
		own := v.under(key.String(), key.String(), entry)

		_, listed := rows[own.row]
		if listed && entry.Kind() == reflect.String {
			part = own
		}

		part.walk(visit)

		if !reflect.DeepEqual(entry.Interface(), v.MapIndex(key).Interface()) {
			v.SetMapIndex(key, entry)
		}
	}
}

// texts calls visit with v when it is a string, and with each element when it is a list of strings.
func (v value) texts(visit func(value)) {
	switch v.Kind() {
	case reflect.String:
		visit(v)
	case reflect.Slice:
		for i := range v.Len() {
			v.element(i).texts(visit)
		}
	}
}
