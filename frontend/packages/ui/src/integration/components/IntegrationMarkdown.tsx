import Markdown from "react-markdown";
import remarkGfm from "remark-gfm";
import { cn } from "../lib/utils";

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
        remarkPlugins={[remarkGfm]}
        components={{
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
        {text}
      </Markdown>
    </div>
  );
}
