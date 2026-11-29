package sunshine

import (
	"encoding/binary"
	"fmt"
	"unsafe"

	"golang.org/x/sys/windows"
)

var (
	iphlpapi            = windows.NewLazySystemDLL("iphlpapi.dll")
	getExtendedUdpTable = iphlpapi.NewProc("GetExtendedUdpTable")
	getExtendedTcpTable = iphlpapi.NewProc("GetExtendedTcpTable")
)

const (
	udpTableBasic   = 0 // UDP_TABLE_BASIC: MIB_UDPROW(_6) without owner
	tcpTableAll     = 4 // TCP_TABLE_BASIC_ALL: MIB_TCPROW, every state
	tcpStateListen  = 2
	tcpStateEstab   = 5
	errInsufficient = 122 // ERROR_INSUFFICIENT_BUFFER
)

// platformSockets reads the IPv4 and IPv6 UDP endpoints and the IPv4 TCP
// connections (Sunshine listens on both families).
func platformSockets() (socketTable, error) {
	t := socketTable{udp: map[int]bool{}, listen: map[int]bool{}, established: map[int]bool{}}
	// MIB_UDPROW: addr(4) port(4); MIB_UDP6ROW: addr(16) scope(4) port(4).
	for _, fam := range []struct {
		af              uint32
		rowSize, portAt int
	}{{windows.AF_INET, 8, 4}, {windows.AF_INET6, 24, 20}} {
		buf, err := ipTable(getExtendedUdpTable, fam.af, udpTableBasic)
		if err != nil {
			return t, err
		}
		for _, row := range rows(buf, fam.rowSize) {
			t.udp[netPort(row[fam.portAt:])] = true
		}
	}
	// MIB_TCPROW: state(4) localAddr(4) localPort(4) remoteAddr(4) remotePort(4).
	buf, err := ipTable(getExtendedTcpTable, windows.AF_INET, tcpTableAll)
	if err != nil {
		return t, err
	}
	for _, row := range rows(buf, 20) {
		switch binary.LittleEndian.Uint32(row) {
		case tcpStateListen:
			t.listen[netPort(row[8:])] = true
		case tcpStateEstab:
			t.established[netPort(row[8:])] = true
		}
	}
	return t, nil
}

// ipTable calls GetExtended{Udp,Tcp}Table(buf, &size, FALSE, af, class, 0).
func ipTable(proc *windows.LazyProc, af, class uint32) ([]byte, error) {
	size := uint32(16 * 1024)
	for range 4 {
		buf := make([]byte, size)
		r, _, _ := proc.Call(uintptr(unsafe.Pointer(&buf[0])), uintptr(unsafe.Pointer(&size)), 0, uintptr(af), uintptr(class), 0)
		switch r {
		case 0:
			return buf, nil
		case errInsufficient:
			continue
		default:
			return nil, fmt.Errorf("%s: error %d", proc.Name, r)
		}
	}
	return nil, fmt.Errorf("%s: table keeps growing", proc.Name)
}

// rows splits a table (DWORD count, then rows) into rows.
func rows(buf []byte, size int) [][]byte {
	if len(buf) < 4 {
		return nil
	}
	n := int(binary.LittleEndian.Uint32(buf))
	var out [][]byte
	for i := 0; i < n && 4+(i+1)*size <= len(buf); i++ {
		out = append(out, buf[4+i*size:4+(i+1)*size])
	}
	return out
}

// netPort reads a port stored in network byte order in a DWORD.
func netPort(b []byte) int { return int(b[0])<<8 | int(b[1]) }
