package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// withUnitFile points ratholeUnitPath at a temp unit with the given body, or
// at a missing file when body is "".
func withUnitFile(t *testing.T, body string) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "rathole-client.service")
	if body != "" {
		if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	old := ratholeUnitPath
	ratholeUnitPath = path
	t.Cleanup(func() { ratholeUnitPath = old })
}

const sshUserUnit = `[Unit]
Description=Rathole Tunnel Client
After=network.target

[Service]
Type=simple
User=ubuntu
ExecStart=/home/ubuntu/.local/bin/rathole /etc/gopher/rathole/client.toml
Restart=always

[Install]
WantedBy=multi-user.target
`

func TestUnitServiceUser(t *testing.T) {
	cases := map[string]string{
		sshUserUnit: "ubuntu",
		"[Service]\nUser = gopher\nExecStart=/x\n":       "gopher",
		"[Service]\nExecStart=/x\n":                      "",
		"[Unit]\nUser=nobody\n[Service]\nExecStart=/x\n": "",
	}
	for unit, want := range cases {
		if got := unitServiceUser(unit); got != want {
			t.Errorf("unitServiceUser(%q) = %q, want %q", unit, got, want)
		}
	}
}

func TestUnitExecBin(t *testing.T) {
	if got := unitExecBin(sshUserUnit); got != "/home/ubuntu/.local/bin/rathole" {
		t.Errorf("got %q", got)
	}
	if got := unitExecBin("[Service]\nExecStart=-/usr/local/bin/rathole c.toml\n"); got != "/usr/local/bin/rathole" {
		t.Errorf("prefix not stripped: %q", got)
	}
	if got := unitExecBin("[Service]\nUser=x\n"); got != "" {
		t.Errorf("no ExecStart: %q", got)
	}
}

func TestSetUnitUser(t *testing.T) {
	got := setUnitUser(sshUserUnit, "gopher", "/home/ubuntu/.local/bin/rathole", systemRatholeBin)
	if u := unitServiceUser(got); u != "gopher" {
		t.Errorf("User = %q, want gopher", u)
	}
	if b := unitExecBin(got); b != systemRatholeBin {
		t.Errorf("ExecStart bin = %q, want %s", b, systemRatholeBin)
	}
	want := strings.Replace(sshUserUnit, "User=ubuntu", "User=gopher", 1)
	want = strings.Replace(want, "ExecStart=/home/ubuntu/.local/bin/rathole", "ExecStart="+systemRatholeBin, 1)
	if got != want {
		t.Errorf("unexpected rewrite:\n%s", got)
	}

	same := setUnitUser(sshUserUnit, "gopher", "/home/ubuntu/.local/bin/rathole", "/home/ubuntu/.local/bin/rathole")
	if b := unitExecBin(same); b != "/home/ubuntu/.local/bin/rathole" {
		t.Errorf("ExecStart changed when bin didn't: %q", b)
	}
}

func TestClientTomlMode(t *testing.T) {
	cases := []struct {
		unit string
		want os.FileMode
	}{
		{"", 0o644}, // no unit file: rathole user unknown
		{sshUserUnit, 0o644},
		{"[Service]\nUser=gopher\nExecStart=/x\n", 0o600},
		{"[Service]\nExecStart=/x\n", 0o600}, // root
	}
	for _, c := range cases {
		withUnitFile(t, c.unit)
		if got := clientTomlMode(); got != c.want {
			t.Errorf("unit %q: mode %o, want %o", c.unit, got, c.want)
		}
	}
}

func TestTightenClientToml(t *testing.T) {
	path := filepath.Join(t.TempDir(), "client.toml")
	if err := os.WriteFile(path, []byte("[client]\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	tightenClientToml(path)
	fi, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if fi.Mode().Perm() != 0o600 {
		t.Errorf("mode %o, want 600", fi.Mode().Perm())
	}
}

func TestConvergeSkipsOtherUnits(t *testing.T) {
	withUnitFile(t, sshUserUnit)
	path := filepath.Join(t.TempDir(), "client.toml")
	if err := os.WriteFile(path, []byte("[client]\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	convergeRatholeUser(config{UnitName: "something-else.service"}, path)
	fi, _ := os.Stat(path)
	if fi.Mode().Perm() != 0o644 {
		t.Errorf("touched a box whose agent manages a different unit: mode %o", fi.Mode().Perm())
	}
}

func TestConvergeTightensWhenAlreadyGopher(t *testing.T) {
	withUnitFile(t, "[Service]\nUser=gopher\nExecStart=/usr/local/bin/rathole c.toml\n")
	path := filepath.Join(t.TempDir(), "client.toml")
	if err := os.WriteFile(path, []byte("[client]\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	convergeRatholeUser(config{UnitName: "rathole-client.service"}, path)
	fi, _ := os.Stat(path)
	if fi.Mode().Perm() != 0o600 {
		t.Errorf("mode %o, want 600", fi.Mode().Perm())
	}
}
