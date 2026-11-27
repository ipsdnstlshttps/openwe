//go:build darwin

package macos

import (
	"context"
	"os/exec"
	"strings"
)

// MacOSVPNActive reports Network Connection services in either connecting
// or connected state. Openwe's standalone Xray utun is not such a service.
func MacOSVPNActive(ctx context.Context) (bool, error) {
	out, err := exec.CommandContext(ctx, "/usr/sbin/scutil", "--nc", "list").Output()
	return macOSVPNActive(string(out)), err
}

func macOSVPNActive(output string) bool {
	for _, line := range strings.Split(output, "\n") {
		service := strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(line), "*"))
		if strings.HasPrefix(service, "(Connected)") || strings.HasPrefix(service, "(Connecting)") {
			return true
		}
	}
	return false
}
