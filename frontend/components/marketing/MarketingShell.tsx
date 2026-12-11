import React from "react"
import { navigate } from "vike/client/router"

// Shared chrome for the public marketing pages (`/overview`, `/compare`,
// `/team`). It deliberately has no data dependencies: the pages are
// prerendered at build time, so anything session-dependent would desync the
// static HTML from the hydrated client.
const NAV: { label: string; href: string }[] = [
  { label: "Overview", href: "/overview" },
  { label: "Comparison", href: "/compare" },
  { label: "Team", href: "/team" },
  { label: "Docs", href: "/docs" },
]

const buttonBase =
  "inline-flex items-center justify-center gap-2 rounded-full px-5 py-2.5 text-sm font-semibold transition-colors duration-200 focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring focus-visible:ring-offset-2 focus-visible:ring-offset-background"

const buttonVariants = {
  primary:
    "bg-primary text-primary-foreground shadow-sm hover:bg-primary/90",
  secondary:
    "border border-border/60 bg-background/70 text-foreground hover:bg-accent hover:text-accent-foreground",
  ghost:
    "text-muted-foreground hover:bg-accent hover:text-accent-foreground",
} as const

export function MarketingButton({
  href,
  children,
  variant = "primary",
  testId,
  external = false,
}: {
  href: string
  children: React.ReactNode
  variant?: keyof typeof buttonVariants
  testId?: string
  external?: boolean
}) {
  const className = `${buttonBase} ${buttonVariants[variant]}`
  if (external) {
    return (
      <a
        href={href}
        className={className}
        data-testid={testId}
        target="_blank"
        rel="noopener noreferrer"
      >
        {children}
      </a>
    )
  }
  return (
    <a
      href={href}
      className={className}
      data-testid={testId}
      onClick={(event) => {
        event.preventDefault()
        navigate(href)
      }}
    >
      {children}
    </a>
  )
}

function MarketingHeader({ active }: { active?: string }) {
  return (
    <header
      data-testid="marketing-header"
      className="sticky top-0 z-50 border-b border-border/50 bg-background/80 backdrop-blur-md"
    >
      <div className="mx-auto flex max-w-6xl flex-wrap items-center gap-x-6 gap-y-3 px-4 py-3 md:px-8">
        <a
          href="/"
          className="text-lg font-bold tracking-tight text-foreground"
          onClick={(event) => {
            event.preventDefault()
            navigate("/")
          }}
        >
          Open-Chat
        </a>
        <nav aria-label="Marketing" className="flex flex-1 flex-wrap items-center gap-1">
          {NAV.map((item) => (
            <a
              key={item.href}
              href={item.href}
              aria-current={active === item.href ? "page" : undefined}
              className={`rounded-full px-3 py-1.5 text-sm transition-colors duration-200 hover:bg-accent hover:text-accent-foreground ${
                active === item.href
                  ? "bg-accent text-accent-foreground"
                  : "text-muted-foreground"
              }`}
              onClick={(event) => {
                event.preventDefault()
                navigate(item.href)
              }}
            >
              {item.label}
            </a>
          ))}
        </nav>
        <div className="flex items-center gap-2">
          <MarketingButton href="/sign-up" variant="secondary" testId="marketing-signup">
            Sign-up
          </MarketingButton>
          <MarketingButton href="/login" testId="marketing-login">
            Open-Chat
          </MarketingButton>
        </div>
      </div>
    </header>
  )
}

function MarketingFooter() {
  return (
    <footer
      data-testid="marketing-footer"
      className="mt-20 border-t border-border/50 bg-secondary/40"
    >
      <div className="mx-auto grid max-w-6xl gap-8 px-4 py-12 md:grid-cols-4 md:px-8">
        <div className="space-y-2">
          <div className="text-base font-bold text-foreground">Open-Chat</div>
          <p className="text-sm text-muted-foreground">
            Service Msgmate.io by TBS. Self-hosted, open source AI chat.
          </p>
          <p className="text-xs text-muted-foreground/80">AGPL-3.0-or-later</p>
        </div>
        <FooterColumn
          title="Product"
          links={[
            { label: "Overview", href: "/overview" },
            { label: "Comparison", href: "/compare" },
            { label: "Start chat", href: "/chat" },
            { label: "Models", href: "/models" },
          ]}
        />
        <FooterColumn
          title="Resources"
          links={[
            { label: "Documentation", href: "/docs" },
            { label: "Tools & integrations", href: "/tools" },
            { label: "Design system", href: "https://msgmate-io.github.io/open-chat-go/" },
            { label: "API reference", href: "/reference" },
          ]}
        />
        <FooterColumn
          title="Project"
          links={[
            { label: "Team", href: "/team" },
            { label: "Repository", href: "https://git.msgmate.io/open-chat/open-chat-go" },
            { label: "Security policy", href: "https://git.msgmate.io/open-chat/open-chat-go/src/branch/dev/SECURITY.md" },
            { label: "License", href: "https://git.msgmate.io/open-chat/open-chat-go/src/branch/dev/LICENSE" },
          ]}
        />
      </div>
    </footer>
  )
}

function FooterColumn({
  title,
  links,
}: {
  title: string
  links: { label: string; href: string }[]
}) {
  return (
    <div className="space-y-2">
      <div className="text-xs font-semibold uppercase tracking-wider text-muted-foreground">
        {title}
      </div>
      <ul className="space-y-1.5">
        {links.map((link) => (
          <li key={link.href}>
            <a
              href={link.href}
              className="text-sm text-foreground/80 transition-colors duration-200 hover:text-foreground"
              target={link.href.startsWith("http") ? "_blank" : undefined}
              rel={link.href.startsWith("http") ? "noopener noreferrer" : undefined}
              onClick={
                link.href.startsWith("http")
                  ? undefined
                  : (event) => {
                      event.preventDefault()
                      navigate(link.href)
                    }
              }
            >
              {link.label}
            </a>
          </li>
        ))}
      </ul>
    </div>
  )
}

export function MarketingShell({
  eyebrow,
  title,
  lead,
  active,
  children,
  testId,
}: {
  eyebrow?: string
  title: string
  lead?: string
  active?: string
  children: React.ReactNode
  testId?: string
}) {
  return (
    <div className="relative min-h-dvh bg-background text-foreground">
      <MarketingHeader active={active} />
      <div className="pointer-events-none absolute inset-x-0 top-0 -z-0 h-[520px] overflow-hidden" aria-hidden="true">
        <span className="absolute -left-24 -top-32 h-[420px] w-[420px] rounded-full bg-primary/20 blur-3xl" />
        <span className="absolute -right-24 top-0 h-[360px] w-[360px] rounded-full bg-accent/40 blur-3xl" />
      </div>
      <main className="relative z-10 mx-auto max-w-6xl px-4 pb-8 md:px-8">
        <section className="py-14 md:py-20" data-testid={testId}>
          {eyebrow && (
            <p className="mb-3 text-xs font-semibold uppercase tracking-[0.2em] text-muted-foreground">
              {eyebrow}
            </p>
          )}
          <h1 className="max-w-3xl text-4xl font-bold leading-tight tracking-tight md:text-6xl">
            {title}
          </h1>
          {lead && (
            <p className="mt-5 max-w-2xl text-lg text-muted-foreground md:text-xl">
              {lead}
            </p>
          )}
        </section>
        {children}
      </main>
      <MarketingFooter />
    </div>
  )
}

export function MarketingCard({
  title,
  children,
  icon,
}: {
  title: string
  children: React.ReactNode
  icon?: React.ReactNode
}) {
  return (
    <div className="rounded-3xl border border-border/60 bg-card/70 p-6 backdrop-blur-sm">
      {icon && <div className="mb-3 text-2xl leading-none">{icon}</div>}
      <h3 className="text-base font-semibold text-foreground">{title}</h3>
      <p className="mt-2 text-sm leading-relaxed text-muted-foreground">{children}</p>
    </div>
  )
}

export function MarketingSectionTitle({
  eyebrow,
  title,
  lead,
}: {
  eyebrow?: string
  title: string
  lead?: string
}) {
  return (
    <div className="mb-8 max-w-3xl">
      {eyebrow && (
        <p className="mb-2 text-xs font-semibold uppercase tracking-[0.2em] text-muted-foreground">
          {eyebrow}
        </p>
      )}
      <h2 className="text-2xl font-bold tracking-tight md:text-4xl">{title}</h2>
      {lead && <p className="mt-3 text-base text-muted-foreground md:text-lg">{lead}</p>}
    </div>
  )
}
