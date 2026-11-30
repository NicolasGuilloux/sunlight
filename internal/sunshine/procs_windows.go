package sunshine

import (
	"encoding/binary"
	"fmt"
	"unsafe"

	"golang.org/x/sys/windows"
)

const tcpTableOwnerPIDListener = 3 // TCP_TABLE_OWNER_PID_LISTENER

// sunshineChildren lists the processes started by the process listening on
// Sunshine's HTTP port (the apps Sunshine runs).
func sunshineChildren(port int) ([]string, error) {
	// MIB_TCPROW_OWNER_PID: state, localAddr, localPort, remoteAddr,
	// remotePort, owningPid (6 DWORDs).
	buf, err := ipTable(getExtendedTcpTable, windows.AF_INET, tcpTableOwnerPIDListener)
	if err != nil {
		return nil, err
	}
	pid := uint32(0)
	for _, row := range rows(buf, 24) {
		if netPort(row[8:]) == port {
			pid = binary.LittleEndian.Uint32(row[20:])
		}
	}
	if pid == 0 {
		return nil, nil
	}
	snap, err := windows.CreateToolhelp32Snapshot(windows.TH32CS_SNAPPROCESS, 0)
	if err != nil {
		return nil, fmt.Errorf("process list: %w", err)
	}
	defer windows.CloseHandle(snap)
	var e windows.ProcessEntry32
	e.Size = uint32(unsafe.Sizeof(e))
	var out []string
	for err = windows.Process32First(snap, &e); err == nil; err = windows.Process32Next(snap, &e) {
		if e.ParentProcessID == pid && e.ProcessID != pid {
			out = append(out, windows.UTF16ToString(e.ExeFile[:]))
		}
	}
	return out, nil
}
