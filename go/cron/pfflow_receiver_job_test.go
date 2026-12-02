package maint

import (
	"encoding/json"
	"net/netip"
	"testing"
)

func TestExpandListenAddresses(t *testing.T) {
	local := []netip.Addr{
		netip.MustParseAddr("127.0.0.1"),
		netip.MustParseAddr("10.0.0.11"),     // the member's management address
		netip.MustParseAddr("10.0.0.10"),     // the management VIP, held by this member
		netip.MustParseAddr("172.16.100.11"), // a RADIUS interface
		netip.MustParseAddr("fe80::1"),
		netip.MustParseAddr("2001:db8::11"),
	}
	vips := map[netip.Addr]bool{netip.MustParseAddr("10.0.0.10"): true}

	got := expandListenAddresses([]string{"0.0.0.0:6344", "172.16.100.11:6345", "[::]:6344"}, true, local, vips)
	want := []string{"127.0.0.1:6344", "10.0.0.11:6344", "172.16.100.11:6344", "172.16.100.11:6345", "[2001:db8::11]:6344"}
	if len(got) != len(want) {
		t.Fatalf("cluster: got %v, want %v (no VIP, no link-local)", got, want)
	}

	for i := range want {
		if got[i] != want[i] {
			t.Errorf("cluster: got %v, want %v", got, want)
		}
	}

	if got := expandListenAddresses([]string{"0.0.0.0:6344"}, false, local, vips); len(got) != 1 || got[0] != "0.0.0.0:6344" {
		t.Errorf("standalone: a wildcard is bound as is, got %v", got)
	}
}

func TestResolveReceiverOutput(t *testing.T) {
	for _, tc := range []struct {
		output  string
		cluster bool
		want    string
	}{
		{ReceiverOutputAuto, false, ReceiverOutputDirect},
		{ReceiverOutputAuto, true, ReceiverOutputKafka},
		{ReceiverOutputDirect, true, ReceiverOutputDirect},
		{ReceiverOutputKafka, false, ReceiverOutputKafka},
	} {
		if got := resolveReceiverOutput(tc.output, tc.cluster); got != tc.want {
			t.Errorf("%s (cluster %v): %s, want %s", tc.output, tc.cluster, got, tc.want)
		}
	}
}

func TestNewPfFlowReceiverJob(t *testing.T) {
	j := NewPfFlowReceiverJob(map[string]interface{}{
		"type": "pfflow_receiver", "status": "enabled", "description": "", "schedule": "@every 1m", "local": "1",
		"sflow_listen": []interface{}{"0.0.0.0:6344"}, "netflow_listen": "", "output": "bogus", "health_port": "4725",
	}).(*PfFlowReceiverJob)
	if len(j.SFlowListen) != 1 || len(j.NetFlowListen) != 0 || j.Output != ReceiverOutputAuto || j.HealthPort != 4725 {
		t.Errorf("job %+v", j)
	}
}

func localFlowSinkSet() bool {
	localFlowSink.RLock()
	defer localFlowSink.RUnlock()
	return localFlowSink.deliver != nil
}

func TestLocalFlowSink(t *testing.T) {
	defer setLocalFlowSink(nil)
	p := &PfFlows{Flows: &[]PfFlow{}}
	if deliverLocal(p) {
		t.Fatalf("no pfflow in this process: not delivered")
	}

	var got *PfFlows
	setLocalFlowSink(func(f *PfFlows) bool { got = f; return true })
	if !deliverLocal(p) || got != p {
		t.Fatalf("delivered to pfflow")
	}

	setLocalFlowSink(nil)
	if deliverLocal(p) {
		t.Errorf("pfflow stopped accepting: not delivered")
	}
}

// The receiver's messages (output kafka) keep what the storage needs, the
// collector's ones (without these fields) still decode as before.
func TestReceiverFlowsThroughKafka(t *testing.T) {
	in := &PfFlows{
		Header: PfFlowHeader{AgentAddr: netip.MustParseAddr("172.16.100.2"), FlowType: flowTypeSFlow},
		Flows: &[]PfFlow{{SrcIp: netip.MustParseAddr("172.16.2.10"), DstIp: netip.MustParseAddr("172.16.2.197"),
			SrcMac: "0c:fe:00:02:00:00", Proto: 1, SamplingRate: 1024, IcmpType: icmpEchoReply, HasIcmpType: true}},
		Source: FlowSourceListener,
	}
	data, err := json.Marshal(in)
	if err != nil {
		t.Fatal(err)
	}

	var out PfFlows
	if err := json.Unmarshal(data, &out); err != nil {
		t.Fatal(err)
	}

	f := (*out.Flows)[0]
	if out.Source != FlowSourceListener || f.SamplingRate != 1024 || !f.HasIcmpType || f.IcmpType != icmpEchoReply || f.SrcMac != "0c:fe:00:02:00:00" {
		t.Errorf("decoded %+v, flow %+v", out, f)
	}

	var collector PfFlows
	if err := json.Unmarshal([]byte(`{"header":{"agent_addr":"172.16.100.2","flow_type":65535},"flows":[{"src_ip":"172.16.2.140","dst_ip":"172.16.2.10","proto":1}]}`), &collector); err != nil {
		t.Fatal(err)
	}

	if collector.flowSource() != FlowSourceKafka || (*collector.Flows)[0].SamplingRate != 0 {
		t.Errorf("collector message %+v", collector)
	}
}
