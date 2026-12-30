import React from "react";
import { cn } from "../../lib/utils";

/** Placeholder shared with the backend tool-init redaction. */
export const REDACTED_SECRET_PLACEHOLDER = "••••••••";

const SENSITIVE_SUFFIXES = [
  "_token",
  "_password",
  "_passwd",
  "_secret",
  "_api_key",
  "_apikey",
  "_private_key",
  "_credential",
  "_credentials",
];

const SENSITIVE_KEYS = new Set([
  "token",
  "access_token",
  "api_token",
  "auth_token",
  "oauth_token",
  "refresh_token",
  "bearer_token",
  "git_token",
  "forgejo_token",
  "github_token",
  "password",
  "passwd",
  "secret",
  "client_secret",
  "api_key",
  "apikey",
  "private_key",
  "credential",
  "credentials",
  "authorization",
]);

/** Mirrors backend/toolinitsecret.IsSensitiveKey for defensive UI masking. */
export function isSensitiveConfigKey(key: string): boolean {
  const normalized = String(key || "").trim().toLowerCase();
  if (!normalized) return false;
  if (SENSITIVE_KEYS.has(normalized)) return true;
  return SENSITIVE_SUFFIXES.some((suffix) => normalized.endsWith(suffix));
}

/** Returns a deep copy with secret-looking leaves replaced by the placeholder. */
export function maskSensitiveConfig(value: unknown): unknown {
  if (Array.isArray(value)) {
    return value.map((item) => maskSensitiveConfig(item));
  }
  if (value && typeof value === "object") {
    const out: Record<string, unknown> = {};
    for (const [key, nested] of Object.entries(value as Record<string, unknown>)) {
      if (isSensitiveConfigKey(key)) {
        if (typeof nested === "string" && nested.trim() === "") {
          out[key] = "";
        } else if (nested == null) {
          out[key] = nested;
        } else {
          out[key] = REDACTED_SECRET_PLACEHOLDER;
        }
        continue;
      }
      out[key] = maskSensitiveConfig(nested);
    }
    return out;
  }
  return value;
}

function summarizeValue(value: unknown): string {
  if (Array.isArray(value)) return `[${value.length}]`;
  if (value && typeof value === "object") return `{${Object.keys(value as Record<string, unknown>).length}}`;
  return "";
}

function PrimitiveValue({ value, masked }: { value: unknown; masked?: boolean }) {
  if (value === null) {
    return <span className="italic text-muted-foreground">null</span>;
  }
  if (typeof value === "string") {
    if (masked) {
      return <span className="font-mono text-amber-600 dark:text-amber-300">“{REDACTED_SECRET_PLACEHOLDER}” (redacted)</span>;
    }
    return <span className="break-words text-emerald-700 dark:text-emerald-300">{JSON.stringify(value)}</span>;
  }
  if (typeof value === "number") {
    return <span className="text-sky-700 dark:text-sky-300">{String(value)}</span>;
  }
  if (typeof value === "boolean") {
    return <span className="text-violet-700 dark:text-violet-300">{String(value)}</span>;
  }
  return <span className="text-muted-foreground">{String(value)}</span>;
}

interface JsonNodeProps {
  label?: string;
  value: unknown;
  depth: number;
  maskSecrets: boolean;
  isLast?: boolean;
}

function JsonNode({ label, value, depth, maskSecrets, isLast = true }: JsonNodeProps) {
  const maskedLeaf = Boolean(maskSecrets && label && isSensitiveConfigKey(label));
  if (value === null || typeof value !== "object") {
    return (
      <div className="flex min-w-0 items-baseline gap-1.5 font-mono text-xs leading-5">
        {label !== undefined ? <span className="shrink-0 text-muted-foreground">{label}:</span> : null}
        <PrimitiveValue value={value} masked={maskedLeaf} />
        {!isLast ? <span className="text-muted-foreground">,</span> : null}
      </div>
    );
  }

  const isArray = Array.isArray(value);
  const entries = isArray
    ? (value as unknown[]).map((item, idx) => [String(idx), item] as const)
    : Object.entries(value as Record<string, unknown>);
  const openBrace = isArray ? "[" : "{";
  const closeBrace = isArray ? "]" : "}";
  const summary = summarizeValue(value);

  if (entries.length === 0) {
    return (
      <div className="flex min-w-0 items-baseline gap-1.5 font-mono text-xs leading-5">
        {label !== undefined ? <span className="shrink-0 text-muted-foreground">{label}:</span> : null}
        <span className="text-muted-foreground">{openBrace}{closeBrace}</span>
        {!isLast ? <span className="text-muted-foreground">,</span> : null}
      </div>
    );
  }

  return (
    <details
      open={depth < 2}
      className="group min-w-0 font-mono text-xs leading-5"
    >
      <summary className="flex cursor-pointer list-none items-center gap-1.5 rounded px-1 hover:bg-muted/50">
        <span aria-hidden className="inline-block w-3 shrink-0 text-muted-foreground transition-transform group-open:rotate-90">▸</span>
        {label !== undefined ? <span className="shrink-0 text-muted-foreground">{label}:</span> : null}
        <span className="text-muted-foreground">{openBrace}</span>
        <span className="text-[10px] text-muted-foreground">{summary}</span>
        <span className="text-muted-foreground">{closeBrace}</span>
        {!isLast ? <span className="text-muted-foreground">,</span> : null}
      </summary>
      <div className="ml-2 border-l border-border/60 pl-2">
        {entries.map(([key, nested], idx) => (
          <JsonNode
            key={`${key}-${idx}`}
            label={isArray ? undefined : key}
            value={maskedLeaf ? REDACTED_SECRET_PLACEHOLDER : nested}
            depth={depth + 1}
            maskSecrets={maskSecrets}
            isLast={idx === entries.length - 1}
          />
        ))}
      </div>
    </details>
  );
}

export function ChatJsonTree({
  value,
  className,
  defaultMasked = true,
}: {
  value: unknown;
  className?: string;
  defaultMasked?: boolean;
}) {
  return (
    <div
      className={cn(
        "max-h-80 overflow-auto rounded-lg border border-border/60 bg-muted/20 p-2.5",
        className,
      )}
    >
      <JsonNode value={value} depth={0} maskSecrets={defaultMasked} />
    </div>
  );
}

export default ChatJsonTree;
