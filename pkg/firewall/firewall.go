// Package firewall turns the k3os.firewall config into iptables-restore
// rule sets that the OpenRC "k3os-firewall" service
// (overlay/etc/init.d/k3os-firewall)
// loads.
//
// The rules live in a K3OS-FIREWALL chain hooked first into the mangle
// table's PREROUTING chain. Filtering there, before the nat table runs,
// means NodePort and hostPort (ServiceLB) traffic is filtered on the port it
// was addressed to, the same as traffic for host listeners. It also keeps
// the chain out of reach of kube-proxy, flannel and kube-router resyncs,
// which only rewrite nat/filter.
package firewall

import (
	"bytes"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"

	"github.com/sirupsen/logrus"
	"github.com/thejaykobe/k3os/pkg/config"
)

const (
	Chain = "K3OS-FIREWALL"

	ProfileSingleNode = "single-node"
	ProfileNone       = "none"

	// /etc is a per-boot tmpfs (libexec/k3os/bootstrap), so the files are
	// regenerated every boot and never go stale.
	RulesDir = "/etc/k3os"
	initd    = "/etc/init.d/k3os-firewall"
)

var (
	RulesV4 = RulesDir + "/firewall.rules4"
	RulesV6 = RulesDir + "/firewall.rules6"

	// Ports a single-node cluster needs reachable from outside: the
	// Kubernetes API and HTTP/HTTPS for the bundled Traefik ingress. SSH is
	// closed unless the config sets allowSSH.
	singleNodeTCP = []string{"6443", "80", "443"}
	sshPort       = "22"

	// Interfaces carrying pod and loopback traffic. Pods reach the node
	// (kubelet, API server, hostPorts) through these.
	defaultTrustedInterfaces = []string{
		"lo", "cni0", "flannel.1", "flannel-v6.1", "flannel-wg", "flannel-wg-v6",
	}

	defaultClusterCIDR = "10.42.0.0/16"
	defaultServiceCIDR = "10.43.0.0/16"

	ifaceRE = regexp.MustCompile(`^[A-Za-z0-9._@-]{1,15}\+?$`)
)

// Rules holds the generated iptables-restore input for each address family.
type Rules struct {
	V4 string
	V6 string
}

// portSpec validates a port or range ("80", "30000-32767", "30000:32767")
// and returns it in iptables --dport form.
func portSpec(p string) (string, error) {
	p = strings.TrimSpace(p)
	parts := strings.FieldsFunc(p, func(r rune) bool { return r == '-' || r == ':' })
	if len(parts) < 1 || len(parts) > 2 {
		return "", fmt.Errorf("invalid port %q", p)
	}
	var nums []int
	for _, s := range parts {
		n, err := strconv.Atoi(s)
		if err != nil || n < 1 || n > 65535 {
			return "", fmt.Errorf("invalid port %q", p)
		}
		nums = append(nums, n)
	}
	if len(nums) == 2 {
		if nums[0] > nums[1] {
			return "", fmt.Errorf("invalid port range %q", p)
		}
		return fmt.Sprintf("%d:%d", nums[0], nums[1]), nil
	}
	return strconv.Itoa(nums[0]), nil
}

// splitCIDRs parses addresses/CIDRs into IPv4 and IPv6 lists.
func splitCIDRs(entries []string) (v4, v6 []string, err error) {
	for _, e := range entries {
		for _, s := range strings.Split(e, ",") {
			s = strings.TrimSpace(s)
			if s == "" {
				continue
			}
			var ip net.IP
			if strings.Contains(s, "/") {
				var n *net.IPNet
				ip, n, err = net.ParseCIDR(s)
				if err != nil {
					return nil, nil, fmt.Errorf("invalid CIDR %q", s)
				}
				s = n.String()
			} else if ip = net.ParseIP(s); ip == nil {
				return nil, nil, fmt.Errorf("invalid address %q", s)
			}
			if ip.To4() != nil {
				v4 = append(v4, s)
			} else {
				v6 = append(v6, s)
			}
		}
	}
	return v4, v6, nil
}

// k3sArg returns the value of a k3s flag given as "--flag=v" or "--flag v".
func k3sArg(args []string, flag string) []string {
	var vals []string
	for i, a := range args {
		if strings.HasPrefix(a, flag+"=") {
			vals = append(vals, strings.TrimPrefix(a, flag+"="))
		} else if a == flag && i+1 < len(args) {
			vals = append(vals, args[i+1])
		}
	}
	return vals
}

// Generate builds the rule sets for fw. k3sArgs is used to find custom
// --cluster-cidr/--service-cidr values.
func Generate(fw *config.Firewall, k3sArgs []string) (Rules, error) {
	profile := fw.Profile
	if profile == "" {
		profile = ProfileSingleNode
	}
	var tcp []string
	switch profile {
	case ProfileSingleNode:
		tcp = append(tcp, singleNodeTCP...)
	case ProfileNone:
	default:
		return Rules{}, fmt.Errorf("unknown firewall profile %q (want %q or %q)", fw.Profile, ProfileSingleNode, ProfileNone)
	}
	if fw.AllowSSH {
		tcp = append(tcp, sshPort)
	}
	tcp = append(tcp, fw.TCPPorts...)

	var tcpSpecs, udpSpecs []string
	for _, p := range tcp {
		s, err := portSpec(p)
		if err != nil {
			return Rules{}, fmt.Errorf("firewall tcpPorts: %v", err)
		}
		tcpSpecs = appendUnique(tcpSpecs, s)
	}
	for _, p := range fw.UDPPorts {
		s, err := portSpec(p)
		if err != nil {
			return Rules{}, fmt.Errorf("firewall udpPorts: %v", err)
		}
		udpSpecs = appendUnique(udpSpecs, s)
	}

	ifaces := append([]string{}, defaultTrustedInterfaces...)
	for _, i := range fw.TrustedInterfaces {
		i = strings.TrimSpace(i)
		if !ifaceRE.MatchString(i) {
			return Rules{}, fmt.Errorf("firewall trustedInterfaces: invalid interface %q", i)
		}
		ifaces = appendUnique(ifaces, i)
	}

	src4, src6, err := splitCIDRs(fw.TrustedSources)
	if err != nil {
		return Rules{}, fmt.Errorf("firewall trustedSources: %v", err)
	}

	clusterCIDRs := k3sArg(k3sArgs, "--cluster-cidr")
	if len(clusterCIDRs) == 0 {
		clusterCIDRs = []string{defaultClusterCIDR}
	}
	serviceCIDRs := k3sArg(k3sArgs, "--service-cidr")
	if len(serviceCIDRs) == 0 {
		serviceCIDRs = []string{defaultServiceCIDR}
	}
	pod4, pod6, err := splitCIDRs(append(clusterCIDRs, serviceCIDRs...))
	if err != nil {
		return Rules{}, fmt.Errorf("k3s --cluster-cidr/--service-cidr: %v", err)
	}

	f := family{
		ifaces:  ifaces,
		tcp:     tcpSpecs,
		udp:     udpSpecs,
		ping:    !fw.DisablePing,
		log:     fw.LogDropped,
		sources: src4,
		podNets: pod4,
	}
	v4 := f.render(false)
	f.sources, f.podNets = src6, pod6
	v6 := f.render(true)
	return Rules{V4: v4, V6: v6}, nil
}

type family struct {
	ifaces, tcp, udp, sources, podNets []string
	ping, log                          bool
}

func (f family) render(v6 bool) string {
	b := &bytes.Buffer{}
	add := func(format string, a ...interface{}) {
		fmt.Fprintf(b, "-A "+Chain+" "+format+"\n", a...)
	}

	b.WriteString("*mangle\n")
	// Declaring an existing chain under --noflush flushes it, so a reload
	// replaces the rules in one transaction.
	fmt.Fprintf(b, ":%s - [0:0]\n", Chain)

	for _, i := range f.ifaces {
		add("-i %s -j RETURN", i)
	}
	add("-m conntrack --ctstate ESTABLISHED,RELATED -j RETURN")
	for _, s := range f.sources {
		add("-s %s -j RETURN", s)
	}
	// Nothing outside the node should route straight into the pod or
	// service networks; the way in is a published port.
	for _, n := range f.podNets {
		add("-d %s -j DROP", n)
	}
	// Everything below only concerns traffic addressed to the node itself
	// (including NodePort/hostPort traffic, which is not DNATed yet).
	add("-m addrtype ! --dst-type LOCAL -j RETURN")

	if v6 {
		// Neighbor discovery, router advertisements and ICMPv6 errors.
		for _, t := range []string{"destination-unreachable", "packet-too-big", "time-exceeded", "parameter-problem",
			"router-advertisement", "neighbour-solicitation", "neighbour-advertisement", "redirect"} {
			add("-p ipv6-icmp --icmpv6-type %s -j RETURN", t)
		}
		if f.ping {
			add("-p ipv6-icmp --icmpv6-type echo-request -j RETURN")
		}
		add("-p udp -s fe80::/10 --sport 547 --dport 546 -j RETURN")
	} else {
		if f.ping {
			add("-p icmp --icmp-type echo-request -j RETURN")
		}
		add("-p udp --sport 67 --dport 68 -j RETURN")
	}

	for _, p := range f.tcp {
		add("-p tcp --dport %s -j RETURN", p)
	}
	for _, p := range f.udp {
		add("-p udp --dport %s -j RETURN", p)
	}
	if f.log {
		add(`-m limit --limit 10/min --limit-burst 20 -j LOG --log-prefix "k3os-fw: "`)
	}
	add("-j DROP")
	b.WriteString("COMMIT\n")
	return b.String()
}

func appendUnique(list []string, s string) []string {
	for _, l := range list {
		if l == s {
			return list
		}
	}
	return append(list, s)
}

// Write generates the rule files, or removes them when the firewall is off,
// so the k3os-firewall service loads (or clears) the right state.
func Write(cfg *config.CloudConfig) error {
	fw := cfg.K3OS.Firewall
	if fw == nil || !fw.Enabled {
		for _, f := range []string{RulesV4, RulesV6} {
			if err := os.Remove(f); err != nil && !os.IsNotExist(err) {
				return err
			}
		}
		return nil
	}

	rules, err := Generate(fw, cfg.K3OS.K3sArgs)
	if err != nil {
		// Keep whatever is loaded rather than fail open or lock the node out.
		return err
	}
	if cfg.K3OS.ServerURL != "" && len(fw.TrustedSources) == 0 {
		logrus.Warnf("firewall: this node joins %s but trustedSources is empty; "+
			"inter-node traffic (kubelet 10250, flannel 8472/udp) will be dropped", cfg.K3OS.ServerURL)
	}

	// Stage both files before renaming either, so a failure leaves the old
	// pair in place rather than a new v4 next to a stale v6.
	tmp4, err := stage(RulesV4, rules.V4)
	if err != nil {
		return err
	}
	tmp6, err := stage(RulesV6, rules.V6)
	if err != nil {
		os.Remove(tmp4)
		return err
	}
	if err := os.Rename(tmp4, RulesV4); err != nil {
		os.Remove(tmp4)
		os.Remove(tmp6)
		return err
	}
	if err := os.Rename(tmp6, RulesV6); err != nil {
		os.Remove(tmp6)
		return err
	}
	return nil
}

// stage writes data to a temporary file next to path and returns its name.
// Renaming it over path is atomic, so the k3os-firewall service never reads
// a truncated file: an empty one would make it remove the chain and leave
// the node open.
func stage(path, data string) (string, error) {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0755); err != nil {
		return "", err
	}
	f, err := os.CreateTemp(dir, "."+filepath.Base(path)+".*")
	if err != nil {
		return "", err
	}
	name := f.Name()
	_, err = f.WriteString(data)
	if err == nil {
		err = f.Chmod(0600)
	}
	if err == nil {
		err = f.Sync()
	}
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		os.Remove(name)
		return "", err
	}
	return name, nil
}

// Reload writes the rule files and applies them through the k3os-firewall
// service: reload if it runs, start it if the firewall was just enabled.
func Reload(cfg *config.CloudConfig) error {
	if err := Write(cfg); err != nil {
		return err
	}
	if _, err := os.Stat(initd); err != nil {
		return nil
	}
	action := "reload"
	if exec.Command(initd, "status").Run() != nil {
		if cfg.K3OS.Firewall == nil || !cfg.K3OS.Firewall.Enabled {
			return nil
		}
		action = "start"
	}
	cmd := exec.Command(initd, action)
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	return cmd.Run()
}
