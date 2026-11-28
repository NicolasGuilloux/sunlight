// Package mdns advertises Sunlight on the LAN as _moonshine._tcp so Moonshine
// can find it and match it with an already paired Sunshine host (same IP, or
// the sunshine_id TXT record).
package mdns

import (
	"fmt"
	"io"
	"log"
	"net"
	"os"
	"regexp"
	"strings"

	hmdns "github.com/hashicorp/mdns"
)

// ServiceType is the DNS-SD service type.
const ServiceType = "_moonshine._tcp"

// Service describes the advertisement.
type Service struct {
	Instance string // human name, e.g. the PC host name
	Port     int
	TXT      map[string]string // id, fp, api, version, stores, sunshine_id
}

// Advertiser is a running advertisement.
type Advertiser struct{ srv *hmdns.Server }

// Start begins answering mDNS queries. Host networking is required in
// Docker for multicast to reach the LAN.
func Start(s Service) (*Advertiser, error) {
	host, _ := os.Hostname()
	host = sanitize(host)
	if host == "" {
		host = "sunlight"
	}
	ips := LANAddrs()
	if len(ips) == 0 {
		return nil, fmt.Errorf("mdns: no LAN address found")
	}
	var txt []string
	for _, k := range sortedKeys(s.TXT) {
		if v := s.TXT[k]; v != "" {
			txt = append(txt, k+"="+v)
		}
	}
	zone, err := hmdns.NewMDNSService(s.Instance, ServiceType, "local.", host+".local.", s.Port, ips, txt)
	if err != nil {
		return nil, fmt.Errorf("mdns: %w", err)
	}
	srv, err := hmdns.NewServer(&hmdns.Config{Zone: zone, Logger: log.New(io.Discard, "", 0)})
	if err != nil {
		return nil, fmt.Errorf("mdns: %w", err)
	}
	return &Advertiser{srv: srv}, nil
}

// Stop ends the advertisement.
func (a *Advertiser) Stop() error {
	if a == nil || a.srv == nil {
		return nil
	}
	return a.srv.Shutdown()
}

// LANAddrs returns the private unicast addresses of up interfaces.
func LANAddrs() []net.IP {
	ifaces, err := net.Interfaces()
	if err != nil {
		return nil
	}
	var out []net.IP
	for _, ifc := range ifaces {
		if ifc.Flags&net.FlagUp == 0 || ifc.Flags&net.FlagLoopback != 0 {
			continue
		}
		// Skip container bridges and virtual links that are not the LAN.
		if strings.HasPrefix(ifc.Name, "docker") || strings.HasPrefix(ifc.Name, "veth") || strings.HasPrefix(ifc.Name, "br-") {
			continue
		}
		addrs, _ := ifc.Addrs()
		for _, a := range addrs {
			ipn, ok := a.(*net.IPNet)
			if !ok {
				continue
			}
			if ip := ipn.IP; ip.IsPrivate() {
				out = append(out, ip)
			}
		}
	}
	return out
}

var nonHost = regexp.MustCompile(`[^a-zA-Z0-9-]+`)

func sanitize(h string) string {
	h, _, _ = strings.Cut(h, ".")
	return strings.Trim(nonHost.ReplaceAllString(h, "-"), "-")
}

func sortedKeys(m map[string]string) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	for i := 1; i < len(keys); i++ {
		for j := i; j > 0 && keys[j] < keys[j-1]; j-- {
			keys[j], keys[j-1] = keys[j-1], keys[j]
		}
	}
	return keys
}
