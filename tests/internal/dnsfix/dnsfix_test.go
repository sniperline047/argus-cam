package dnsfix_test

import (
	"testing"

	"argus/internal/dnsfix"
)

func TestPickDNSServer(t *testing.T) {
	two := []string{"192.168.1.201", "1.1.1.1"}
	for address, want := range map[string]string{
		"127.0.0.1:53": "192.168.1.201",
		"[::1]:53":     "1.1.1.1",
	} {
		if got := dnsfix.PickServer(two, address); got != want {
			t.Errorf("lookup aimed at %s goes to %s, want %s", address, got, want)
		}
	}
	if got := dnsfix.PickServer([]string{"192.168.1.201"}, "[::1]:53"); got != "192.168.1.201" {
		t.Errorf("with one server the backup lookup goes to %s, want that server", got)
	}
}
