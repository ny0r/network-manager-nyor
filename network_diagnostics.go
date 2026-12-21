package main

import (
	"context"
	"errors"
	"net"
	"sort"
	"strings"
	"time"
)

type dnsLookupResult struct {
	Target     string   `json:"target"`
	ElapsedMS  int64    `json:"elapsedMs"`
	Addresses  []string `json:"addresses"`
	Resolver   string   `json:"resolver"`
	Error      string   `json:"error,omitempty"`
}

type tracerouteResult struct {
	Target    string `json:"target"`
	ElapsedMS int64  `json:"elapsedMs"`
	Output    string `json:"output"`
	Error     string `json:"error,omitempty"`
}

func validateNetworkTarget(raw string) (string, error) {
	target := strings.TrimSpace(raw)
	if target == "" || len(target) > 253 || strings.ContainsAny(target, " /\\\\?#@") {
		return "", errors.New("enter a valid IP address or hostname")
	}
	if ip := net.ParseIP(target); ip != nil {
		return ip.String(), nil
	}
	target = strings.TrimSuffix(strings.ToLower(target), ".")
	if target == "" {
		return "", errors.New("enter a valid IP address or hostname")
	}
	for _, label := range strings.Split(target, ".") {
		if len(label) == 0 || len(label) > 63 || label[0] == '-' || label[len(label)-1] == '-' {
			return "", errors.New("enter a valid IP address or hostname")
		}
		for _, r := range label {
			if !(r >= 'a' && r <= 'z') && !(r >= '0' && r <= '9') && r != '-' {
				return "", errors.New("enter a valid IP address or hostname")
			}
		}
	}
	return target, nil
}

// lookupSystemDNS times the machine's configured resolver; it does not change
// DNS settings or send requests to a hard-coded public resolver.
func lookupSystemDNS(target string) dnsLookupResult {
	result := dnsLookupResult{Target: target, Addresses: []string{}, Resolver: "Windows configured DNS"}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	started := time.Now()
	resolver := net.Resolver{PreferGo: true}
	addresses, err := resolver.LookupIPAddr(ctx, target)
	result.ElapsedMS = time.Since(started).Milliseconds()
	if err != nil {
		result.Error = err.Error()
		return result
	}
	unique := make(map[string]bool)
	for _, address := range addresses {
		value := address.IP.String()
		if !unique[value] {
			unique[value] = true
			result.Addresses = append(result.Addresses, value)
		}
	}
	sort.Strings(result.Addresses)
	if len(result.Addresses) == 0 {
		result.Error = "The configured DNS resolver returned no addresses"
	}
	return result
}
