// Package mdns advertises the Sunlight API as _moonshine._tcp over mDNS/DNS-SD.
//
// Two backends:
//   - avahi: when an avahi daemon owns org.freedesktop.Avahi on the system
//     D-Bus (DBUS_SYSTEM_BUS_ADDRESS, default /run/dbus/system_bus_socket),
//     the service is published through it. Avahi then answers for Sunlight on
//     every interface and IP family it serves, even when it holds UDP 5353
//     exclusively (disallow-other-stacks=yes). Pure Go D-Bus, no cgo.
//   - builtin: otherwise Sunlight answers queries itself. Its sockets set
//     SO_REUSEADDR and SO_REUSEPORT (SO_REUSEADDR on Windows) and join
//     224.0.0.251 / ff02::fb on each LAN interface, so they share port 5353
//     with avahi, mDNSResponder or the Windows resolver, as other responders do.
package mdns

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"os"
	"regexp"
	"runtime"
	"strings"
	"time"

	hmdns "github.com/hashicorp/mdns"
)

// ServiceType is the DNS-SD service type of the Sunlight API.
const ServiceType = "_moonshine._tcp"

// Service describes what to advertise.
type Service struct {
	Instance string            // instance name, e.g. "Gaming PC"
	Port     int               // HTTPS port of the API
	TXT      map[string]string // TXT keys; empty values are left out
}

// Advertiser is a running advertisement.
type Advertiser struct {
	avahi   *avahiPublisher
	builtin *responder
}

// Start advertises s. It publishes through avahi when one is reachable over
// D-Bus and answers queries itself otherwise. log may be nil.
func Start(s Service, log *slog.Logger) (*Advertiser, error) {
	if log == nil {
		log = slog.New(slog.DiscardHandler)
	}
	var txt []string
	for _, k := range sortedKeys(s.TXT) {
		if v := s.TXT[k]; v != "" {
			txt = append(txt, k+"="+v)
		}
	}

	if avahiSupported() {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		p, err := startAvahi(ctx, s.Instance, s.Port, txt, log)
		cancel()
		if err == nil {
			return &Advertiser{avahi: p}, nil
		}
		log.Info("mdns: no avahi on the system D-Bus, answering mDNS queries directly", "reason", err.Error())
	}

	host, _ := os.Hostname()
	host = sanitize(host)
	if host == "" {
		host = "sunlight"
	}
	ips := LANAddrs()
	if len(ips) == 0 {
		return nil, fmt.Errorf("mdns: no LAN address found")
	}
	zone, err := hmdns.NewMDNSService(s.Instance, ServiceType, "local.", host+".local.", s.Port, ips, txt)
	if err != nil {
		return nil, fmt.Errorf("mdns: %w", err)
	}
	r, err := startResponder(zone, Port, LANInterfaces())
	if err != nil {
		return nil, err
	}
	if r.err4 != nil {
		if errors.Is(r.err4, errAddrInUse) {
			log.Warn("mdns: IPv4 port 5353 is held exclusively by another responder (avahi with disallow-other-stacks=yes?); "+
				"IPv4 clients will not see Sunlight. Let Sunlight publish through that avahi by exposing its system D-Bus "+
				"socket and setting DBUS_SYSTEM_BUS_ADDRESS (see README, mDNS)", "err", r.err4.Error())
		} else {
			log.Warn("mdns: no IPv4 responder", "err", r.err4.Error())
		}
	}
	if r.err6 != nil {
		log.Debug("mdns: no IPv6 responder", "err", r.err6.Error())
	}
	return &Advertiser{builtin: r}, nil
}

// LogAttrs describes the running backend for the startup log line.
func (a *Advertiser) LogAttrs() []any {
	switch {
	case a == nil:
		return nil
	case a.avahi != nil:
		return []any{"backend", "avahi", "name", a.avahi.currentName()}
	case a.builtin != nil:
		return []any{"backend", "builtin", "ipv4", a.builtin.v4 != nil, "ipv6", a.builtin.v6 != nil}
	}
	return nil
}

// Stop ends the advertisement (avahi withdraws it, the builtin responder sends goodbye packets).
func (a *Advertiser) Stop() error {
	if a == nil {
		return nil
	}
	if a.avahi != nil {
		return a.avahi.stop()
	}
	if a.builtin != nil {
		return a.builtin.stop()
	}
	return nil
}

// avahiSupported reports whether an avahi daemon can exist on this OS.
func avahiSupported() bool { return runtime.GOOS != "windows" && runtime.GOOS != "darwin" }

// lanInterface reports whether ifc is an up, non-loopback interface that is
// not a container bridge or virtual link.
func lanInterface(ifc net.Interface) bool {
	if ifc.Flags&net.FlagUp == 0 || ifc.Flags&net.FlagLoopback != 0 {
		return false
	}
	return !strings.HasPrefix(ifc.Name, "docker") && !strings.HasPrefix(ifc.Name, "veth") && !strings.HasPrefix(ifc.Name, "br-")
}

// LANInterfaces returns the multicast-capable LAN interfaces.
func LANInterfaces() []net.Interface {
	ifaces, err := net.Interfaces()
	if err != nil {
		return nil
	}
	var out []net.Interface
	for _, ifc := range ifaces {
		if lanInterface(ifc) && ifc.Flags&net.FlagMulticast != 0 {
			out = append(out, ifc)
		}
	}
	return out
}

// LANAddrs returns the private unicast addresses of up interfaces.
func LANAddrs() []net.IP {
	ifaces, err := net.Interfaces()
	if err != nil {
		return nil
	}
	var out []net.IP
	for _, ifc := range ifaces {
		if !lanInterface(ifc) {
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
