import { renderToStaticMarkup } from "react-dom/server";
import { describe, expect, it } from "vitest";
import { IntegrationMarkdown } from "./IntegrationMarkdown";

// The company workspace README (and every other integration README that uses
// GFM) used to render its route tables as one run of literal `|` text because
// the overview rendered markdown without `remark-gfm`. These tests pin the
// renderer contract rather than the call site so the README and the
// integration-owned docs pages cannot drift apart again.
describe("IntegrationMarkdown", () => {
  const readmeTable = [
    "## Pages",
    "",
    "| Route | Description |",
    "| --- | --- |",
    "| `/integrations/company_workspace` | Server overview |",
    "| `/integrations/company_workspace/companies` | Membership management |",
  ].join("\n");

  it("renders GFM pipe tables as real table markup", () => {
    const html = renderToStaticMarkup(<IntegrationMarkdown>{readmeTable}</IntegrationMarkdown>);

    expect(html).toContain("<table");
    expect(html).toContain("<thead>");
    expect(html).toContain("<th>Route</th>");
    expect(html).toContain("<th>Description</th>");
    expect(html).toContain("<td>Membership management</td>");
    // The old failure mode: the table syntax leaked through as text.
    expect(html).not.toContain("| --- | --- |");
  });

  it("renders GFM task lists and strikethrough", () => {
    const html = renderToStaticMarkup(
      <IntegrationMarkdown>{"- [x] shipped\n- [ ] pending\n\n~~old~~"}</IntegrationMarkdown>,
    );

    expect(html).toContain('type="checkbox"');
    expect(html).toContain("<del>old</del>");
  });

  it("renders nothing for empty content", () => {
    expect(renderToStaticMarkup(<IntegrationMarkdown>{""}</IntegrationMarkdown>)).toBe("");
    expect(renderToStaticMarkup(<IntegrationMarkdown>{null}</IntegrationMarkdown>)).toBe("");
  });

  it("stamps heading ids and the copy-link anchor", () => {
    const html = renderToStaticMarkup(
      <IntegrationMarkdown>{"## Pages\n\n### Route table\n\n## Pages"}</IntegrationMarkdown>,
    );

    expect(html).toContain('id="pages"');
    expect(html).toContain('id="pages-1"');
    expect(html).toContain('id="route-table"');
    expect(html).toContain('href="#pages"');
    expect(html).toContain('aria-label="Copy link to Pages"');
  });
});
