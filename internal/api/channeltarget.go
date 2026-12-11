package api

import (
	"context"
	"errors"
	"net"
	"net/url"
	"time"
)

// allowLocalTestTargets lets a test send to a new channel reach this
// machine. Only tests set it: their fake channels listen on 127.0.0.1.
var allowLocalTestTargets = false

// lookupHost resolves a channel's host name (replaced in tests).
var lookupHost = net.DefaultResolver.LookupIPAddr

var errLocalTarget = errors.New("that address is on this machine or a link-local network: alerts can't be tested there")

// localTarget reports addresses a test send must not reach: loopback,
// link-local (which includes cloud metadata at 169.254.169.254) and
// unspecified ones (0.0.0.0/8 reaches this machine on Linux).
func localTarget(ip net.IP) bool {
	if ip4 := ip.To4(); ip4 != nil && ip4[0] == 0 {
		return true
	}
	return ip.IsLoopback() || ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast() || ip.IsUnspecified()
}

// checkTestTarget refuses a test send to a new channel whose host is, or
// resolves to, a local address, so the test button can't be used to probe
// services on the hub itself. A saved channel may still point at this
// machine (an ntfy server next to the hub): adding or changing one needs a
// fresh sign-in.
func checkTestTarget(ctx context.Context, rawURL string) error {
	if allowLocalTestTargets {
		return nil
	}
	u, err := url.Parse(rawURL)
	if err != nil || u.Hostname() == "" {
		return errors.New("enter the address as an http:// or https:// URL")
	}
	host := u.Hostname()
	if ip := net.ParseIP(host); ip != nil {
		if localTarget(ip) {
			return errLocalTarget
		}
		return nil
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	addrs, err := lookupHost(ctx, host)
	if err != nil {
		return errors.New("couldn't find " + host + ": check the address")
	}
	for _, a := range addrs {
		if localTarget(a.IP) {
			return errLocalTarget
		}
	}
	return nil
}
