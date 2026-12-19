// Copyright Contributors to the kubeadp project

package server

import (
	"net"
	"net/http"
	"strings"
)

// parseTrustedProxyCIDRs parses CIDR strings (or bare IP addresses) into *net.IPNet entries.
func parseTrustedProxyCIDRs(cidrs []string) []*net.IPNet {
	var nets []*net.IPNet
	for _, raw := range cidrs {
		raw = strings.TrimSpace(raw)
		if raw == "" {
			continue
		}
		if _, network, err := net.ParseCIDR(raw); err == nil {
			nets = append(nets, network)
			continue
		}
		if ip := net.ParseIP(raw); ip != nil {
			bits := 128
			if ip4 := ip.To4(); ip4 != nil {
				ip = ip4
				bits = 32
			}
			nets = append(nets, &net.IPNet{IP: ip, Mask: net.CIDRMask(bits, bits)})
		}
	}
	return nets
}

func isTrustedProxy(ip net.IP, trusted []*net.IPNet) bool {
	if ip == nil || len(trusted) == 0 {
		return false
	}
	for _, n := range trusted {
		if n.Contains(ip) {
			return true
		}
	}
	return false
}

// trustedRealIPMiddleware replaces chi's RealIP middleware with a trusted-proxy-aware
// extractor. When trustedCIDRs is empty or the direct peer (r.RemoteAddr) is not in
// trustedCIDRs, forwarded headers are ignored completely. When the peer is a trusted
// proxy, X-Forwarded-For is walked from right to left and the first untrusted IP is
// used. True-Client-IP and X-Real-IP are never trusted.
func trustedRealIPMiddleware(trusted []*net.IPNet) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if len(trusted) > 0 {
				host := r.RemoteAddr
				if h, _, err := net.SplitHostPort(r.RemoteAddr); err == nil {
					host = h
				}
				if peerIP := net.ParseIP(host); isTrustedProxy(peerIP, trusted) {
					if xff := strings.Join(r.Header.Values("X-Forwarded-For"), ","); xff != "" {
						parts := strings.Split(xff, ",")
						for i := len(parts) - 1; i >= 0; i-- {
							candidate := strings.TrimSpace(parts[i])
							ip := net.ParseIP(candidate)
							if ip == nil {
								break
							}
							if !isTrustedProxy(ip, trusted) {
								r.RemoteAddr = candidate
								break
							}
						}
					}
				}
			}
			next.ServeHTTP(w, r)
		})
	}
}
