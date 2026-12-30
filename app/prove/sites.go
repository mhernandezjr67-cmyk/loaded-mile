package prove

import (
	"fmt"
	"net"
	"strconv"

	"loadedmile/app/world"
)

// Every part has pages of its own, each on its own port next to the first one.
const (
	SiteApp = iota
	SitePatients
	SiteCharting
	SiteDispatch
	SiteCore
	siteCount
)

// Ports lists the addresses that follow from the main one.
func Ports(addr string) ([]string, error) {
	host, port, err := net.SplitHostPort(addr)
	if err != nil {
		return nil, err
	}
	if host == "" {
		host = "127.0.0.1"
	}
	n, err := strconv.Atoi(port)
	if err != nil {
		return nil, fmt.Errorf("%q is not a port number", port)
	}
	out := []string{}
	for i := range siteCount {
		out = append(out, net.JoinHostPort(host, strconv.Itoa(n+i)))
	}
	return out, nil
}

// Sites are the same addresses as the world uses them.
func Sites(addr string) (world.At, error) {
	p, err := Ports(addr)
	if err != nil {
		return world.At{}, err
	}
	return world.At{App: "http://" + p[SiteApp], Patients: "http://" + p[SitePatients], Charting: "http://" + p[SiteCharting], Dispatch: "http://" + p[SiteDispatch]}, nil
}
