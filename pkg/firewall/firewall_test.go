package firewall

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/thejaykobe/k3os/pkg/config"
)

func has(t *testing.T, rules, rule string) {
	t.Helper()
	if !strings.Contains(rules, "-A "+Chain+" "+rule+"\n") {
		t.Errorf("missing rule %q in:\n%s", rule, rules)
	}
}

func hasNot(t *testing.T, rules, rule string) {
	t.Helper()
	if strings.Contains(rules, "-A "+Chain+" "+rule+"\n") {
		t.Errorf("unexpected rule %q in:\n%s", rule, rules)
	}
}

func TestSingleNodeDefaults(t *testing.T) {
	r, err := Generate(&config.Firewall{Enabled: true}, nil)
	if err != nil {
		t.Fatal(err)
	}
	hasNot(t, r.V4, "-p tcp --dport 22 -j RETURN")
	hasNot(t, r.V6, "-p tcp --dport 22 -j RETURN")
	for _, p := range []string{"6443", "80", "443"} {
		has(t, r.V4, "-p tcp --dport "+p+" -j RETURN")
		has(t, r.V6, "-p tcp --dport "+p+" -j RETURN")
	}
	hasNot(t, r.V4, "-p tcp --dport 10250 -j RETURN")
	has(t, r.V4, "-i cni0 -j RETURN")
	has(t, r.V4, "-p icmp --icmp-type echo-request -j RETURN")
	has(t, r.V4, "-d 10.42.0.0/16 -j DROP")
	has(t, r.V4, "-d 10.43.0.0/16 -j DROP")
	hasNot(t, r.V6, "-d 10.42.0.0/16 -j DROP")
	has(t, r.V6, "-p ipv6-icmp --icmpv6-type neighbour-solicitation -j RETURN")
	if !strings.HasSuffix(r.V4, "-A "+Chain+" -j DROP\nCOMMIT\n") {
		t.Errorf("v4 rules must end in DROP + COMMIT:\n%s", r.V4)
	}
	if !strings.HasPrefix(r.V4, "*mangle\n:"+Chain+" - [0:0]\n") {
		t.Errorf("v4 rules must declare the chain first:\n%s", r.V4)
	}
	// ESTABLISHED must come before the final drop and the pod-net drops.
	if strings.Index(r.V4, "ESTABLISHED") > strings.Index(r.V4, "-d 10.42.0.0/16") {
		t.Error("conntrack accept must precede pod-network drop")
	}
}

func TestAllowSSH(t *testing.T) {
	r, err := Generate(&config.Firewall{Enabled: true, AllowSSH: true}, nil)
	if err != nil {
		t.Fatal(err)
	}
	has(t, r.V4, "-p tcp --dport 22 -j RETURN")
	has(t, r.V6, "-p tcp --dport 22 -j RETURN")

	// Explicitly listed port 22 is not duplicated.
	r, err = Generate(&config.Firewall{Enabled: true, AllowSSH: true, TCPPorts: []string{"22"}}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Count(r.V4, "--dport 22 ") != 1 {
		t.Error("port 22 duplicated")
	}
}

func TestCustom(t *testing.T) {
	fw := &config.Firewall{
		Enabled:           true,
		Profile:           "none",
		TCPPorts:          []string{"8443", "30000-32767", "8443"},
		UDPPorts:          []string{"51820"},
		TrustedSources:    []string{"192.168.10.0/24", "fd00::/64", "10.0.0.5"},
		TrustedInterfaces: []string{"wg0", "cali+"},
		DisablePing:       true,
		LogDropped:        true,
	}
	r, err := Generate(fw, []string{"server", "--cluster-cidr=10.100.0.0/16,fd42::/56", "--service-cidr", "10.101.0.0/16"})
	if err != nil {
		t.Fatal(err)
	}
	hasNot(t, r.V4, "-p tcp --dport 22 -j RETURN")
	has(t, r.V4, "-p tcp --dport 8443 -j RETURN")
	if strings.Count(r.V4, "--dport 8443 ") != 1 {
		t.Error("duplicate port not collapsed")
	}
	has(t, r.V4, "-p tcp --dport 30000:32767 -j RETURN")
	has(t, r.V4, "-p udp --dport 51820 -j RETURN")
	has(t, r.V4, "-s 192.168.10.0/24 -j RETURN")
	has(t, r.V4, "-s 10.0.0.5 -j RETURN")
	hasNot(t, r.V4, "-s fd00::/64 -j RETURN")
	has(t, r.V6, "-s fd00::/64 -j RETURN")
	has(t, r.V4, "-i wg0 -j RETURN")
	has(t, r.V4, "-i cali+ -j RETURN")
	hasNot(t, r.V4, "-p icmp --icmp-type echo-request -j RETURN")
	hasNot(t, r.V6, "-p ipv6-icmp --icmpv6-type echo-request -j RETURN")
	has(t, r.V4, "-d 10.100.0.0/16 -j DROP")
	has(t, r.V4, "-d 10.101.0.0/16 -j DROP")
	hasNot(t, r.V4, "-d 10.42.0.0/16 -j DROP")
	has(t, r.V6, "-d fd42::/56 -j DROP")
	if !strings.Contains(r.V4, `-j LOG --log-prefix "k3os-fw: "`) {
		t.Error("missing LOG rule")
	}
}

func TestInvalid(t *testing.T) {
	for name, fw := range map[string]*config.Firewall{
		"profile":   {Profile: "multi"},
		"port":      {TCPPorts: []string{"70000"}},
		"range":     {UDPPorts: []string{"200-100"}},
		"junk port": {TCPPorts: []string{"ssh"}},
		"source":    {TrustedSources: []string{"10.0.0.0/33"}},
		"iface":     {TrustedInterfaces: []string{"eth0; reboot"}},
	} {
		if _, err := Generate(fw, nil); err == nil {
			t.Errorf("%s: expected error", name)
		}
	}
}

func TestWrite(t *testing.T) {
	dir := t.TempDir()
	old4, old6 := RulesV4, RulesV6
	RulesV4, RulesV6 = filepath.Join(dir, "k3os", "firewall.rules4"), filepath.Join(dir, "k3os", "firewall.rules6")
	defer func() { RulesV4, RulesV6 = old4, old6 }()

	cfg := &config.CloudConfig{}
	cfg.K3OS.Firewall = &config.Firewall{Enabled: true}
	if err := Write(cfg); err != nil {
		t.Fatal(err)
	}
	cfg.K3OS.Firewall.AllowSSH = true
	if err := Write(cfg); err != nil {
		t.Fatal(err)
	}
	for _, f := range []string{RulesV4, RulesV6} {
		st, err := os.Stat(f)
		if err != nil {
			t.Fatal(err)
		}
		if st.Mode().Perm() != 0600 {
			t.Errorf("%s: mode %v, want 0600", f, st.Mode().Perm())
		}
		b, _ := os.ReadFile(f)
		has(t, string(b), "-p tcp --dport 22 -j RETURN")
		if !strings.HasSuffix(string(b), "COMMIT\n") {
			t.Errorf("%s: not a complete restore file", f)
		}
	}
	if left, _ := filepath.Glob(filepath.Join(dir, "k3os", ".*")); len(left) != 0 {
		t.Errorf("temporary files left behind: %v", left)
	}

	cfg.K3OS.Firewall.Enabled = false
	if err := Write(cfg); err != nil {
		t.Fatal(err)
	}
	for _, f := range []string{RulesV4, RulesV6} {
		if _, err := os.Stat(f); !os.IsNotExist(err) {
			t.Errorf("%s: still present with the firewall disabled", f)
		}
	}
}
