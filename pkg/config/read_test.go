package config

import "testing"

func TestDataSource(t *testing.T) {
	cc, err := readersToObject(func() (map[string]interface{}, error) {
		return map[string]interface{}{
			"k3os": map[string]interface{}{
				"datasource": "foo",
			},
		}, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(cc.K3OS.DataSources) != 1 {
		t.Fatal("no datasources")
	}
	if cc.K3OS.DataSources[0] != "foo" {
		t.Fatalf("%s != foo", cc.K3OS.DataSources[0])
	}
}

func TestAuthorizedKeys(t *testing.T) {
	c1 := map[string]interface{}{
		"ssh_authorized_keys": []string{
			"one...",
		},
	}
	c2 := map[string]interface{}{
		"ssh_authorized_keys": []string{
			"two...",
		},
	}
	cc, err := readersToObject(
		func() (map[string]interface{}, error) {
			return c1, nil
		},
		func() (map[string]interface{}, error) {
			return c2, nil
		},
	)
	if len(cc.SSHAuthorizedKeys) != 1 {
		t.Fatal(err, "got %d keys, expected 2", len(cc.SSHAuthorizedKeys))
	}
	if err != nil {
		t.Fatal(err)
	}
}

func TestFirewall(t *testing.T) {
	cc, err := readersToObject(func() (map[string]interface{}, error) {
		return map[string]interface{}{
			"k3os": map[string]interface{}{
				"firewall": map[string]interface{}{
					"enabled":        "true",
					"tcp_ports":      []interface{}{8443, "30000-32767"},
					"udpPorts":       51820,
					"trustedSources": "192.168.10.0/24",
					"disablePing":    true,
					"allow_ssh":      "true",
				},
			},
		}, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	fw := cc.K3OS.Firewall
	if fw == nil || !fw.Enabled || !fw.DisablePing || !fw.AllowSSH {
		t.Fatalf("firewall not parsed: %+v", fw)
	}
	if len(fw.TCPPorts) != 2 || fw.TCPPorts[0] != "8443" || fw.TCPPorts[1] != "30000-32767" {
		t.Fatalf("tcpPorts: %#v", fw.TCPPorts)
	}
	if len(fw.UDPPorts) != 1 || fw.UDPPorts[0] != "51820" {
		t.Fatalf("udpPorts: %#v", fw.UDPPorts)
	}
	if len(fw.TrustedSources) != 1 {
		t.Fatalf("trustedSources: %#v", fw.TrustedSources)
	}
}
