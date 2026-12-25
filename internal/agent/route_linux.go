//go:build linux

package agent

import (
	"net/netip"
	"os"
)

func platformRouteDevice(ip netip.Addr) (string, error) {
	ip = ip.Unmap()
	if ip.Is4() {
		f, err := os.Open("/proc/net/route")
		if err != nil {
			return "", err
		}
		defer f.Close()
		return pickRoute4(f, ip.As4())
	}
	f, err := os.Open("/proc/net/ipv6_route")
	if err != nil {
		return "", err
	}
	defer f.Close()
	return pickRoute6(f, ip.As16())
}
