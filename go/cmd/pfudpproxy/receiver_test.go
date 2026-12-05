package main

import (
	"context"
	"errors"
	"net"
	"testing"
	"time"
)

func TestReceiverPorts(t *testing.T) {
	collector := []int{PortNetFlow, PortSFlow, PortIPFIX}
	ports, health := receiverPorts(map[string]interface{}{
		"status":         "enabled",
		"sflow_listen":   []interface{}{"0.0.0.0:6344", "10.0.0.1:6344"},
		"netflow_listen": "0.0.0.0:2057, 0.0.0.0:2055",
		"health_port":    "4725",
	}, collector)
	if len(ports) != 2 || ports[0] != 2057 || ports[1] != 6344 || health != 4725 {
		t.Errorf("ports %v, health %d: want [2057 6344] (once each, not the collector's 2055), 4725", ports, health)
	}

	if ports, _ := receiverPorts(map[string]interface{}{"status": "disabled", "sflow_listen": "0.0.0.0:6344"}, collector); ports != nil {
		t.Errorf("disabled task: %v", ports)
	}

	if ports, _ := receiverPorts(nil, collector); ports != nil {
		t.Errorf("no task: %v", ports)
	}

	if _, health := receiverPorts(map[string]interface{}{"status": "enabled", "sflow_listen": "0.0.0.0:6344"}, collector); health != DefaultReceiverHealthPort {
		t.Errorf("default health port: %d", health)
	}
}

func TestReceiverHealthChecker(t *testing.T) {
	backends := []*Backend{
		{Host: "pf1", ManagementIP: "10.0.0.11", Healthy: true},
		{Host: "pf2", ManagementIP: "10.0.0.12"},
	}
	lb := NewLoadBalancer(copyBackends(backends))
	hc := NewReceiverHealthChecker(&ProxyConfig{ReceiverHealthPort: 4724, HealthCheckInterval: time.Second, HealthCheckTimeout: time.Second}, lb)
	var dialed []string
	hc.dial = func(ctx context.Context, network, address string) (net.Conn, error) {
		dialed = append(dialed, address)
		if address == "10.0.0.12:4724" {
			c1, c2 := net.Pipe()
			c2.Close()
			return c1, nil
		}

		return nil, errors.New("connection refused")
	}

	hc.checkAll(context.Background())
	if len(dialed) != 2 {
		t.Fatalf("dialed %v", dialed)
	}

	if p := lb.GetPrimary(); p == nil || p.Host != "pf2" {
		t.Errorf("primary %+v: pf2 runs the receiver, pf1 doesn't", p)
	}

	if !backends[0].Healthy {
		t.Errorf("the collector's health (the original backends) must not be changed by the receiver's checks")
	}
}

func TestProxyLoadBalancerPerPort(t *testing.T) {
	collectorLB := NewLoadBalancer([]*Backend{{Host: "pf1", ManagementIP: "10.0.0.11", Healthy: true}})
	receiverLB := NewLoadBalancer([]*Backend{{Host: "pf2", ManagementIP: "10.0.0.12", Healthy: true}})
	p := NewUDPProxy(&ProxyConfig{Ports: []int{PortSFlow}, ReceiverPorts: []int{6344}}, collectorLB)
	if p.lbFor(6344) != collectorLB {
		t.Errorf("without the receiver's load balancer, every port goes to the collector's")
	}

	p.SetReceiverLoadBalancer(receiverLB)
	if p.lbFor(6344) != receiverLB || p.lbFor(PortSFlow) != collectorLB {
		t.Errorf("the receiver's port goes to the receiver's load balancer, the collector's ports to the collector's")
	}
}
