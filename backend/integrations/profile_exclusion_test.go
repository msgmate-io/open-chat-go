package integrations

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"go.yaml.in/yaml/v3"
)

// communityPrivatePairs lists the public community integration and the private
// integration it replaces. Each pair shares a capability and (for the coder tool
// names) at least one global name, so a profile that selects both is a defect: it
// would either collide at registration time or silently double the surface.
var communityPrivatePairs = [][2]string{
	{"community_sandboxes", "msgmate_sandboxes"},
	{"community_ssh", "ssh"},
}

type profileManifest struct {
	Profiles     map[string][]string     `yaml:"profiles"`
	Integrations map[string]profileEntry `yaml:"integrations"`
}

// profileEntry carries the manifest fields the exclusion check needs.
type profileEntry struct {
	Private bool `yaml:"private"`
}

// TestCommunityAndPrivateIntegrationsAreNeverBothSelected expands every profile
// (including the `*` and `!id` forms the private manifest uses) and fails when one
// profile selects both halves of a community/private pair.
//
// A core-only checkout has no private fragment, so the test is skipped there; the
// full profile builds (which do have it) are where it matters.
func TestCommunityAndPrivateIntegrationsAreNeverBothSelected(t *testing.T) {
	merged, ok := loadMergedProfiles(t)
	if !ok {
		t.Skip("no private manifest fragment available; nothing to cross-check")
	}
	if len(merged.Profiles) == 0 {
		t.Skip("merged manifest declares no profiles")
	}

	for profile, entries := range merged.Profiles {
		selected := expandProfile(entries, merged.Integrations)
		for _, pair := range communityPrivatePairs {
			if selected[pair[0]] && selected[pair[1]] {
				t.Errorf("profile %q selects both %q and %q; the private integration must exclude the community one",
					profile, pair[0], pair[1])
			}
		}
	}
}

// loadMergedProfiles parses the public integrations.yaml and, when present, the
// private fragment the profile setup mirrors into .integrations/private or leaves
// in the development/ci checkout.
func loadMergedProfiles(t *testing.T) (profileManifest, bool) {
	t.Helper()
	publicPath := filepath.Join("..", "..", "integrations.yaml")
	raw, err := os.ReadFile(publicPath)
	if err != nil {
		return profileManifest{}, false
	}
	merged := profileManifest{}
	if err := yaml.Unmarshal(raw, &merged); err != nil {
		t.Fatalf("parsing %s: %v", publicPath, err)
	}

	privateCandidates := []string{
		filepath.Join("..", "..", ".integrations", "private", "integrations.private.yaml"),
		filepath.Join("..", "..", "development", "ci", "openchat", "integrations.private.yaml"),
	}
	for _, candidate := range privateCandidates {
		privateRaw, readErr := os.ReadFile(candidate)
		if readErr != nil {
			continue
		}
		private := profileManifest{}
		if err := yaml.Unmarshal(privateRaw, &private); err != nil {
			t.Fatalf("parsing %s: %v", candidate, err)
		}
		for id, entries := range private.Profiles {
			merged.Profiles[id] = append(merged.Profiles[id], entries...)
		}
		for id, integration := range private.Integrations {
			merged.Integrations[id] = integration
		}
		return merged, true
	}
	return profileManifest{}, false
}

// expandProfile applies the manifest's profile syntax: plain ids, `*` for every
// integration and `!id` to remove one.
func expandProfile(entries []string, integrations map[string]profileEntry) map[string]bool {
	selected := map[string]bool{}
	for _, entry := range entries {
		trimmed := strings.TrimSpace(entry)
		switch {
		case trimmed == "":
			continue
		case trimmed == "*":
			for id := range integrations {
				selected[id] = true
			}
		case strings.HasPrefix(trimmed, "!"):
			delete(selected, strings.TrimPrefix(trimmed, "!"))
		default:
			selected[trimmed] = true
		}
	}
	return selected
}
