import logoUrl from "../assets/logo.png?inline"
import type { IntegrationFrontendAttributionConfig } from "../lib/frontend-extensions"

/**
 * Generic low-key corner attribution note supplied by a registered frontend
 * extension. Rendered only when the extension provides an attribution config.
 */
export function IntegrationFrontendAttribution({
  attribution,
  className = "",
}: {
  attribution?: IntegrationFrontendAttributionConfig | null
  className?: string
}) {
  if (!attribution) {
    return null
  }

  return (
    <span
      data-integration-frontend-skip
      data-slot="integration-frontend-attribution"
      className={`inline-flex items-center leading-none ${className}`}
    >
      <a
        href={attribution.href}
        target="_blank"
        rel="noreferrer"
        className="inline-flex items-center gap-1 rounded-sm text-[10px] leading-none text-muted-foreground/40 transition-colors hover:text-muted-foreground focus-visible:text-muted-foreground"
      >
        <img
          src={attribution.iconUrl ?? logoUrl}
          alt=""
          aria-hidden="true"
          className="h-2.5 w-2.5 object-contain opacity-40"
        />
        <span>{attribution.label}</span>
      </a>
    </span>
  )
}
