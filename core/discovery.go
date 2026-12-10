package core

import (
	"net"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

// DiscoverServers broadcasts on every active IPv4 network in parallel and
// returns the sorted, de-duplicated "ip:port" addresses of servers that replied.
func DiscoverServers(timeout time.Duration) ([]string, error) {
	networks, err := localNetworks()
	if err != nil || len(networks) == 0 {
		// Interfaces can't be listed (Android 11+ blocks it for apps): fall back to the
		// limited broadcast 255.255.255.255, which reaches the local network all the same.
		networks = []*net.IPNet{{IP: net.IPv4zero.To4(), Mask: net.CIDRMask(0, 32)}}
	}

	var (
		mu    sync.Mutex
		wg    sync.WaitGroup
		found = map[string]bool{}
	)
	for _, n := range networks {
		wg.Add(1)
		go func(n *net.IPNet) {
			defer wg.Done()
			for _, addr := range discoverOn(n, timeout) {
				mu.Lock()
				found[addr] = true
				mu.Unlock()
			}
		}(n)
	}
	wg.Wait()

	servers := make([]string, 0, len(found))
	for addr := range found {
		servers = append(servers, addr)
	}
	sort.Strings(servers)
	return servers, nil
}

// discoverOn sends a discovery broadcast on network n and collects every reply until timeout.
func discoverOn(n *net.IPNet, timeout time.Duration) []string {
	conn, err := net.ListenUDP("udp4", &net.UDPAddr{IP: n.IP})
	if err != nil {
		return nil
	}
	defer conn.Close()

	if _, err := conn.WriteToUDP([]byte(discoveryMessage), &net.UDPAddr{IP: broadcastAddr(n), Port: UDPPort}); err != nil {
		return nil
	}

	conn.SetReadDeadline(time.Now().Add(timeout))
	var servers []string
	buf := make([]byte, 1024)
	for {
		size, addr, err := conn.ReadFromUDP(buf)
		if err != nil {
			return servers // deadline reached
		}
		if server, ok := parseDiscoveryReply(addr.IP, string(buf[:size])); ok {
			servers = append(servers, server)
		}
	}
}

// parseDiscoveryReply turns a reply from ip, such as "FILE_SERVER_RESPONSE::8888", into "ip:port".
func parseDiscoveryReply(ip net.IP, msg string) (string, bool) {
	port, ok := strings.CutPrefix(msg, discoveryReply+":")
	if !ok {
		return "", false
	}
	if n, err := strconv.ParseUint(port, 10, 16); err != nil || n == 0 {
		return "", false
	}
	return net.JoinHostPort(ip.String(), port), true
}

// LocalAddresses returns the "ip:port" addresses other machines can use to reach a server here.
func LocalAddresses() []string {
	networks, err := localNetworks()
	if err != nil {
		return nil
	}
	addrs := make([]string, len(networks))
	for i, n := range networks {
		addrs[i] = net.JoinHostPort(n.IP.String(), strconv.Itoa(TCPPort))
	}
	return addrs
}

var (
	overrideMu sync.Mutex
	override   []*net.IPNet
)

// SetNetworks replaces interface discovery with the given IPv4 CIDRs ("192.168.1.5/24").
// Platforms that can't list interfaces themselves (Android) pass them in; nil clears it.
// Invalid or non-IPv4 entries are ignored.
func SetNetworks(cidrs []string) {
	var nets []*net.IPNet
	for _, c := range cidrs {
		ip, n, err := net.ParseCIDR(c)
		if err != nil || ip.To4() == nil || ip.IsLoopback() {
			continue
		}
		nets = append(nets, &net.IPNet{IP: ip.To4(), Mask: n.Mask[len(n.Mask)-4:]})
	}
	overrideMu.Lock()
	override = nets
	overrideMu.Unlock()
}

// localNetworks returns the IPv4 networks of all interfaces that are up and not loopback
// (or the ones set with SetNetworks).
func localNetworks() ([]*net.IPNet, error) {
	overrideMu.Lock()
	nets := override
	overrideMu.Unlock()
	if len(nets) > 0 {
		return nets, nil
	}
	ifaces, err := net.Interfaces()
	if err != nil {
		return nil, err
	}
	var networks []*net.IPNet
	for _, iface := range ifaces {
		if iface.Flags&net.FlagUp == 0 || iface.Flags&net.FlagLoopback != 0 {
			continue
		}
		addrs, err := iface.Addrs()
		if err != nil {
			continue
		}
		for _, addr := range addrs {
			if ipNet, ok := addr.(*net.IPNet); ok && ipNet.IP.To4() != nil {
				networks = append(networks, &net.IPNet{IP: ipNet.IP.To4(), Mask: ipNet.Mask[len(ipNet.Mask)-4:]})
			}
		}
	}
	return networks, nil
}

func broadcastAddr(n *net.IPNet) net.IP {
	ip := make(net.IP, 4)
	for i := range ip {
		ip[i] = n.IP[i] | ^n.Mask[i]
	}
	return ip
}
