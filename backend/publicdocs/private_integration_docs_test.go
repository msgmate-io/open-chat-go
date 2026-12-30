package publicdocs

// Guard for the public documentation boundary.
//
// The public docs tree documents the open-chat-go core and its public
// integration modules only. A private integration owns its documentation in its
// own repository and registers it through `Definition.FrontendDocs` under
// `/integrations/<name>/...`; those pages are listed on the integration
// overview and are never added to `frontend/pages/docs/content`.
//
// This test fails if a gated private-integration page (or a link to the two
// legacy pages ci#1151 used to carry) reappears in the public tree.

import (
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const publicDocsContentDir = "clients/integrations/docs_integration/frontend/pages/docs/content"

func TestPublicDocsContainNoPrivateIntegrationPages(t *testing.T) {
	root := repoRoot(t)
	contentDir := filepath.Join(root, publicDocsContentDir)
	if _, err := os.Stat(contentDir); err != nil {
		if os.IsNotExist(err) {
			t.Skipf("docs integration checkout is not materialized: %v", err)
		}
		t.Fatalf("stat docs content: %v", err)
	}

	pages := 0
	err := filepath.WalkDir(contentDir, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() || !strings.HasSuffix(d.Name(), ".mdx") {
			return nil
		}
		pages++

		data, readErr := os.ReadFile(path)
		if readErr != nil {
			return readErr
		}
		rel, relErr := filepath.Rel(root, path)
		if relErr != nil {
			return relErr
		}
		rel = filepath.ToSlash(rel)
		page := string(data)

		// A private integration page is gated with this frontmatter pair. It
		// belongs to the integration repository, not the public content tree.
		// Only the leading frontmatter block is inspected: guide pages contain
		// sample frontmatter inside fenced code blocks.
		if strings.HasPrefix(page, "---\n") {
			frontmatter, _, found := strings.Cut(page, "\n---\n")
			if found && strings.Contains(frontmatter, "\nvisibility: integration") {
				t.Errorf("%s is a gated private integration page; move it to the private integration's FrontendDocs", rel)
			}
		}

		for lineNo, line := range strings.Split(page, "\n") {
			for _, stale := range []string{"/docs#tui", "/docs/tui", "/docs#identity-provider", "/docs/identity-provider"} {
				if strings.Contains(line, stale) {
					t.Errorf("%s:%d links the removed private docs route %q; link the integration overview instead\n\t%s",
						rel, lineNo+1, stale, strings.TrimSpace(line))
				}
			}
		}
		return nil
	})
	if err != nil {
		t.Fatalf("walk %s: %v", contentDir, err)
	}
	if pages == 0 {
		t.Fatalf("no .mdx pages found under %s; the docs layout changed", publicDocsContentDir)
	}

	for _, rel := range []string{
		"clients/integrations/docs_integration/frontend/pages/docs/content/tui.mdx",
		"clients/integrations/docs_integration/frontend/pages/docs/content/identity-provider.mdx",
	} {
		if _, err := os.Stat(filepath.Join(root, rel)); err == nil {
			t.Errorf("%s is a private integration docs page and must not live in the public docs tree", rel)
		}
	}
}
