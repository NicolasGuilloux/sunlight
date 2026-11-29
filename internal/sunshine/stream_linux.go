package sunshine

import (
	"bufio"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

// procNet is /proc/net; tests point it to fake tables. The tables show the
// sockets of our network namespace (the host's with host networking).
var procNet = "/proc/net"

func platformSockets() (socketTable, error) {
	t := socketTable{udp: map[int]bool{}, listen: map[int]bool{}, established: map[int]bool{}}
	read := 0
	for _, name := range []string{"udp", "udp6", "tcp", "tcp6"} {
		f, err := os.Open(filepath.Join(procNet, name))
		if err != nil {
			continue
		}
		read++
		sc := bufio.NewScanner(f)
		sc.Scan() // header
		for sc.Scan() {
			// sl local_address rem_address st ...; local_address is HEXIP:HEXPORT.
			fields := strings.Fields(sc.Text())
			if len(fields) < 4 {
				continue
			}
			i := strings.LastIndexByte(fields[1], ':')
			port, err := strconv.ParseUint(fields[1][i+1:], 16, 16)
			if i < 0 || err != nil {
				continue
			}
			switch {
			case strings.HasPrefix(name, "udp"):
				t.udp[int(port)] = true
			case fields[3] == "0A": // TCP_LISTEN
				t.listen[int(port)] = true
			case fields[3] == "01": // TCP_ESTABLISHED
				t.established[int(port)] = true
			}
		}
		f.Close()
	}
	if read == 0 {
		return t, errors.New("no readable socket table in " + procNet)
	}
	return t, nil
}
