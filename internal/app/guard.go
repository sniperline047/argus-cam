package app

import (
	"argus/internal/config"
	"argus/internal/netguard"
)

// HomeGuard builds the home-network check from the settings. With HOME_NETWORK_CHECK=off the check is off even when
// the home router's address is still set for its other uses.
func HomeGuard(cfg *config.Config) (*netguard.Guard, error) {
	if cfg.HomeCheckOff {
		return netguard.New("", "")
	}
	return netguard.New(cfg.HomeGatewayIP, cfg.HomeGatewayMAC)
}
