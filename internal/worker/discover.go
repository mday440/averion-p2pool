package worker

import (
	"encoding/json"
	"net"
	"sort"
	"time"
)

// Must match host.DiscoveryPort / host.DiscoveryHello.
const (
	discoveryPort  = 18994
	discoveryHello = "AVERION-P2POOL-DISCOVER/1"
)

// FoundHost is a host that answered on the local network.
type FoundHost struct {
	Addr      string `json:"addr"`
	Name      string `json:"name"`
	FleetPort int    `json:"fleet_port"`
	Version   string `json:"version"`
}

// Discover broadcasts on every local network and collects host replies.
func Discover(wait time.Duration) []FoundHost {
	conn, err := net.ListenUDP("udp4", &net.UDPAddr{})
	if err != nil {
		return nil
	}
	defer conn.Close()
	targets := map[string]bool{"255.255.255.255": true, "127.0.0.1": true}
	ifs, _ := net.Interfaces()
	for _, i := range ifs {
		if i.Flags&net.FlagUp == 0 {
			continue
		}
		addrs, _ := i.Addrs()
		for _, a := range addrs {
			ipn, ok := a.(*net.IPNet)
			if !ok || ipn.IP.To4() == nil || ipn.IP.IsLoopback() {
				continue
			}
			ip, mask := ipn.IP.To4(), ipn.Mask
			if len(mask) == 16 {
				mask = mask[12:]
			}
			b := make(net.IP, 4)
			for k := range b {
				b[k] = ip[k] | ^mask[k]
			}
			targets[b.String()] = true
		}
	}
	for t := range targets {
		conn.WriteToUDP([]byte(discoveryHello), &net.UDPAddr{IP: net.ParseIP(t), Port: discoveryPort})
	}
	found := map[string]FoundHost{}
	conn.SetReadDeadline(time.Now().Add(wait))
	buf := make([]byte, 512)
	for {
		n, from, err := conn.ReadFromUDP(buf)
		if err != nil {
			break
		}
		var r struct {
			App       string `json:"app"`
			Name      string `json:"name"`
			FleetPort int    `json:"fleet_port"`
			Version   string `json:"version"`
		}
		if json.Unmarshal(buf[:n], &r) != nil || r.App != "averion-p2pool" {
			continue
		}
		addr := from.IP.String()
		if prev, ok := found[r.Name]; ok && !from.IP.IsLoopback() && net.ParseIP(prev.Addr).IsLoopback() {
			delete(found, r.Name) // prefer a real network address over 127.0.0.1
		} else if ok {
			continue
		}
		found[r.Name] = FoundHost{Addr: addr, Name: r.Name, FleetPort: r.FleetPort, Version: r.Version}
	}
	out := make([]FoundHost, 0, len(found))
	for _, f := range found {
		out = append(out, f)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}
