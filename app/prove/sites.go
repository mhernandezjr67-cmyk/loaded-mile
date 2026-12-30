package prove

import (
	"errors"
	"fmt"
	"math/rand/v2"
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

// freePorts finds a run of free ports below the range the system hands out by
// itself, so that a restarted program finds its own again.
func freePorts() (string, error) {
	for range 200 {
		addr := fmt.Sprintf("127.0.0.1:%d", 20000+10*rand.IntN(1000))
		list, err := Ports(addr)
		if err != nil {
			return "", err
		}
		free := true
		for _, p := range list {
			l, err := net.Listen("tcp", p)
			if err != nil {
				free = false
				break
			}
			defer l.Close()
		}
		if free {
			return addr, nil
		}
	}
	return "", errors.New("no free ports")
}
