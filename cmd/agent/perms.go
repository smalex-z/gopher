package main

import (
	"fmt"
	"log"
	"os"
	"strings"
	"syscall"
	"time"
)

// Ownership model for the rathole client config: rathole-client runs as the
// gopher user and client.toml is 0600 gopher:gopher. Bootstraps before 0.2.11
// ran rathole as the bootstrap user, which forced client.toml to 0644 and let
// any local user read every tunnel token in it.

// ratholeUnitPath is a var so tests can point it at a temp file.
var ratholeUnitPath = ratholeClientUnit

// systemRatholeBin is where rathole is copied when the unit's binary sits
// somewhere gopher can't execute (an SSH-deployed ~/.local/bin/rathole).
const systemRatholeBin = "/usr/local/bin/rathole"

// convergeGaveUp stops retrying after a failed switch until the agent restarts,
// so a box where rathole can't run as gopher isn't bounced every minute.
var convergeGaveUp bool

// ratholeSettleTime is how long a switched unit must stay up before the
// switch counts. A var so tests don't wait.
var ratholeSettleTime = 15 * time.Second

// clientTomlMode is the mode for a newly written client.toml: 0600 when
// rathole runs as gopher (or root), 0644 while the unit still runs as another
// user and convergeRatholeUser hasn't switched it yet.
func clientTomlMode() os.FileMode {
	data, err := os.ReadFile(ratholeUnitPath) // #nosec G304 — fixed unit path
	if err != nil {
		return 0o644
	}
	switch unitServiceUser(string(data)) {
	case "gopher", "root", "":
		return 0o600
	}
	return 0o644
}

// convergeRatholeUser moves the box onto the ownership model above. It runs
// on every watchdog tick and does nothing once the box is converged.
func convergeRatholeUser(cfg config, cfgPath string) {
	if cfg.UnitName != "rathole-client.service" {
		return
	}
	data, err := os.ReadFile(ratholeUnitPath) // #nosec G304 — fixed unit path
	if err != nil {
		return
	}
	unit := string(data)
	switch unitServiceUser(unit) {
	case "gopher", "root", "":
		tightenClientToml(cfgPath)
		return
	}
	if convergeGaveUp {
		return
	}
	if err := switchRatholeToGopher(cfg.UnitName, unit, cfgPath); err != nil {
		convergeGaveUp = true
		log.Printf("rathole user switch: %v; client.toml stays 0644 until the agent restarts", err)
		return
	}
	tightenClientToml(cfgPath)
	log.Printf("rathole user switch: rathole-client now runs as gopher, %s is 0600", cfgPath)
}

func switchRatholeToGopher(unitName, unit, cfgPath string) error {
	oldBin := unitExecBin(unit)
	if oldBin == "" {
		return fmt.Errorf("no ExecStart in %s", ratholeUnitPath)
	}
	newBin := oldBin
	if !canExec(oldBin) {
		if !canExec(systemRatholeBin) {
			if err := sudo("install", "-m", "0755", "-o", "root", "-g", "root", oldBin, systemRatholeBin); err != nil {
				return fmt.Errorf("copy %s to %s: %w", oldBin, systemRatholeBin, err)
			}
		}
		newBin = systemRatholeBin
	}

	// rathole as gopher must be able to read the file the moment it starts.
	// The mode isn't tightened until the switch is confirmed, and the owner is
	// put back on revert, so the old unit can still read it.
	restoreOwner := func() {}
	if fi, err := os.Stat(cfgPath); err == nil {
		if st, ok := fi.Sys().(*syscall.Stat_t); ok {
			owner := fmt.Sprintf("%d:%d", st.Uid, st.Gid)
			restoreOwner = func() { _ = sudo("chown", owner, cfgPath) }
		}
		if err := sudo("chown", "gopher:gopher", cfgPath); err != nil {
			return fmt.Errorf("chown %s: %w", cfgPath, err)
		}
	}

	if err := installUnit(setUnitUser(unit, "gopher", oldBin, newBin)); err == nil && ratholeStaysUp(unitName) {
		return nil
	}

	restoreOwner()
	if err := installUnit(unit); err != nil {
		return fmt.Errorf("rathole failed as gopher and the old unit couldn't be restored: %w", err)
	}
	return fmt.Errorf("rathole didn't stay up as gopher; reverted to the previous unit")
}

func installUnit(body string) error {
	if err := sudoInstallFileAs(ratholeUnitPath, []byte(body), "644", "root", "root"); err != nil {
		return err
	}
	if err := sudo("systemctl", "daemon-reload"); err != nil {
		return fmt.Errorf("daemon-reload: %w", err)
	}
	if err := sudo("systemctl", "restart", "rathole-client.service"); err != nil {
		return fmt.Errorf("restart rathole-client: %w", err)
	}
	return nil
}

// ratholeStaysUp reports whether the unit is still active, with no automatic
// restarts, after ratholeSettleTime. Type=simple units show active right after
// start even when the process dies a moment later, so one check isn't enough.
func ratholeStaysUp(unit string) bool {
	before := runProp(unit, "NRestarts")
	time.Sleep(ratholeSettleTime)
	active, _ := unitActive(unit)
	return active && runProp(unit, "NRestarts") == before
}

// tightenClientToml makes client.toml 0600 and owned by the agent's user.
func tightenClientToml(path string) {
	fi, err := os.Stat(path)
	if err != nil {
		return
	}
	if st, ok := fi.Sys().(*syscall.Stat_t); ok && int(st.Uid) != os.Getuid() {
		if err := sudo("chown", "gopher:gopher", path); err != nil {
			log.Printf("client.toml permissions: chown %s: %v", path, err)
			return
		}
	}
	if fi.Mode().Perm() == 0o600 {
		return
	}
	if err := os.Chmod(path, 0o600); err != nil {
		if serr := sudo("chmod", "0600", path); serr != nil {
			log.Printf("client.toml permissions: chmod %s: %v", path, serr)
		}
	}
}

func canExec(path string) bool {
	return syscall.Access(path, 0x1) == nil // X_OK
}

// unitServiceUser returns the User= value from the [Service] section, or ""
// when there is none (the unit runs as root).
func unitServiceUser(unit string) string {
	user := ""
	forEachServiceLine(unit, func(_ int, key, val string) {
		if key == "User" {
			user = val
		}
	})
	return user
}

// unitExecBin returns the program path from the [Service] ExecStart= line.
func unitExecBin(unit string) string {
	bin := ""
	forEachServiceLine(unit, func(_ int, key, val string) {
		if key == "ExecStart" {
			if f := strings.Fields(val); len(f) > 0 {
				bin = strings.TrimLeft(f[0], "-@+!:")
			}
		}
	})
	return bin
}

// setUnitUser rewrites the [Service] User= line, and swaps the ExecStart
// program from oldBin to newBin when they differ.
func setUnitUser(unit, user, oldBin, newBin string) string {
	lines := strings.Split(unit, "\n")
	forEachServiceLine(unit, func(i int, key, val string) {
		switch key {
		case "User":
			lines[i] = "User=" + user
		case "ExecStart":
			if oldBin != newBin {
				lines[i] = "ExecStart=" + strings.Replace(val, oldBin, newBin, 1)
			}
		}
	})
	return strings.Join(lines, "\n")
}

func forEachServiceLine(unit string, fn func(i int, key, val string)) {
	inService := false
	for i, line := range strings.Split(unit, "\n") {
		t := strings.TrimSpace(line)
		if strings.HasPrefix(t, "[") {
			inService = t == "[Service]"
			continue
		}
		if !inService {
			continue
		}
		key, val, ok := strings.Cut(t, "=")
		if !ok {
			continue
		}
		fn(i, strings.TrimSpace(key), strings.TrimSpace(val))
	}
}
