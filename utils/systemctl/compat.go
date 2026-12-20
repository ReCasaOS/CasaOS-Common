package systemctl

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

// bootedDir exists when systemd is what booted the machine (sd_booted(3)). Without it there is no
// bus to talk to, and each function here asks the systemctl of the PATH instead: on Artix, the
// installer's one over dinitctl.
var bootedDir = "/run/systemd/system"

func booted() bool {
	info, err := os.Lstat(bootedDir)
	return err == nil && info.IsDir()
}

func command(wait []time.Duration, args ...string) (string, error) {
	timeout := 30 * time.Second
	if len(wait) > 0 {
		timeout = wait[0]
	}

	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()

	out, err := exec.CommandContext(ctx, "systemctl", args...).Output()

	var exit *exec.ExitError
	if errors.As(err, &exit) && len(exit.Stderr) > 0 {
		err = fmt.Errorf("systemctl %s: %w: %s", strings.Join(args, " "), err, bytes.TrimSpace(exit.Stderr))
	}

	return strings.TrimSpace(string(out)), err
}

func run(wait []time.Duration, args ...string) error {
	_, err := command(wait, args...)
	return err
}

// is-active and is-enabled exit non-zero for a "no", so the printed word is the answer.
func says(word string, wait []time.Duration, args ...string) (bool, error) {
	out, err := command(wait, args...)
	if out == "" && err != nil {
		return false, err
	}

	return out == word, nil
}

func listServicesCompat(pattern string, wait []time.Duration) ([]Service, error) {
	if pattern == "" {
		pattern = "*"
	}

	out, err := command(wait, "list-unit-files", "--no-legend", pattern)

	// exit 1 with nothing printed: no unit matches
	var exit *exec.ExitError
	if err != nil && !(out == "" && errors.As(err, &exit) && len(exit.Stderr) == 0) {
		return nil, err
	}

	services := []Service{}
	for _, line := range strings.Split(out, "\n") {
		fields := strings.Fields(line)
		if len(fields) == 0 {
			continue
		}

		name := filepath.Base(fields[0])
		running, err := IsServiceRunning(name, wait...)
		services = append(services, Service{Name: name, Running: err == nil && running})
	}

	return services, nil
}
