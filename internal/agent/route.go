package agent

import (
	"bufio"
	"encoding/hex"
	"errors"
	"io"
	"math/bits"
	"strconv"
	"strings"
)

var errRouteNotFound = errors.New("no matching route")

// lookupRoute reports the egress interface for ip in the kernel's main routing
// table. Tests may replace it.
var lookupRoute = platformRouteDevice

// pickRoute4 selects the longest-prefix IPv4 route, breaking ties by metric
// and then preferring utun. The input is /proc/net/route.
func pickRoute4(r io.Reader, ip [4]byte) (string, error) {
	bestPrefix, bestDev := -1, ""
	bestMetric := ^uint64(0)
	sc := bufio.NewScanner(r)
	for sc.Scan() {
		fields := strings.Fields(sc.Text())
		if len(fields) < 8 {
			continue
		}
		flags, err := strconv.ParseUint(fields[3], 16, 32)
		if err != nil || flags&0x1 == 0 { // RTF_UP
			continue
		}
		dest, err := routeHex4(fields[1])
		if err != nil {
			continue
		}
		mask, err := routeHex4(fields[7])
		if err != nil {
			continue
		}
		metric, err := strconv.ParseUint(fields[6], 10, 64)
		if err != nil {
			continue
		}
		prefix := 0
		matched := true
		for i := range 4 {
			if ip[i]&mask[i] != dest[i]&mask[i] {
				matched = false
				break
			}
			prefix += bits.OnesCount8(mask[i])
		}
		if !matched {
			continue
		}
		dev := fields[0]
		if prefix > bestPrefix || (prefix == bestPrefix && metric < bestMetric) || (prefix == bestPrefix && metric == bestMetric && dev == "utun") {
			bestPrefix, bestMetric, bestDev = prefix, metric, dev
		}
	}
	if bestPrefix < 0 {
		return "", errRouteNotFound
	}
	return bestDev, nil
}

// routeHex4 decodes the little-endian hex IPv4 format used by /proc/net/route
// into network byte order.
func routeHex4(s string) ([4]byte, error) {
	var out [4]byte
	b, err := hex.DecodeString(s)
	if err != nil || len(b) != 4 {
		return out, errRouteNotFound
	}
	return [4]byte{b[3], b[2], b[1], b[0]}, nil
}

// pickRoute6 selects the longest-prefix IPv6 route, breaking ties by metric
// and then preferring utun. The input is /proc/net/ipv6_route.
func pickRoute6(r io.Reader, ip [16]byte) (string, error) {
	bestPrefix, bestDev := -1, ""
	bestMetric := ^uint64(0)
	sc := bufio.NewScanner(r)
	for sc.Scan() {
		fields := strings.Fields(sc.Text())
		if len(fields) < 10 {
			continue
		}
		flags, err := strconv.ParseUint(fields[8], 16, 32)
		if err != nil || flags&0x1 == 0 { // RTF_UP
			continue
		}
		dest, err := routeHex16(fields[0])
		if err != nil {
			continue
		}
		plen, err := strconv.ParseUint(fields[1], 16, 8)
		if err != nil || plen > 128 {
			continue
		}
		metric, err := strconv.ParseUint(fields[5], 16, 64)
		if err != nil {
			continue
		}
		prefix := int(plen)
		matched := true
		for i := range 16 {
			if prefix == 0 {
				break
			}
			shift := 8
			if prefix < 8 {
				shift = prefix
			}
			mask := byte(0xff << (8 - shift))
			if prefix >= 8 {
				mask = 0xff
			}
			if ip[i]&mask != dest[i]&mask {
				matched = false
				break
			}
			prefix -= shift
		}
		if !matched {
			continue
		}
		dev := fields[9]
		if int(plen) > bestPrefix || (int(plen) == bestPrefix && metric < bestMetric) || (int(plen) == bestPrefix && metric == bestMetric && dev == "utun") {
			bestPrefix, bestMetric, bestDev = int(plen), metric, dev
		}
	}
	if bestPrefix < 0 {
		return "", errRouteNotFound
	}
	return bestDev, nil
}

func routeHex16(s string) ([16]byte, error) {
	var out [16]byte
	b, err := hex.DecodeString(s)
	if err != nil || len(b) != 16 {
		return out, errRouteNotFound
	}
	copy(out[:], b)
	return out, nil
}
