package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	gcfg "github.com/smalex-z/gopher/internal/config"
	"github.com/smalex-z/gopher/internal/db"
)

func TestIsLoopbackTarget(t *testing.T) {
	allowed := []string{"127.0.0.1:80", "127.8.9.10:80", "localhost:3000", "[::1]:22"}
	denied := []string{"0.0.0.0:22", "10.0.0.5:5432", "192.168.1.1:80", "[::]:22", "example.com:80", "127.0.0.1", "", "localhost.evil.com:80"}
	for _, a := range allowed {
		if !isLoopbackTarget(a) {
			t.Errorf("%q should be allowed", a)
		}
	}
	for _, a := range denied {
		if isLoopbackTarget(a) {
			t.Errorf("%q should be denied", a)
		}
	}
}

const goodConfig = `[client]
remote_addr = "edge.example.com:2333"

[client.services.tunnel-a]
type = "tcp"
token = "t"
local_addr = "localhost:3000"

[client.services.machine-m1-agent]
type = "tcp"
token = "t"
local_addr = "127.0.0.1:9000"
`

func TestCheckEdgeConfig(t *testing.T) {
	missing := filepath.Join(t.TempDir(), "none.toml")
	cases := map[string]struct {
		body    string
		wantErr string
	}{
		"loopback only": {body: goodConfig},
		"lan target": {
			body:    goodConfig + "[client.services.db]\ntype = \"tcp\"\ntoken = \"t\"\nlocal_addr = \"10.0.0.5:5432\"\n",
			wantErr: "not allowed",
		},
		"escaped key and value": {
			body:    goodConfig + "[client.services.db]\n\"local\\u005faddr\" = \"\\u0031\\u0030.0.0.5:5432\"\n",
			wantErr: "not allowed",
		},
		"inline table": {
			body:    "[client]\nremote_addr = \"e:2333\"\nservices = { db = { local_addr = \"10.0.0.5:5432\" } }\n",
			wantErr: "not allowed",
		},
		"missing local_addr": {
			body:    goodConfig + "[client.services.x]\ntype = \"tcp\"\n",
			wantErr: "not allowed",
		},
		"server section": {
			body:    goodConfig + "[server]\nbind_addr = \"0.0.0.0:2333\"\n",
			wantErr: "unexpected top-level key",
		},
		"no client table": {body: "x = 1\n", wantErr: "unexpected top-level key"},
		"unparseable":     {body: "[client\n", wantErr: "parse"},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			err := checkEdgeConfig([]byte(tc.body), missing)
			if tc.wantErr == "" {
				if err != nil {
					t.Fatalf("unexpected error: %v", err)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
				t.Fatalf("error = %v, want %q", err, tc.wantErr)
			}
		})
	}
}

func TestCheckEdgeConfigKeepsExistingTargets(t *testing.T) {
	cur := filepath.Join(t.TempDir(), "client.toml")
	onDisk := goodConfig + "[client.services.machine-m1-ssh]\ntype = \"tcp\"\ntoken = \"t\"\nlocal_addr = \"0.0.0.0:22\"\n" +
		"[client.services.nas]\ntype = \"tcp\"\ntoken = \"t\"\nlocal_addr = \"192.168.1.20:443\"\n"
	if err := os.WriteFile(cur, []byte(onDisk), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := checkEdgeConfig([]byte(onDisk), cur); err != nil {
		t.Fatalf("existing targets should be kept: %v", err)
	}
	moved := strings.Replace(onDisk, "192.168.1.20:443", "192.168.1.21:443", 1)
	if err := checkEdgeConfig([]byte(moved), cur); err == nil {
		t.Fatal("changing an existing non-loopback target should be rejected")
	}
	renamed := strings.Replace(onDisk, "services.nas]", "services.nas2]", 1)
	if err := checkEdgeConfig([]byte(renamed), cur); err == nil {
		t.Fatal("moving a non-loopback target to a new service name should be rejected")
	}
}

// Every config the server generates must pass the agent's check.
func TestServerGeneratedConfigsPass(t *testing.T) {
	_, pub, err := gcfg.GenerateNoiseKeypair()
	if err != nil {
		t.Fatal(err)
	}
	m := &db.Machine{ID: "m1", RatholeSSHToken: "s", TunnelPort: 2222, AgentRatholeToken: "a", AgentLocalPort: 9000, AgentRemotePort: 9001}
	ssh := gcfg.GenerateMachineSSHClientConfig("edge.example.com", m, pub)
	tunnels, err := gcfg.GenerateClientConfig("edge.example.com", []db.Tunnel{
		{ID: "t1", LocalPort: 3000, RatholeToken: "x"},
		{ID: "t2", LocalPort: 53, RatholeToken: "y", Transport: "udp"},
	}, pub)
	if err != nil {
		t.Fatal(err)
	}
	missing := filepath.Join(t.TempDir(), "none.toml")
	for name, body := range map[string]string{"machine": ssh, "tunnels": tunnels} {
		if err := checkEdgeConfig([]byte(body), missing); err != nil {
			t.Errorf("%s config rejected: %v\n%s", name, err, body)
		}
	}
}
