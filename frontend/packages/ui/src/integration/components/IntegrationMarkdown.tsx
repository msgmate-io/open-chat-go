import Markdown from "react-markdown";
import type { ComponentProps } from "react";
import rehypeKatex from "rehype-katex";
import remarkGfm from "remark-gfm";
import remarkMath from "remark-math";
import "katex/dist/katex.min.css";
import { normalizeLatexMathDelimiters } from "../../lib/latex-math";
import { cn } from "../lib/utils";
import { rehypeHeadingIds } from "../../lib/heading-slug";
import {
  DocsHeadingAnchor,
  reactNodeText,
} from "../../components/docs/docs-heading-anchor";

type MarkdownHeadingProps = ComponentProps<"h2"> & { node?: unknown };

const headingAnchor = (level: "h2" | "h3" | "h4") => {
  const Heading = level;
  return ({ node: _node, children, id, ...props }: MarkdownHeadingProps) => {
    const headingId = typeof id === "string" ? id : "";
    return (
      <Heading id={headingId || undefined} {...props} className={cn(props.className, "docs-heading")}>
        {headingId ? (
          <DocsHeadingAnchor id={headingId} label={reactNodeText(children)} />
        ) : null}
        {children}
      </Heading>
    );
  };
};

type IntegrationMarkdownProps = {
  children?: string | null;
  className?: string;
};

// The one markdown renderer for integration-owned documentation surfaces (the
// README on the integration overview and integration docs pages).
//
// `remark-gfm` is what turns GFM pipe tables, strikethrough, task lists and
// autolinks into real markup; without it a README table such as
//
//   | Route | Description |
//   | --- | --- |
//   | /integrations/x | ... |
//
// renders as one run of literal `|` text. Keep the plugin here rather than at
// each call site so a new integration page cannot silently lose table support.
export function IntegrationMarkdown({ children, className }: IntegrationMarkdownProps) {
  const text = typeof children === "string" ? children : "";
  if (!text.trim()) {
    return null;
  }

  return (
    <div className={cn("chat-markdown break-words", className)}>
      <Markdown
        remarkPlugins={[remarkGfm, remarkMath]}
        rehypePlugins={[rehypeKatex, rehypeHeadingIds]}
        components={{
          h2: headingAnchor("h2"),
          h3: headingAnchor("h3"),
          h4: headingAnchor("h4"),
          // GFM tables are wide: keep them scrollable instead of forcing the
          // surrounding card to overflow the page.
          table: ({ children: tableChildren, ...props }) => (
            <div className="my-3 overflow-x-auto">
              <table className="chat-markdown-table" {...props}>
                {tableChildren}
              </table>
            </div>
          ),
        }}
      >
        {normalizeLatexMathDelimiters(text, { blockifyExistingDisplay: true })}
      </Markdown>
    </div>
  );
}
