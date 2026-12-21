package main

import "testing"

func TestHostsRoundTrip(t *testing.T) {
	for _, base := range []string{"", "127.0.0.1 localhost\r\n\r\n", hostsLine + "\n", markBegin + "\n# custom\n" + markEnd + "\n", "10.0.0.2 cmcraft.su\n"} {
		added := editHosts(base, true)
		if !managedBlock.MatchString(added) || editHosts(added, true) != added {
			t.Fatalf("bad insertion %q", added)
		}
		if got := editHosts(added, false); got != base || editHosts(got, false) != base {
			t.Fatalf("changed other lines %q -> %q", base, got)
		}
	}
}
func TestKeepUnmanagedLines(t *testing.T) {
	block := markBegin + "\r\n" + hostsLine + "\r\n" + markEnd + "\r\n"
	other := "127.0.0.1 localhost\n" + markBegin + "\n# custom\n"
	if got := editHosts(other+block+block+"# end", false); got != other+"# end" {
		t.Fatal(got)
	}
}
