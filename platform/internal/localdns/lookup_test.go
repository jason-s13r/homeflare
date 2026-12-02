package localdns

import (
	"context"
	"encoding/binary"
	"net"
	"strconv"
	"strings"
	"testing"
)

// serveDNS answers every A question with ip, over UDP, until the conn closes.
func serveDNS(t *testing.T, ip string) int {
	t.Helper()
	pc, err := net.ListenPacket("udp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { pc.Close() })
	go func() {
		buf := make([]byte, 512)
		for {
			n, addr, err := pc.ReadFrom(buf)
			if err != nil {
				return
			}
			q := buf[:n]
			// The question ends after the name's zero label and 4 bytes.
			end := 12
			for end < n && q[end] != 0 {
				end += int(q[end]) + 1
			}
			end += 5
			qtype := binary.BigEndian.Uint16(q[end-4:])
			resp := append([]byte{}, q[:end]...)
			resp[2], resp[3] = 0x81, 0x80 // response, recursion desired+available
			if qtype == 1 {
				binary.BigEndian.PutUint16(resp[6:], 1) // one answer
				resp = append(resp, 0xc0, 12, 0, 1, 0, 1, 0, 0, 0, 60, 0, 4)
				resp = append(resp, net.ParseIP(ip).To4()...)
			}
			_, _ = pc.WriteTo(resp, addr)
		}
	}()
	return pc.LocalAddr().(*net.UDPAddr).Port
}

func TestLookupAsksEachNetwork(t *testing.T) {
	lan, ts := serveDNS(t, "192.168.50.189"), serveDNS(t, "100.79.106.64")
	s := &Service{LookupHost: "127.0.0.1", Networks: []Network{
		{LAN, "192.168.50.189", lan}, {Tailnet, "100.79.106.64", ts}, {"off", "", 0},
	}}
	got := s.Lookup(context.Background(), "dash.homeflare.1j.nz", "A")
	if len(got) != 2 || got[0].Network != LAN || strings.Join(got[0].Answers, ",") != "192.168.50.189" ||
		strings.Join(got[1].Answers, ",") != "100.79.106.64" || got[0].Error != "" {
		t.Fatalf("%+v", got)
	}
	if !strings.Contains(got[0].Server, ":"+strconv.Itoa(lan)) && !strings.Contains(got[0].Server, "port "+strconv.Itoa(lan)) {
		t.Fatalf("server: %s", got[0].Server)
	}
	if got := s.Lookup(context.Background(), "dash.homeflare.1j.nz", "AAAA"); got[0].Error == "" || len(got[0].Answers) != 0 {
		t.Fatalf("AAAA: %+v", got)
	}
}
