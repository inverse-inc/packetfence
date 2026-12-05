package common

type CollectorEndpointCommunications struct {
	AllHostsCache map[string]map[string]int `json:"all_hosts_cache"`
	// FlowDetails describes the entries of AllHostsCache (host -> protocol):
	// where they come from and what PacketFence knows about them. Not part of
	// the collector's answer, added by the admin API.
	FlowDetails map[string]map[string]*FlowDetail `json:"flow_details,omitempty"`
}

// FlowDetail describes the communications of a device with a host over a protocol.
type FlowDetail struct {
	// "collector" (seen by the Fingerbank collector itself), "kafka" (flows
	// through the Fingerbank collector), "listener" (PacketFence's receiver)
	Sources []string `json:"sources"`
	// "out": the device is the client, "in": the host uses a service of the device
	Direction string `json:"direction,omitempty"`
	// estimates (samples x sampling rate), 0 when unknown
	Packets  uint64 `json:"packets,omitempty"`
	Bytes    uint64 `json:"bytes,omitempty"`
	LastSeen string `json:"last_seen,omitempty"`
	// the host as a PacketFence node
	PeerMac         string `json:"peer_mac,omitempty"`
	PeerDeviceType  string `json:"peer_device_type,omitempty"`
	PeerDeviceClass string `json:"peer_device_class,omitempty"`
	// whether the Fingerbank profile of the device type expects the
	// communication (outbound only); null without a profile
	Expected *bool `json:"expected"`
	// the status of the profile when it couldn't be used (ex: the account isn't
	// allowed to read it)
	ProfileStatus string `json:"profile_status,omitempty"`
}

// AddSource records a source once.
func (d *FlowDetail) AddSource(source string) {
	for _, s := range d.Sources {
		if s == source {
			return
		}
	}

	d.Sources = append(d.Sources, source)
}
