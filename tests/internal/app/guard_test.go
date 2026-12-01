package app_test

import (
	"testing"

	"argus/internal/app"
	"argus/internal/config"
)

func TestHomeGuardFollowsTheSettings(t *testing.T) {
	guard, err := app.HomeGuard(&config.Config{HomeGatewayIP: "192.0.2.1", HomeGatewayMAC: "02:00:00:00:00:01"})
	if err != nil || !guard.Enabled() {
		t.Errorf("a home router with its hardware address: enabled %v, %v", guard != nil && guard.Enabled(), err)
	}
	guard, err = app.HomeGuard(&config.Config{HomeCheckOff: true, HomeGatewayIP: "192.0.2.1"})
	if err != nil || guard.Enabled() || !guard.AtHome() {
		t.Errorf("the check switched off on purpose, with the router's address kept: %v", err)
	}
	guard, err = app.HomeGuard(&config.Config{})
	if err != nil || guard.Enabled() {
		t.Errorf("no home router named, remote access off: %v", err)
	}
	if _, err := app.HomeGuard(&config.Config{HomeGatewayIP: "192.0.2.1"}); err == nil {
		t.Error("a router address without its hardware address, and no word that the check is off, was accepted")
	}
}
