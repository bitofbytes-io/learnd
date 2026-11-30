package config

import (
	"fmt"
	"net"
	"strconv"
	"strings"
)

// validateMetricsAddr checks host:port shape and the port range. The host is
// left to net.Listen, whose failure at listener startup is logged and nonfatal.
func validateMetricsAddr(addr string) (string, error) {
	addr = strings.TrimSpace(addr)
	if strings.EqualFold(addr, "off") {
		return "off", nil
	}
	_, port, err := net.SplitHostPort(addr)
	if err != nil {
		return "", fmt.Errorf("METRICS_ADDR must be host:port or off")
	}
	if _, err := strconv.ParseUint(port, 10, 16); err != nil {
		return "", fmt.Errorf("METRICS_ADDR port must be numeric (0-65535)")
	}
	return addr, nil
}
