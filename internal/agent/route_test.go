package agent

import (
	"errors"
	"net/netip"
	"strings"
	"testing"
)

const sampleRoute4 = `Iface	Destination	Gateway 	Flags	RefCnt	Use	Metric	Mask		MTU	Window	IRTT
eth0	00000000	0194A8C0	0003	0	0	0	00000000	0	0	0
utun	E70A640A	00000000	0005	0	0	0	FFFFFFFF	0	0	0
utun	0007870A	00000000	0001	0	0	0	00FFFFFF	0	0	0
eth0	588A740E	0194A8C0	0007	0	0	0	FFFFFFFF	0	0	0
utun	0000641E	00000000	0001	0	0	0	0000FCFF	0	0	0
eth0	5DD51978	0194A8C0	0007	0	0	0	FFFFFFFF	0	0	0
eth0	0094A8C0	00000000	0001	0	0	0	00FFFFFF	0	0	0
`

const sampleRoute6 = `fe800000000000000000000000000000 40 00000000000000000000000000000000 00 00000000000000000000000000000000 00000100 00000001 00000000 00000001     utun
00000000000000000000000000000000 00 00000000000000000000000000000000 00 00000000000000000000000000000000 ffffffff 00000001 00000000 00200200       lo
00000000000000000000000000000001 80 00000000000000000000000000000000 00 00000000000000000000000000000000 00000000 00000004 00000000 80200001       lo
fe80000000000000fbcef8cd041d7825 80 00000000000000000000000000000000 00 00000000000000000000000000000000 00000000 00000002 00000000 80200001     utun
ff000000000000000000000000000000 08 00000000000000000000000000000000 00 00000000000000000000000000000000 00000100 00000002 00000000 00000001     utun
00000000000000000000000000000000 00 00000000000000000000000000000000 00 00000000000000000000000000000000 ffffffff 00000001 00000000 00200200       lo
`

func TestPickRoute4(t *testing.T) {
	for _, tc := range []struct {
		ip   string
		want string
	}{
		{"10.135.7.5", "utun"},
		{"30.100.1.2", "utun"},
		{"10.100.10.231", "utun"},
		{"34.117.59.81", "eth0"},
		{"172.16.17.15", "eth0"},
		{"14.116.138.88", "eth0"},
	} {
		dev, err := pickRoute4(strings.NewReader(sampleRoute4), netip.MustParseAddr(tc.ip).As4())
		if err != nil || dev != tc.want {
			t.Fatalf("%s: dev=%q err=%v, want %q", tc.ip, dev, err, tc.want)
		}
	}
}

func TestPickRoute6(t *testing.T) {
	for _, tc := range []struct {
		ip   string
		want string
	}{
		{"fe80::1", "utun"},
		{"::1", "lo"},
	} {
		dev, err := pickRoute6(strings.NewReader(sampleRoute6), netip.MustParseAddr(tc.ip).As16())
		if err != nil || dev != tc.want {
			t.Fatalf("%s: dev=%q err=%v, want %q", tc.ip, dev, err, tc.want)
		}
	}
	// The sample has no UP default route, so an unmatched address has no route.
	if _, err := pickRoute6(strings.NewReader(sampleRoute6), netip.MustParseAddr("2001:db8::1").As16()); !errors.Is(err, errRouteNotFound) {
		t.Fatalf("want errRouteNotFound, got %v", err)
	}
}

func TestSplitTargets(t *testing.T) {
	orig := lookupRoute
	t.Cleanup(func() { lookupRoute = orig })
	lookupRoute = func(ip netip.Addr) (string, error) {
		switch ip.String() {
		case "10.135.7.5":
			return "utun", nil
		case "192.168.1.1":
			return "", errRouteNotFound
		default:
			return "eth0", nil
		}
	}
	ips := []netip.Addr{
		netip.MustParseAddr("34.117.59.81"),
		netip.MustParseAddr("10.135.7.5"),
		netip.MustParseAddr("::ffff:8.8.8.8"),
		netip.MustParseAddr("192.168.1.1"),
		netip.MustParseAddr("127.0.0.1"),
	}
	tunnel, direct := splitTargets(ips)
	if len(tunnel) != 2 || tunnel[0].String() != "10.135.7.5" || tunnel[1].String() != "192.168.1.1" {
		t.Fatalf("tunnel=%v", tunnel)
	}
	if len(direct) != 2 || direct[0].String() != "34.117.59.81" || direct[1].String() != "8.8.8.8" {
		t.Fatalf("direct=%v", direct)
	}
}
