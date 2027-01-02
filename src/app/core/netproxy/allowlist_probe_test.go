package netproxy

import (
	"net/netip"
	"testing"
)

func TestValidateProbeTarget_FailClosed(t *testing.T) {
	allowed := []netip.Prefix{
		netip.MustParsePrefix("192.168.10.0/24"),
		netip.MustParsePrefix("10.20.0.0/16"),
	}
	allowedWithCgnat := append(append([]netip.Prefix(nil), allowed...), netip.MustParsePrefix("100.64.1.0/24"))

	cases := []struct {
		name       string
		ip         string
		port       int
		subnets    []netip.Prefix
		allowCgnat bool
		wantErr    bool
	}{
		{"valid RFC1918 192.168", "192.168.10.50", 161, allowed, false, false},
		{"valid RFC1918 10.x", "10.20.30.40", 443, allowed, false, false},
		{"RFC1918 outside allowed subnet", "192.168.20.50", 161, allowed, false, true},
		{"empty subnets fail-closed", "192.168.10.50", 161, nil, false, true},
		{"block IMDS IPv4", "169.254.169.254", 80, allowed, false, true},
		{"block IMDS IPv6", "fd00:ec2::254", 80, allowed, false, true},
		{"block link-local IPv6", "fe80::1", 161, allowed, false, true},
		{"block loopback IPv4", "127.0.0.1", 161, allowed, false, true},
		{"block loopback IPv6", "::1", 161, allowed, false, true},
		{"block public IP 8.8.8.8", "8.8.8.8", 53, allowed, false, true},
		{"block public IP even with wide subnet", "8.8.8.8", 161, []netip.Prefix{netip.MustParsePrefix("0.0.0.0/0")}, true, true},
		{"block unspecified 0.0.0.0", "0.0.0.0", 161, allowed, false, true},
		{"block broadcast", "255.255.255.255", 161, allowed, false, true},
		{"block multicast", "224.0.0.1", 161, allowed, false, true},
		{"block IPv4-mapped loopback", "::ffff:127.0.0.1", 161, allowed, false, true},
		{"block IPv4-mapped IMDS", "::ffff:169.254.169.254", 80, allowed, false, true},
		{"allow IPv4-mapped RFC1918 inside subnet", "::ffff:192.168.10.5", 161, allowed, false, false},
		{"block CGNAT when allowCgnat=false", "100.64.1.10", 161, allowedWithCgnat, false, true},
		{"allow CGNAT when allowCgnat=true and in subnet", "100.64.1.10", 161, allowedWithCgnat, true, false},
		{"block CGNAT outside subnet even when allowCgnat=true", "100.64.2.10", 161, allowedWithCgnat, true, true},
		{"block invalid port 0", "192.168.10.50", 0, allowed, false, true},
		{"block invalid port 70000", "192.168.10.50", 70000, allowed, false, true},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			addr := netip.MustParseAddr(tc.ip)
			err := ValidateProbeTarget(addr, tc.port, tc.subnets, tc.allowCgnat)
			if (err != nil) != tc.wantErr {
				t.Fatalf("ValidateProbeTarget(%s:%d, allowCgnat=%v) err=%v, wantErr=%v",
					tc.ip, tc.port, tc.allowCgnat, err, tc.wantErr)
			}
		})
	}
}
