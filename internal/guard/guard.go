// Package guard decides where loadline may send load. Out of the box that
// is the loopback interface only; anything else has to be named.
package guard

import (
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"strings"
	"syscall"
)

// ErrRefused is wrapped by every refusal.
var ErrRefused = errors.New("target not allowed")

// Policy is the set of targets allowed besides loopback.
type Policy struct {
	names []string
	nets  []*net.IPNet
}

// New builds a policy from host names, addresses and CIDR ranges.
func New(allow []string) (*Policy, error) {
	p := &Policy{}
	for _, a := range allow {
		a = strings.ToLower(strings.TrimSpace(a))
		switch {
		case a == "":
			continue
		case a == "*" || a == "0.0.0.0/0" || a == "::/0":
			return nil, fmt.Errorf("allow %q: name the hosts you mean to load, not everything", a)
		case strings.Contains(a, "/"):
			_, n, err := net.ParseCIDR(a)
			if err != nil {
				return nil, fmt.Errorf("allow %q: %w", a, err)
			}
			p.nets = append(p.nets, n)
		case net.ParseIP(a) != nil:
			ip := net.ParseIP(a)
			bits := 32
			if ip.To4() == nil {
				bits = 128
			}
			p.nets = append(p.nets, &net.IPNet{IP: ip, Mask: net.CIDRMask(bits, bits)})
		default:
			if strings.ContainsAny(a, ":@ ") {
				return nil, fmt.Errorf("allow %q: give a host name without a port", a)
			}
			p.names = append(p.names, strings.TrimSuffix(a, "."))
		}
	}
	return p, nil
}

// Loopback only.
func Loopback() *Policy { return &Policy{} }

// Allowed lists what was allowed besides loopback, for messages.
func (p *Policy) Allowed() []string {
	out := append([]string(nil), p.names...)
	for _, n := range p.nets {
		out = append(out, n.String())
	}
	return out
}

// Check tells whether a URL may be loaded.
func (p *Policy) Check(u *url.URL) error {
	if u == nil {
		return fmt.Errorf("%w: no URL", ErrRefused)
	}
	host := strings.TrimSuffix(strings.ToLower(u.Hostname()), ".")
	if host == "localhost" || strings.HasSuffix(host, ".localhost") {
		return nil
	}
	if ip := net.ParseIP(host); ip != nil {
		if ip.IsLoopback() || p.ipAllowed(ip) {
			return nil
		}
	} else {
		for _, n := range p.names {
			if host == n {
				return nil
			}
		}
	}
	return fmt.Errorf("%w: %s is not on this machine; pass -allow %s if you own it and mean to load it", ErrRefused, host, host)
}

func (p *Policy) ipAllowed(ip net.IP) bool {
	for _, n := range p.nets {
		if n.Contains(ip) {
			return true
		}
	}
	return false
}

// Control checks the address a connection is about to be made to, after
// name resolution. With no host names allowed it insists on loopback or an
// allowed address, so a name that resolves elsewhere is caught; a name
// that was allowed may resolve to anything.
func (p *Policy) Control(_, address string, _ syscall.RawConn) error {
	if len(p.names) > 0 {
		return nil
	}
	host, _, err := net.SplitHostPort(address)
	if err != nil {
		return fmt.Errorf("%w: %s", ErrRefused, address)
	}
	ip := net.ParseIP(host)
	if ip == nil || !(ip.IsLoopback() || p.ipAllowed(ip)) {
		return fmt.Errorf("%w: connection to %s", ErrRefused, address)
	}
	return nil
}

// Redirect is an http.Client CheckRedirect that applies the policy to
// every hop and stops after ten.
func (p *Policy) Redirect(req *http.Request, via []*http.Request) error {
	if len(via) >= 10 {
		return errors.New("stopped after 10 redirects")
	}
	return p.Check(req.URL)
}
