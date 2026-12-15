import React, { useCallback, useEffect, useMemo, useState } from "react";
import { DocsHeadingAnchor, reactNodeText, Text, TextTypes } from "@open-chat-go/ui";
import { DocsLayout } from "@/components/docs/DocsLayout";
import { ConfigExample } from "@/components/docs/ConfigExample";
import { ConfigExampleSelector } from "@/components/docs/ConfigExampleSelector";
import { DocsCodeBlock } from "@/components/docs/DocsCodeBlock";
import { DocsIndex } from "@/components/docs/DocsIndex";
import { DocsAccessNotice } from "@/components/docs/DocsAccessNotice";
import { getDocGateReason, useDocsAccess } from "@/components/docs/useDocsAccess";
import { docs } from "./docs";
import { useCurrentUser } from "@open-chat-go/ui";

const getInitialDocPath = () => {
  if (typeof window === "undefined") {
    return docs[0]?.path ?? "";
  }
  // Copied heading links carry `?doc=<path>#<heading>` so the document is
  // restored before the browser scrolls to the heading.
  const queryDocPath = new URLSearchParams(window.location.search).get("doc");
  if (queryDocPath && docs.some((doc) => doc.path === queryDocPath)) {
    return queryDocPath;
  }
  const hashDocPath = window.location.hash.replace("#", "").split("?")[0];
  return docs.find((doc) => doc.path === hashDocPath)?.path ?? docs[0]?.path ?? "";
};

export default function Page() {
  const { data: user } = useCurrentUser();
  const docsAccess = useDocsAccess();
  const visibleDocs = useMemo(
    () => docs.filter((doc) => !doc.adminOnly || !!user?.is_admin),
    [user?.is_admin],
  );

  const [activeDocPath, setActiveDocPath] = useState(getInitialDocPath);
  const activeDoc = visibleDocs.find((doc) => doc.path === activeDocPath) ?? visibleDocs[0];
  const ActiveDoc = activeDoc?.component;
  // Private integration docs are linked from the public docs but only rendered
  // for visitors with a session and the matching integration access.
  const gateReason = activeDoc ? getDocGateReason(activeDoc, docsAccess) : "none";

  const selectDoc = useCallback((target: string) => {
    // A target may carry a `?query` (e.g. the examples page's `?example=...`)
    // so a guide can deep-link to one example; the document key is the part
    // before the `?`.
    const [path, ...queryParts] = target.split("?");
    const query = queryParts.join("?");
    setActiveDocPath(path);
    if (typeof window !== "undefined") {
      // Drop a stale `?doc=` from a copied heading link; the hash is the
      // canonical document selector once the visitor starts navigating.
      const url = new URL(window.location.href);
      url.searchParams.delete("doc");
      url.hash = query ? `${path}?${query}` : path;
      window.history.replaceState(window.history.state, "", url);
    }
  }, []);

  useEffect(() => {
    const syncFromHash = () => {
      const hashDocPath = window.location.hash.replace("#", "").split("?")[0];
      const nextDoc = visibleDocs.find((doc) => doc.path === hashDocPath);
      // A hash that is not a document path is an in-page anchor; leave the
      // article alone instead of falling back to the first document.
      if (nextDoc) {
        setActiveDocPath(nextDoc.path);
      }
    };

    syncFromHash();
    window.addEventListener("hashchange", syncFromHash);
    return () => window.removeEventListener("hashchange", syncFromHash);
  }, [visibleDocs]);

  // Vike intercepts same-origin anchor clicks and rewrites the URL with
  // history.pushState, which does not fire `hashchange`. Intercept in-docs
  // anchors ourselves (capture phase, before Vike's document-level listener)
  // so that switching between documentation pages stays a client-side state
  // change and never triggers a dead navigation.
  useEffect(() => {
    const onClick = (event: MouseEvent) => {
      if (
        event.defaultPrevented ||
        event.button !== 0 ||
        event.metaKey ||
        event.ctrlKey ||
        event.shiftKey ||
        event.altKey
      ) {
        return;
      }
      const target = event.target as HTMLElement | null;
      const anchor = target?.closest?.("a");
      if (!anchor || !anchor.closest(".docs-content")) {
        return;
      }
      const href = anchor.getAttribute("href");
      if (!href || !href.includes("#")) {
        return;
      }
      const [pathPart, hashAndQuery] = href.split("#");
      if (pathPart && pathPart !== "/docs" && pathPart !== ".") {
        return;
      }
      const docPath = hashAndQuery.split("?")[0];
      if (!docPath || !visibleDocs.some((doc) => doc.path === docPath)) {
        // Pure in-page anchor (`#the-document-schema`): scroll, expose the
        // heading hash and keep the document in `?doc=` so a reload restores it.
        if (!pathPart) {
          const element = document.getElementById(docPath);
          if (element) {
            event.preventDefault();
            const reduceMotion = window.matchMedia?.("(prefers-reduced-motion: reduce)").matches ?? false;
            element.scrollIntoView({ behavior: reduceMotion ? "auto" : "smooth", block: "start" });
            // Keep the document in the URL while exposing the heading hash, so
            // the address bar is the same shareable link the copy control writes.
            const url = new URL(window.location.href);
            url.searchParams.set("doc", activeDocPath);
            url.hash = docPath;
            window.history.replaceState(window.history.state, "", url);
          }
        }
        return;
      }
      const query = hashAndQuery.includes("?") ? hashAndQuery.slice(hashAndQuery.indexOf("?") + 1) : "";
      event.preventDefault();
      event.stopPropagation();
      selectDoc(query ? `${docPath}?${query}` : docPath);
    };

    document.addEventListener("click", onClick, true);
    return () => document.removeEventListener("click", onClick, true);
  }, [activeDocPath, visibleDocs, selectDoc]);

  const mdxComponents = useMemo(
    () => ({
      h1: ({ color: _color, ...props }: React.ComponentProps<"h1">) => (
        <Text type={TextTypes.Heading4} tag="h1" className="docs-h1" {...props} />
      ),
      h2: ({ color: _color, id, children, ...props }: React.ComponentProps<"h2">) => (
        <Text type={TextTypes.Heading5} tag="h2" className="docs-h2 docs-heading" bold id={id} {...props}>
          {id ? (
            <DocsHeadingAnchor id={id} label={reactNodeText(children)} docsPath={activeDocPath} />
          ) : null}
          {children}
        </Text>
      ),
      h3: ({ color: _color, id, children, ...props }: React.ComponentProps<"h3">) => (
        <Text type={TextTypes.Heading6} tag="h3" className="docs-h3 docs-heading" bold id={id} {...props}>
          {id ? (
            <DocsHeadingAnchor id={id} label={reactNodeText(children)} docsPath={activeDocPath} />
          ) : null}
          {children}
        </Text>
      ),
      h4: ({ color: _color, id, children, ...props }: React.ComponentProps<"h4">) => (
        <Text type={TextTypes.Body4} tag="h4" className="docs-h4 docs-heading" bold id={id} {...props}>
          {id ? (
            <DocsHeadingAnchor id={id} label={reactNodeText(children)} docsPath={activeDocPath} />
          ) : null}
          {children}
        </Text>
      ),
      p: ({ color: _color, ...props }: React.ComponentProps<"p">) => (
        <Text type={TextTypes.Body5} tag="p" color="muted" className="docs-p" {...props} />
      ),
      ul: (props: React.ComponentProps<"ul">) => <ul className="docs-ul" {...props} />,
      ol: (props: React.ComponentProps<"ol">) => <ol className="docs-ol" {...props} />,
      li: ({ color: _color, ...props }: React.ComponentProps<"li">) => (
        <Text type={TextTypes.Body5} tag="li" color="muted" className="docs-li" {...props} />
      ),
      a: (props: React.ComponentProps<"a">) => <a className="docs-a" {...props} />,
      code: ({ className, ...props }: React.ComponentProps<"code">) => (
        <code className={["docs-code", className].filter(Boolean).join(" ")} {...props} />
      ),
      pre: (props: React.ComponentProps<"pre">) => (
        <DocsCodeBlock className={props.className}>{props.children}</DocsCodeBlock>
      ),
      table: (props: React.ComponentProps<"table">) => (
        <div className="docs-table-wrap">
          <table className="docs-table" {...props} />
        </div>
      ),
      blockquote: (props: React.ComponentProps<"blockquote">) => (
        <blockquote className="docs-blockquote" {...props} />
      ),
      hr: (props: React.ComponentProps<"hr">) => <hr className="docs-hr" {...props} />,
      // Configuration snippets render YAML and JSON from one data source; see
      // components/docs/configExamples.ts and the Core Concepts config guide.
      ConfigExample,
      ConfigExampleSelector,
      DocsIndex,
    }),
    [activeDocPath],
  );

  return (
    <DocsLayout activeDocPath={activeDocPath} onSelect={selectDoc}>
      {activeDoc ? (
        <article className="docs-content">
          {gateReason === "none" ? (
            <header className="docs-article-header">
              <div className="flex flex-wrap items-start justify-between gap-3">
                <div className="min-w-0">
                  <div className="mb-2 flex items-center gap-2 text-[10px] font-semibold uppercase tracking-[0.18em] text-[#36a9e0]">
                    <span aria-hidden="true" className="h-1.5 w-6 rounded-full bg-gradient-to-r from-[#22c55e] to-[#36a9e0]" />
                    Documentation
                  </div>
                  <Text type={TextTypes.Heading4} tag="h1" className="docs-h1">
                    {activeDoc.title}
                  </Text>
                  {activeDoc.description ? (
                    <Text type={TextTypes.Body5} tag="p" color="muted" className="docs-p">
                      {activeDoc.description}
                    </Text>
                  ) : null}
                </div>
              </div>
            </header>
          ) : null}
          {gateReason === "none" ? (
            <ActiveDoc components={mdxComponents} />
          ) : (
            <DocsAccessNotice reason={gateReason} />
          )}
        </article>
      ) : (
        <Text type={TextTypes.Body5} color="muted">
          No visible documentation found.
        </Text>
      )}
    </DocsLayout>
  );
}
