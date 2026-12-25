//go:build !linux

package agent

import "net/netip"

func platformRouteDevice(netip.Addr) (string, error) { return "", errRouteNotFound }
