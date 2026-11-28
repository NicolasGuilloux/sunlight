package mdns

import (
	"context"
	"errors"
	"fmt"
	"net"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	hmdns "github.com/hashicorp/mdns"
	"github.com/miekg/dns"
	"golang.org/x/net/ipv4"
	"golang.org/x/net/ipv6"
)

// Port is the mDNS UDP port.
const Port = 5353

// qClassUnicast is the top bit of a question's class: "unicast response preferred" (RFC 6762 §5.4).
const qClassUnicast = 1 << 15

// legacyTTL caps the TTL of answers to legacy unicast queries (RFC 6762 §6.7).
const legacyTTL = 10

var (
	group4IP = net.IPv4(224, 0, 0, 251)
	group6IP = net.ParseIP("ff02::fb")

	errAddrInUse = errors.New("address in use")
)

// recordSource answers DNS questions (hashicorp's MDNSService zone).
type recordSource interface {
	Records(q dns.Question) []dns.RR
}

// responder answers mDNS queries for one service on sockets that share
// port 5353 with the other responders of the host.
type responder struct {
	zone     recordSource
	announce []dns.Question // questions whose answers are announced at start and withdrawn at stop
	port     int

	v4         *ipv4.PacketConn
	v6         *ipv6.PacketConn
	err4, err6 error // why a family has no socket
	ifs4, ifs6 map[int]net.Interface

	mu      sync.Mutex // serialises writes: the multicast interface is per-socket state
	closing atomic.Bool
	done    chan struct{}
	wg      sync.WaitGroup
}

// startResponder answers for zone on port, joining the mDNS groups on ifaces.
// It fails only when neither IPv4 nor IPv6 could be opened; err4/err6 tell why
// a family is missing.
func startResponder(zone *hmdns.MDNSService, port int, ifaces []net.Interface) (*responder, error) {
	if len(ifaces) == 0 {
		return nil, fmt.Errorf("mdns: no multicast LAN interface")
	}
	service := strings.Trim(zone.Service, ".") + "." + strings.Trim(zone.Domain, ".") + "."
	r := newResponder(newZoneSource(zone), port, []dns.Question{
		{Name: service, Qtype: dns.TypePTR, Qclass: dns.ClassINET},
		{Name: "_services._dns-sd._udp." + strings.Trim(zone.Domain, ".") + ".", Qtype: dns.TypePTR, Qclass: dns.ClassINET},
	})
	if err := r.open(ifaces); err != nil {
		return nil, err
	}
	r.start()
	return r, nil
}

func newResponder(zone recordSource, port int, announce []dns.Question) *responder {
	return &responder{zone: zone, port: port, announce: announce, done: make(chan struct{}),
		ifs4: map[int]net.Interface{}, ifs6: map[int]net.Interface{}}
}

// open binds both families. With no interfaces, the sockets only answer
// unicast queries (used by tests).
func (r *responder) open(ifaces []net.Interface) error {
	r.err4 = r.open4(ifaces)
	r.err6 = r.open6(ifaces)
	if r.v4 == nil && r.v6 == nil {
		return fmt.Errorf("mdns: no responder socket (ipv4: %v; ipv6: %v)", r.err4, r.err6)
	}
	return nil
}

func (r *responder) open4(ifaces []net.Interface) error {
	c, err := listenReuse("udp4", r.port)
	if err != nil {
		return err
	}
	p := ipv4.NewPacketConn(c)
	var joinErr error
	for _, ifc := range ifaces {
		if !hasAddr(ifc, true) {
			continue
		}
		if err := p.JoinGroup(&ifc, &net.UDPAddr{IP: group4IP}); err != nil {
			joinErr = err
			continue
		}
		r.ifs4[ifc.Index] = ifc
	}
	if len(ifaces) > 0 && len(r.ifs4) == 0 {
		c.Close()
		if joinErr == nil {
			joinErr = errors.New("no interface with an IPv4 address")
		}
		return fmt.Errorf("join %s: %w", group4IP, joinErr)
	}
	// Not supported everywhere (Windows has no control messages): best effort.
	_ = p.SetControlMessage(ipv4.FlagInterface|ipv4.FlagDst, true)
	_ = p.SetMulticastTTL(255)
	_ = p.SetTTL(255)
	_ = p.SetMulticastLoopback(true)
	r.v4 = p
	return nil
}

func (r *responder) open6(ifaces []net.Interface) error {
	c, err := listenReuse("udp6", r.port)
	if err != nil {
		return err
	}
	p := ipv6.NewPacketConn(c)
	var joinErr error
	for _, ifc := range ifaces {
		if !hasAddr(ifc, false) {
			continue
		}
		if err := p.JoinGroup(&ifc, &net.UDPAddr{IP: group6IP}); err != nil {
			joinErr = err
			continue
		}
		r.ifs6[ifc.Index] = ifc
	}
	if len(ifaces) > 0 && len(r.ifs6) == 0 {
		c.Close()
		if joinErr == nil {
			joinErr = errors.New("no interface with an IPv6 address")
		}
		return fmt.Errorf("join %s: %w", group6IP, joinErr)
	}
	_ = p.SetControlMessage(ipv6.FlagInterface|ipv6.FlagDst, true)
	_ = p.SetMulticastHopLimit(255)
	_ = p.SetHopLimit(255)
	_ = p.SetMulticastLoopback(true)
	r.v6 = p
	return nil
}

// listenReuse binds network ("udp4" or "udp6") on the wildcard address with
// the options that let several responders share the port.
func listenReuse(network string, port int) (net.PacketConn, error) {
	host := "0.0.0.0"
	if network == "udp6" {
		host = "::"
	}
	lc := net.ListenConfig{Control: reuseControl}
	c, err := lc.ListenPacket(context.Background(), network, net.JoinHostPort(host, strconv.Itoa(port)))
	if err != nil {
		if isAddrInUse(err) {
			return nil, fmt.Errorf("%w: %w", errAddrInUse, err)
		}
		return nil, err
	}
	return c, nil
}

func hasAddr(ifc net.Interface, v4 bool) bool {
	addrs, _ := ifc.Addrs()
	for _, a := range addrs {
		if ipn, ok := a.(*net.IPNet); ok && (ipn.IP.To4() != nil) == v4 {
			return true
		}
	}
	return false
}

func (r *responder) start() {
	if r.v4 != nil {
		r.wg.Add(1)
		go r.loop4()
	}
	if r.v6 != nil {
		r.wg.Add(1)
		go r.loop6()
	}
	// Announce twice, one second apart (RFC 6762 §8.3), so browsers that
	// already run see Sunlight (again) without querying.
	if msg := r.announcement(false); msg != nil {
		r.wg.Add(1)
		go func() {
			defer r.wg.Done()
			r.multicastAll(msg)
			select {
			case <-r.done:
			case <-time.After(time.Second):
				r.multicastAll(msg)
			}
		}()
	}
}

// stop sends goodbye packets (TTL 0) and closes the sockets.
func (r *responder) stop() error {
	if !r.closing.CompareAndSwap(false, true) {
		return nil
	}
	close(r.done)
	if msg := r.announcement(true); msg != nil {
		r.multicastAll(msg)
	}
	if r.v4 != nil {
		r.v4.Close()
	}
	if r.v6 != nil {
		r.v6.Close()
	}
	r.wg.Wait()
	return nil
}

func (r *responder) loop4() {
	defer r.wg.Done()
	buf := make([]byte, 9000)
	for {
		n, cm, src, err := r.v4.ReadFrom(buf)
		if err != nil {
			if r.closing.Load() || errors.Is(err, net.ErrClosed) {
				return
			}
			time.Sleep(10 * time.Millisecond)
			continue
		}
		var ifIndex int
		var dst net.IP
		if cm != nil {
			ifIndex, dst = cm.IfIndex, cm.Dst
		}
		if ua, ok := src.(*net.UDPAddr); ok {
			r.handle(false, buf[:n], ua, ifIndex, dst)
		}
	}
}

func (r *responder) loop6() {
	defer r.wg.Done()
	buf := make([]byte, 9000)
	for {
		n, cm, src, err := r.v6.ReadFrom(buf)
		if err != nil {
			if r.closing.Load() || errors.Is(err, net.ErrClosed) {
				return
			}
			time.Sleep(10 * time.Millisecond)
			continue
		}
		var ifIndex int
		var dst net.IP
		if cm != nil {
			ifIndex, dst = cm.IfIndex, cm.Dst
		}
		if ua, ok := src.(*net.UDPAddr); ok {
			r.handle(true, buf[:n], ua, ifIndex, dst)
		}
	}
}

// handle answers one received packet.
func (r *responder) handle(v6 bool, pkt []byte, src *net.UDPAddr, ifIndex int, dst net.IP) {
	joined := r.ifs4
	if v6 {
		joined = r.ifs6
	}
	// The socket is bound to the wildcard address: ignore multicast that came
	// in on interfaces we did not join (container bridges, VPNs...).
	if ifIndex != 0 && dst != nil && dst.IsMulticast() {
		if _, ok := joined[ifIndex]; !ok {
			return
		}
	}
	mc, uc := r.answer(pkt, src.Port == r.port)
	if mc != nil {
		if b, err := mc.Pack(); err == nil {
			r.multicast(v6, b, ifIndex)
		}
	}
	if uc != nil {
		if b, err := uc.Pack(); err == nil {
			r.unicast(v6, b, src)
		}
	}
}

// answer builds the responses to a query: one to multicast and one to send
// back to the querier (questions with the unicast bit, and legacy queries
// that do not come from port 5353).
func (r *responder) answer(pkt []byte, fromMDNSPort bool) (mc, uc *dns.Msg) {
	var q dns.Msg
	if err := q.Unpack(pkt); err != nil {
		return nil, nil
	}
	// RFC 6762 §18: only standard queries with a zero response code.
	if q.Response || q.Opcode != dns.OpcodeQuery || q.Rcode != 0 {
		return nil, nil
	}
	legacy := !fromMDNSPort
	var mrecs, urecs []dns.RR
	var uquestions []dns.Question
	for _, question := range q.Question {
		qu := question.Qclass&qClassUnicast != 0
		question.Qclass &^= qClassUnicast
		if question.Qclass != dns.ClassINET && question.Qclass != dns.ClassANY {
			continue
		}
		recs := suppressKnown(r.zone.Records(question), q.Answer)
		if len(recs) == 0 {
			continue
		}
		if legacy || qu {
			urecs = append(urecs, recs...)
			uquestions = append(uquestions, question)
		} else {
			mrecs = append(mrecs, recs...)
		}
	}
	if len(mrecs) > 0 {
		mc = response(0, nil, dedupe(mrecs))
	}
	if len(urecs) > 0 {
		recs := dedupe(urecs)
		if legacy {
			for _, rr := range recs {
				if rr.Header().Ttl > legacyTTL {
					rr.Header().Ttl = legacyTTL
				}
			}
			uc = response(q.Id, uquestions, recs)
		} else {
			uc = response(0, nil, recs)
		}
	}
	return mc, uc
}

// announcement returns the unsolicited response for the service, with TTL 0
// for a goodbye.
func (r *responder) announcement(goodbye bool) *dns.Msg {
	var recs []dns.RR
	for _, q := range r.announce {
		recs = append(recs, r.zone.Records(q)...)
	}
	if len(recs) == 0 {
		return nil
	}
	recs = dedupe(recs)
	if goodbye {
		for _, rr := range recs {
			rr.Header().Ttl = 0
		}
	}
	return response(0, nil, recs)
}

func response(id uint16, questions []dns.Question, answers []dns.RR) *dns.Msg {
	return &dns.Msg{
		MsgHdr:   dns.MsgHdr{Id: id, Response: true, Opcode: dns.OpcodeQuery, Authoritative: true},
		Question: questions,
		Answer:   answers,
		Compress: true,
	}
}

// suppressKnown drops the records the querier already listed with at least
// half their TTL left (known-answer suppression, RFC 6762 §7.1).
func suppressKnown(recs, known []dns.RR) []dns.RR {
	if len(known) == 0 {
		return recs
	}
	out := recs[:0:0]
	for _, rr := range recs {
		keep := true
		for _, k := range known {
			if dns.IsDuplicate(rr, k) && k.Header().Ttl >= rr.Header().Ttl/2 {
				keep = false
				break
			}
		}
		if keep {
			out = append(out, rr)
		}
	}
	return out
}

func dedupe(recs []dns.RR) []dns.RR {
	out := recs[:0:0]
	for _, rr := range recs {
		dup := false
		for _, o := range out {
			if dns.IsDuplicate(rr, o) {
				dup = true
				break
			}
		}
		if !dup {
			out = append(out, rr)
		}
	}
	return out
}

func (r *responder) multicastAll(msg *dns.Msg) {
	b, err := msg.Pack()
	if err != nil {
		return
	}
	if r.v4 != nil {
		r.multicast(false, b, 0)
	}
	if r.v6 != nil {
		r.multicast(true, b, 0)
	}
}

// multicast sends b to the mDNS group on the interface the query came in on,
// or on every joined interface when it is unknown.
func (r *responder) multicast(v6 bool, b []byte, ifIndex int) {
	r.mu.Lock()
	defer r.mu.Unlock()
	joined := r.ifs4
	if v6 {
		joined = r.ifs6
	}
	targets := make([]net.Interface, 0, len(joined))
	if ifc, ok := joined[ifIndex]; ok {
		targets = append(targets, ifc)
	} else {
		for _, ifc := range joined {
			targets = append(targets, ifc)
		}
	}
	for _, ifc := range targets {
		if v6 {
			if r.v6.SetMulticastInterface(&ifc) == nil {
				_, _ = r.v6.WriteTo(b, nil, &net.UDPAddr{IP: group6IP, Port: r.port})
			}
		} else if r.v4.SetMulticastInterface(&ifc) == nil {
			_, _ = r.v4.WriteTo(b, nil, &net.UDPAddr{IP: group4IP, Port: r.port})
		}
	}
}

func (r *responder) unicast(v6 bool, b []byte, to *net.UDPAddr) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if v6 {
		_, _ = r.v6.WriteTo(b, nil, to)
	} else {
		_, _ = r.v4.WriteTo(b, nil, to)
	}
}

// zoneSource adapts hashicorp's zone, which compares question names as raw
// strings: queries carry names in wire-escaped form ("Gaming\ PC", "\195\169"
// for "é") and in any letter case, so names are matched case-insensitively on
// that form. Records are returned in the same form, so that known-answer
// suppression and deduplication compare like with like.
type zoneSource struct {
	zone  *hmdns.MDNSService
	names map[string]string // canonical escaped name -> name the zone expects
}

func newZoneSource(z *hmdns.MDNSService) *zoneSource {
	s := &zoneSource{zone: z, names: map[string]string{}}
	domain := strings.Trim(z.Domain, ".")
	service := strings.Trim(z.Service, ".") + "." + domain + "."
	for _, raw := range []string{
		"_services._dns-sd._udp." + domain + ".",
		service,
		z.Instance + "." + service,
		z.HostName,
	} {
		s.names[dns.CanonicalName(wireName(raw))] = raw
	}
	return s
}

func (s *zoneSource) Records(q dns.Question) []dns.RR {
	raw, ok := s.names[dns.CanonicalName(q.Name)]
	if !ok {
		return nil
	}
	q.Name = raw
	return wireRecords(s.zone.Records(q))
}

// wireName returns name as miekg/dns reads it off the wire.
func wireName(name string) string {
	m := &dns.Msg{Question: []dns.Question{{Name: name, Qtype: dns.TypeA, Qclass: dns.ClassINET}}}
	b, err := m.Pack()
	if err != nil || m.Unpack(b) != nil || len(m.Question) != 1 {
		return name
	}
	return m.Question[0].Name
}

// wireRecords round-trips records through the wire format.
func wireRecords(recs []dns.RR) []dns.RR {
	if len(recs) == 0 {
		return recs
	}
	m := &dns.Msg{Answer: recs}
	b, err := m.Pack()
	if err != nil {
		return recs
	}
	var out dns.Msg
	if out.Unpack(b) != nil {
		return recs
	}
	return out.Answer
}
