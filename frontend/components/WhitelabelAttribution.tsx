import logoUrl from "@/assets/logo.png";
import { WHITELABEL_ATTRIBUTION_HREF, WHITELABEL_ATTRIBUTION_LABEL } from "@/lib/whitelabel";

/**
 * Small "powered by" strip pinned to the bottom of the app shell.
 *
 * It is rendered only while a whitelabel logo override is effective: the
 * private `whitelabel` integration emits the `logo` slot only when that slot is
 * enabled, so a deployment that never configured a logo renders exactly the
 * stock frontend and no attribution at all.
 *
 * `data-whitelabel-skip` keeps the exact-text replacement layer from rewriting
 * the attribution text itself (an admin replacement such as `Open-Chat` ->
 * `Acme` must not mangle it).
 */
export function WhitelabelAttribution({ visible }: { visible: boolean }) {
  if (!visible) {
    return null;
  }

  return (
    <footer
      data-whitelabel-skip
      data-slot="whitelabel-attribution"
      className="flex min-h-6 shrink-0 items-center justify-center border-t border-border/30 bg-background/80 px-3 pb-[env(safe-area-inset-bottom,0px)] text-[11px] leading-none"
    >
      <a
        href={WHITELABEL_ATTRIBUTION_HREF}
        target="_blank"
        rel="noreferrer"
        className="inline-flex items-center gap-1.5 text-muted-foreground transition-colors hover:text-foreground"
      >
        <img
          src={logoUrl}
          alt=""
          aria-hidden="true"
          className="h-3.5 w-3.5 object-contain opacity-70"
        />
        <span>{WHITELABEL_ATTRIBUTION_LABEL}</span>
      </a>
    </footer>
  );
}
