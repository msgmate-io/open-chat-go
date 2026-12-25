//go:build !msgmate_sandboxes && !docker_sandbox

package cmd

import (
	"fmt"
	"strings"

	"gorm.io/gorm"
)

// applyMsgmateSandboxesBootstrapSources is the stub used when the MsgMate
// Sandboxes integration is not included in the build. A configured bootstrap
// then fails loudly instead of being silently ignored.
func applyMsgmateSandboxesBootstrapSources(_ *gorm.DB, _ string, defaultOwners []string, sandboxSpecs []string) error {
	for _, spec := range append(append([]string{}, defaultOwners...), sandboxSpecs...) {
		if strings.TrimSpace(spec) != "" {
			return fmt.Errorf("msgmate_sandboxes bootstrap requested via bootstrap.msgmate_sandboxes (or legacy bootstrap.docker_sandbox), but the msgmate_sandboxes integration is not included in this build")
		}
	}
	return nil
}
