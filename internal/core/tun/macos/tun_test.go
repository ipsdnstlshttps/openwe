//go:build darwin

package macos

import (
	"os/exec"
	"testing"
)

func TestShellQuote(t *testing.T) {
	value := "a'b $HOME `id`\n c"
	out, err := exec.Command("/bin/sh", "-c", "printf %s "+shellQuote(value)).Output()
	if err != nil || string(out) != value {
		t.Fatal("arguments changed by shell")
	}
}
