package mdns

import (
	"errors"
	"net"
	"runtime"
	"testing"
	"time"

	hmdns "github.com/hashicorp/mdns"
	"github.com/miekg/dns"
)

func testZone(t *testing.T) *hmdns.MDNSService {
	t.Helper()
	z, err := hmdns.NewMDNSService("Test PC", ServiceType, "local.", "testhost.local.", 47900,
		[]net.IP{net.ParseIP("192.168.1.10"), net.ParseIP("fd00::10")}, []string{"api=2", "id=abc"})
	if err != nil {
		t.Fatal(err)
	}
	return z
}

func query(t *testing.T, id uint16, name string, qtype uint16, unicast bool, known ...dns.RR) []byte {
	t.Helper()
	m := new(dns.Msg)
	m.Id = id
	m.RecursionDesired = false
	class := uint16(dns.ClassINET)
	if unicast {
		class |= qClassUnicast
	}
	m.Question = []dns.Question{{Name: name, Qtype: qtype, Qclass: class}}
	m.Answer = known
	b, err := m.Pack()
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func types(m *dns.Msg) map[uint16]int {
	out := map[uint16]int{}
	for _, rr := range m.Answer {
		out[rr.Header().Rrtype]++
	}
	return out
}

func TestAnswerMulticastBrowse(t *testing.T) {
	r := newResponder(newZoneSource(testZone(t)), Port, nil)
	mc, uc := r.answer(query(t, 7, "_moonshine._tcp.local.", dns.TypePTR, false), true)
	if uc != nil || mc == nil {
		t.Fatalf("mc=%v uc=%v", mc, uc)
	}
	got := types(mc)
	for _, want := range []uint16{dns.TypePTR, dns.TypeSRV, dns.TypeTXT, dns.TypeA, dns.TypeAAAA} {
		if got[want] != 1 {
			t.Errorf("type %s: %d records, want 1 (%v)", dns.TypeToString[want], got[want], mc.Answer)
		}
	}
	if mc.Id != 0 || !mc.Response || !mc.Authoritative || len(mc.Question) != 0 {
		t.Errorf("header: %+v", mc.MsgHdr)
	}
	for _, rr := range mc.Answer {
		if srv, ok := rr.(*dns.SRV); ok && (srv.Port != 47900 || srv.Target != "testhost.local.") {
			t.Errorf("srv = %v", srv)
		}
	}
}

func TestAnswerUnicastBit(t *testing.T) {
	r := newResponder(newZoneSource(testZone(t)), Port, nil)
	mc, uc := r.answer(query(t, 9, "Test PC._moonshine._tcp.local.", dns.TypeSRV, true), true)
	if mc != nil || uc == nil {
		t.Fatalf("mc=%v uc=%v", mc, uc)
	}
	if types(uc)[dns.TypeSRV] != 1 {
		t.Errorf("answers = %v", uc.Answer)
	}
}

func TestAnswerLegacyUnicast(t *testing.T) {
	r := newResponder(newZoneSource(testZone(t)), Port, nil)
	mc, uc := r.answer(query(t, 4242, "testhost.local.", dns.TypeA, false), false)
	if mc != nil || uc == nil {
		t.Fatalf("mc=%v uc=%v", mc, uc)
	}
	if uc.Id != 4242 || len(uc.Question) != 1 || uc.Question[0].Name != "testhost.local." {
		t.Errorf("legacy reply must echo id and question: %+v %v", uc.MsgHdr, uc.Question)
	}
	if len(uc.Answer) != 1 || uc.Answer[0].(*dns.A).A.String() != "192.168.1.10" || uc.Answer[0].Header().Ttl > legacyTTL {
		t.Errorf("answers = %v", uc.Answer)
	}
}

func TestAnswerIgnores(t *testing.T) {
	r := newResponder(newZoneSource(testZone(t)), Port, nil)
	if mc, uc := r.answer(query(t, 1, "_other._tcp.local.", dns.TypePTR, false), true); mc != nil || uc != nil {
		t.Errorf("unrelated name answered: %v %v", mc, uc)
	}
	resp := new(dns.Msg)
	resp.Response = true
	resp.Question = []dns.Question{{Name: "_moonshine._tcp.local.", Qtype: dns.TypePTR, Qclass: dns.ClassINET}}
	b, _ := resp.Pack()
	if mc, uc := r.answer(b, true); mc != nil || uc != nil {
		t.Errorf("response packet answered")
	}
	if mc, uc := r.answer([]byte{1, 2, 3}, true); mc != nil || uc != nil {
		t.Errorf("garbage answered")
	}
}

func TestAnswerKnownAnswerSuppression(t *testing.T) {
	r := newResponder(newZoneSource(testZone(t)), Port, nil)
	known := &dns.PTR{Hdr: dns.RR_Header{Name: "_moonshine._tcp.local.", Rrtype: dns.TypePTR, Class: dns.ClassINET, Ttl: 120},
		Ptr: "Test PC._moonshine._tcp.local."}
	mc, _ := r.answer(query(t, 0, "_moonshine._tcp.local.", dns.TypePTR, false, known), true)
	if mc != nil && types(mc)[dns.TypePTR] != 0 {
		t.Errorf("known PTR answered again: %v", mc.Answer)
	}
}

func TestAnnouncementAndGoodbye(t *testing.T) {
	z := testZone(t)
	r := newResponder(newZoneSource(z), Port, []dns.Question{{Name: "_moonshine._tcp.local.", Qtype: dns.TypePTR, Qclass: dns.ClassINET}})
	if m := r.announcement(false); m == nil || types(m)[dns.TypePTR] != 1 || m.Answer[0].Header().Ttl == 0 {
		t.Fatalf("announcement = %v", m)
	}
	m := r.announcement(true)
	for _, rr := range m.Answer {
		if rr.Header().Ttl != 0 {
			t.Errorf("goodbye with ttl: %v", rr)
		}
	}
}

// Two responders (Sunlight and avahi/mDNSResponder) must be able to hold the
// same UDP port when both ask for it.
func TestListenReuseSharesPort(t *testing.T) {
	a, err := listenReuse("udp4", 0)
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	port := a.LocalAddr().(*net.UDPAddr).Port
	b, err := listenReuse("udp4", port)
	if err != nil {
		t.Fatalf("second bind on %d: %v", port, err)
	}
	b.Close()
}

// A responder that holds the port exclusively (avahi with
// disallow-other-stacks=yes) is reported as errAddrInUse.
func TestListenReuseExclusiveHolder(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("SO_REUSEADDR on Windows binds over a socket without SO_EXCLUSIVEADDRUSE")
	}
	x, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4zero})
	if err != nil {
		t.Fatal(err)
	}
	defer x.Close()
	_, err = listenReuse("udp4", x.LocalAddr().(*net.UDPAddr).Port)
	if !errors.Is(err, errAddrInUse) {
		t.Fatalf("err = %v, want errAddrInUse", err)
	}
}

// End to end over a socket: a legacy unicast query gets a unicast answer.
func TestResponderAnswersOverUDP(t *testing.T) {
	tmp, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4zero})
	if err != nil {
		t.Fatal(err)
	}
	port := tmp.LocalAddr().(*net.UDPAddr).Port
	tmp.Close()

	r := newResponder(newZoneSource(testZone(t)), port, nil)
	if err := r.open(nil); err != nil {
		t.Fatal(err)
	}
	r.start()
	defer r.stop()
	if r.v4 == nil {
		t.Fatalf("no ipv4 socket: %v", r.err4)
	}

	c, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	if _, err := c.WriteToUDP(query(t, 77, "Test PC._moonshine._tcp.local.", dns.TypeTXT, false),
		&net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: port}); err != nil {
		t.Fatal(err)
	}
	_ = c.SetReadDeadline(time.Now().Add(3 * time.Second))
	buf := make([]byte, 9000)
	n, _, err := c.ReadFromUDP(buf)
	if err != nil {
		t.Fatal(err)
	}
	var m dns.Msg
	if err := m.Unpack(buf[:n]); err != nil {
		t.Fatal(err)
	}
	if m.Id != 77 || len(m.Answer) != 1 {
		t.Fatalf("reply = %v", &m)
	}
	txt, ok := m.Answer[0].(*dns.TXT)
	if !ok || len(txt.Txt) != 2 || txt.Txt[0] != "api=2" {
		t.Fatalf("txt = %v", m.Answer[0])
	}
}

// Instance names with spaces, accents or another letter case still match.
func TestZoneSourceEscapedNames(t *testing.T) {
	z, err := hmdns.NewMDNSService("Salon d'Élise", ServiceType, "local.", "testhost.local.", 47900,
		[]net.IP{net.ParseIP("192.168.1.10")}, []string{"api=2"})
	if err != nil {
		t.Fatal(err)
	}
	r := newResponder(newZoneSource(z), Port, nil)
	ptr, _ := r.answer(query(t, 0, "_MOONSHINE._tcp.local.", dns.TypePTR, false), true)
	if ptr == nil {
		t.Fatal("no PTR answer")
	}
	instance := ptr.Answer[0].(*dns.PTR).Ptr // as a browser reads it off the wire
	mc, _ := r.answer(query(t, 0, instance, dns.TypeSRV, false), true)
	if mc == nil || types(mc)[dns.TypeSRV] != 1 {
		t.Fatalf("SRV for %q: %v", instance, mc)
	}
}

func TestAvahiTXT(t *testing.T) {
	got := avahiTXT([]string{"api=2", "fp=ab"})
	if len(got) != 2 || string(got[1]) != "fp=ab" {
		t.Fatalf("got %q", got)
	}
}

func TestNilAdvertiser(t *testing.T) {
	var a *Advertiser
	if a.Stop() != nil || a.LogAttrs() != nil {
		t.Fatal("nil advertiser")
	}
}
