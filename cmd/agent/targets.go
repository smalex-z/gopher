package main

import (
	"fmt"
	"net"
	"os"

	"github.com/BurntSushi/toml"
)

// targetAllowed decides which local_addr values the edge may push. The origin
// owns this policy so a compromised edge can't point tunnels off the box.
var targetAllowed = isLoopbackTarget

func isLoopbackTarget(addr string) bool {
	host, _, err := net.SplitHostPort(addr)
	if err != nil {
		return false
	}
	if host == "localhost" {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

// checkEdgeConfig validates a client.toml that came from the edge. Targets
// already in the file on disk are kept even if the policy would reject them,
// since keeping existing exposure is not an escalation.
func checkEdgeConfig(body []byte, currentPath string) error {
	services, err := clientServices(string(body))
	if err != nil {
		return err
	}
	existing := map[string]string{}
	if data, err := os.ReadFile(currentPath); err == nil { // #nosec G304 — fixed config path
		if cur, err := clientServices(dedupeTomlTables(string(data))); err == nil {
			existing = cur
		}
	}
	for name, addr := range services {
		if targetAllowed(addr) {
			continue
		}
		if prev, ok := existing[name]; ok && prev == addr {
			continue
		}
		return fmt.Errorf("service %q: local_addr %q is not allowed", name, addr)
	}
	return nil
}

// clientServices parses a rathole client config and returns service name to
// local_addr. Anything but a [client] table is rejected: rathole also runs a
// [server] section from the same file, which would open listeners here.
func clientServices(body string) (map[string]string, error) {
	var doc map[string]any
	if _, err := toml.Decode(body, &doc); err != nil {
		return nil, fmt.Errorf("parse client.toml: %w", err)
	}
	for k := range doc {
		if k != "client" {
			return nil, fmt.Errorf("unexpected top-level key %q", k)
		}
	}
	client, ok := doc["client"].(map[string]any)
	if !ok {
		return nil, fmt.Errorf("missing [client] table")
	}
	out := map[string]string{}
	raw, present := client["services"]
	if !present {
		return out, nil
	}
	services, ok := raw.(map[string]any)
	if !ok {
		return nil, fmt.Errorf("client.services is not a table")
	}
	for name, v := range services {
		svc, ok := v.(map[string]any)
		if !ok {
			return nil, fmt.Errorf("service %q is not a table", name)
		}
		addr, _ := svc["local_addr"].(string)
		out[name] = addr
	}
	return out, nil
}
