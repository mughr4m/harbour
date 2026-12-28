// SPDX-FileCopyrightText: 2026 Ahmed Mughram
// SPDX-License-Identifier: GPL-3.0-only

package gate

import (
	"net"
	"net/netip"
)

// notPublic lists the special ranges of the IANA registries that the standard
// library does not already name. Some of them hide an IPv4 address inside an
// IPv6 address, which could lead back to a private one.
var notPublic = prefixes(
	"0.0.0.0/8", "100.64.0.0/10", "192.0.0.0/24", "192.0.2.0/24", "192.88.99.0/24", "198.18.0.0/15",
	"198.51.100.0/24", "203.0.113.0/24", "240.0.0.0/4",
	"::/96", "64:ff9b::/96", "64:ff9b:1::/48", "100::/64", "2001::/23", "2001:db8::/32", "2002::/16",
	"3fff::/20", "5f00::/16", "fec0::/10",
)

func prefixes(texts ...string) []netip.Prefix {
	list := make([]netip.Prefix, len(texts))
	for i, text := range texts {
		list[i] = netip.MustParsePrefix(text)
	}
	return list
}

// isPublic reports whether an address is on the open internet. This computer,
// its networks and every special range are not.
func isPublic(address netip.Addr) bool {
	if address.Zone() != "" {
		return false
	}
	address = address.Unmap()
	if !address.IsGlobalUnicast() || address.IsPrivate() {
		return false
	}
	for _, prefix := range notPublic {
		if prefix.Contains(address) {
			return false
		}
	}
	// Devices at home can have public IPv6 addresses. They share a network with
	// this computer, so its own networks are refused as well.
	own, err := net.InterfaceAddrs()
	if err != nil {
		return false
	}
	for _, item := range own {
		if network, ok := item.(*net.IPNet); ok && network.Contains(net.IP(address.AsSlice())) {
			return false
		}
	}
	return true
}
