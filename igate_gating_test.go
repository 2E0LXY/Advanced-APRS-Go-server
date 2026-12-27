package main

import (
	"bufio"
	"fmt"
	"net"
	"strings"
	"testing"
	"time"
)

func TestIsGatedPacket(t *testing.T) {
	const igate = "G4XYZ-10"
	tests := []struct {
		name, packet string
		want         bool
	}{
		{"two-way iGate", "M0ABC-9>APRS,WIDE1-1,qAR,G4XYZ-10:!5342.10N/00130.50W>", true},
		{"receive-only iGate", "M0ABC-9>APRS,GB7XX*,WIDE2-1,qAO,G4XYZ-10:>status", true},
		{"no digipeater", "M0ABC>APRS,qAR,G4XYZ-10:>status", true},
		{"payload with colons", "M0ABC>APRS,qAR,G4XYZ-10::G1QRS    :hello:{12", true},
		{"login case", "M0ABC>APRS,qAR,g4xyz-10:>status", true},
		{"third party from RF", "M0ABC>APRS,qAR,G4XYZ-10:}G1QRS>APRS,WIDE1-1*:>status", true},
		{"no q construct", "M0ABC>APRS,WIDE1-1:>status", false},
		{"another iGate's call", "M0ABC>APRS,qAR,G4XYZ-11:>status", false},
		{"server q construct", "M0ABC>APRS,qAC,G4XYZ-10:>status", false},
		{"not at the end", "M0ABC>APRS,qAR,G4XYZ-10,WIDE1-1:>status", false},
		{"two q constructs", "M0ABC>APRS,qAR,M0DEF,qAR,G4XYZ-10:>status", false},
		{"from the internet", "M0ABC>APRS,TCPIP*,qAR,G4XYZ-10:>status", false},
		{"not to be gated", "M0ABC>APRS,NOGATE,qAR,G4XYZ-10:>status", false},
		{"radio only", "M0ABC>APRS,RFONLY,qAR,G4XYZ-10:>status", false},
		{"third party from the internet", "M0ABC>APRS,qAR,G4XYZ-10:}G1QRS>APRS,TCPIP,M0ABC*:>status", false},
		{"bad source", "M0 ABC>APRS,qAR,G4XYZ-10:>status", false},
		{"no payload", "M0ABC>APRS,qAR,G4XYZ-10:", false},
		{"no header", ">status", false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := isGatedPacket(tt.packet, igate); got != tt.want {
				t.Fatalf("isGatedPacket(%q) = %v, want %v", tt.packet, got, tt.want)
			}
		})
	}
	if isGatedPacket("M0ABC>APRS,qAR,:>status", "") {
		t.Fatal("a client without a callsign must not gate")
	}
}

// An iGate's connection to port 14580: what reaches the server's queues.
func TestTCPClientGatesOtherStations(t *testing.T) {
	send := func(t *testing.T, pass string, lines ...string) []string {
		t.Helper()
		server, client := net.Pipe()
		done := make(chan struct{})
		go func() { handleTCPClient(server); close(done) }()
		_ = client.SetDeadline(time.Now().Add(5 * time.Second))
		in := bufio.NewReader(client)
		if _, err := in.ReadString('\n'); err != nil {
			t.Fatal(err)
		}
		fmt.Fprintf(client, "user G4XYZ-10 pass %s vers test 1\r\n", pass)
		if _, err := in.ReadString('\n'); err != nil {
			t.Fatal(err)
		}
		for _, l := range lines {
			fmt.Fprintf(client, "%s\r\n", l)
		}
		client.Close()
		<-done
		var got []string
		for {
			select {
			case p := <-upstreamOut:
				<-broadcast
				got = append(got, p)
			default:
				return got
			}
		}
	}
	// The server looks up stored messages shortly after a login
	memberStoreMu.Lock()
	if memberStore == nil {
		memberStore = &MemberStore{}
	}
	memberStoreMu.Unlock()
	// The duplicate cache is shared: start clean so that the test can be repeated
	dupesMu.Lock()
	clear(dupes)
	dupesMu.Unlock()
	gated := "M0ABC-9>APRS,WIDE1-1,qAR,G4XYZ-10:>gated %s"
	pass := fmt.Sprint(calcAPRSPasscode("G4XYZ"))

	got := send(t, pass, fmt.Sprintf(gated, "one"), "G4XYZ-10>APRS:>own", "M0ABC-9>APRS,WIDE1-1:>spoofed", fmt.Sprintf(gated, "one"))
	if len(got) != 2 || got[0] != fmt.Sprintf(gated, "one") || !strings.HasPrefix(got[1], "G4XYZ-10>APRS,qAC,") {
		t.Fatalf("forwarded %q", got)
	}
	if got := send(t, "-1", fmt.Sprintf(gated, "two")); len(got) != 0 {
		t.Fatalf("an unverified client gated %q", got)
	}
}
