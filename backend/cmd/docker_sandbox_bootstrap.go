//go:build msgmate_sandboxes || docker_sandbox

package cmd

import (
	"fmt"

	dockersandboxintegration "git.msgmate.io/msgmate-io/open-chat-go-msgmate-sandboxes"
	"gorm.io/gorm"
)

// applyMsgmateSandboxesBootstrapSources applies the MsgMate Sandboxes
// integration's bootstrap spec (bootstrap.msgmate_sandboxes.sandboxes; the
// legacy bootstrap.docker_sandbox key is accepted as a deprecated alias): each
// declared sandbox is upserted by (owner, name) and, when requested, started
// asynchronously.
//
// The build tag accepts the legacy docker_sandbox manifest tag during the
// rename transition (the canonical manifest tag is msgmate_sandboxes).
func applyMsgmateSandboxesBootstrapSources(DB *gorm.DB, fallbackOwner string, defaultOwners []string, sandboxSpecs []string) error {
	all := make([]dockersandboxintegration.BootstrapSandboxSpec, 0)
	for idx, spec := range sandboxSpecs {
		raw, source, err := resolveBootstrapSpecBytes(spec)
		if err != nil {
			return fmt.Errorf("add-msgmate-sandboxes-from-config[%d]: %w", idx, err)
		}
		decoded, err := dockersandboxintegration.DecodeBootstrapSandboxes(raw)
		if err != nil {
			return fmt.Errorf("add-msgmate-sandboxes-from-config[%d] (%s): %w", idx, source, err)
		}
		all = append(all, decoded...)
	}

	owners := normalizeOwnersList(defaultOwners)
	if len(all) == 0 && len(owners) == 0 {
		return nil
	}

	if _, err := dockersandboxintegration.ApplyBootstrap(DB, dockersandboxintegration.BootstrapSpec{
		FallbackOwner: fallbackOwner,
		DefaultOwners: owners,
		Sandboxes:     all,
	}); err != nil {
		return err
	}
	return nil
}
