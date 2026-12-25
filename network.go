package main

import (
	"fmt"
	"net"
	"net/url"
	"os"
	"slices"
	"strings"

	"rsc.io/qr"
)

// Interfaces that other devices in the room cannot reach.
var virtualInterfaces = []string{"docker", "br-", "veth", "virbr", "vmnet", "vboxnet", "vethernet", "utun", "tun", "tap", "wg", "zt", "tailscale", "pdp_ip", "ipsec", "awdl", "llw"}

type address struct {
	IP        string
	Broadcast string // reaches every device on that network
}

// addresses lists the IPv4 addresses nearby devices can use, best first.
func (s *server) addresses() []address {
	if s.cfg.AddressFile == "" {
		return localAddresses()
	}
	b, err := os.ReadFile(s.cfg.AddressFile)
	if err != nil {
		return nil
	}
	var out []address
	for line := range strings.Lines(string(b)) {
		f := strings.Fields(line)
		if len(f) == 0 || net.ParseIP(f[0]) == nil {
			continue
		}
		a := address{IP: f[0]}
		if len(f) > 1 {
			a.Broadcast = f[1]
		}
		out = append(out, a)
	}
	return out
}

func localAddresses() []address {
	ifaces, err := net.Interfaces()
	if err != nil {
		return nil
	}
	var out []net.IP
	broadcast := map[string]string{}
	for _, i := range ifaces {
		if i.Flags&net.FlagUp == 0 || i.Flags&net.FlagLoopback != 0 || isVirtual(i.Name) {
			continue
		}
		addrs, _ := i.Addrs()
		for _, a := range addrs {
			n, ok := a.(*net.IPNet)
			if !ok || n.IP.To4() == nil || n.IP.IsLinkLocalUnicast() {
				continue
			}
			ip := n.IP.To4()
			out = append(out, ip)
			if ones, bits := n.Mask.Size(); bits > 0 && ones < 31 {
				all, mask := make(net.IP, 4), n.Mask[len(n.Mask)-4:]
				for i := range all {
					all[i] = ip[i] | ^mask[i]
				}
				broadcast[ip.String()] = all.String()
			}
		}
	}
	// UDP "dialing" sends nothing. It only asks the system for its main route.
	var main net.IP
	if c, err := net.Dial("udp4", "192.0.2.1:9"); err == nil {
		main = c.LocalAddr().(*net.UDPAddr).IP
		c.Close()
	}
	rank := func(ip net.IP) int {
		switch {
		case ip.Equal(main):
			return 0
		case ip[0] == 192:
			return 1
		default:
			return 2
		}
	}
	slices.SortStableFunc(out, func(a, b net.IP) int { return rank(a) - rank(b) })
	res := make([]address, len(out))
	for i, ip := range out {
		res[i] = address{ip.String(), broadcast[ip.String()]}
	}
	return res
}

func isVirtual(name string) bool {
	name = strings.ToLower(name)
	return slices.ContainsFunc(virtualInterfaces, func(p string) bool { return strings.HasPrefix(name, p) })
}

func urlFragment(s string) string { return strings.ReplaceAll(url.QueryEscape(s), "+", "%20") }

const quiet = 2 // blank modules around a QR code

func qrText(s string) string {
	c, err := qr.Encode(s, qr.L)
	if err != nil {
		return ""
	}
	// Light modules are drawn as blocks, so the code reads on dark terminals.
	light := func(x, y int) bool { return !c.Black(x, y) }
	var b strings.Builder
	for y := -quiet; y < c.Size+quiet; y += 2 {
		b.WriteString("  ")
		for x := -quiet; x < c.Size+quiet; x++ {
			top, bottom := light(x, y), light(x, y+1)
			switch {
			case top && bottom:
				b.WriteRune('█')
			case top:
				b.WriteRune('▀')
			case bottom:
				b.WriteRune('▄')
			default:
				b.WriteRune(' ')
			}
		}
		b.WriteByte('\n')
	}
	return b.String()
}

func qrSVG(s string) string {
	c, err := qr.Encode(s, qr.M)
	if err != nil {
		return ""
	}
	var b strings.Builder
	n := c.Size + 2*quiet
	fmt.Fprintf(&b, `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 %d %d" shape-rendering="crispEdges"><path fill="#fff" d="M0 0h%dv%dH0z"/><path d="`, n, n, n, n)
	for y := range c.Size {
		for x := range c.Size {
			if c.Black(x, y) {
				fmt.Fprintf(&b, "M%d %dh1v1h-1z", x+quiet, y+quiet)
			}
		}
	}
	b.WriteString(`"/></svg>`)
	return b.String()
}
