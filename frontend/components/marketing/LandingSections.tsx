import React from "react"

// Long-form marketing sections that sit below the cinematic landing hero
// (`components/sections/LandingPage.tsx`). ci#1314 asks the landing surface to
// read like a business landing page — more sub-sections and extra information —
// while everything the hero already renders stays untouched. Nothing here is
// session dependent: the page is server rendered, so the copy must not desync
// between the static HTML and the hydrated client.
//
// All visual primitives come from `layouts/tailwind.css`
// (`marketing-surface`, `marketing-fade-up`/`marketing-stagger-*`,
// `marketing-gradient-text`, `marketing-card`, `marketing-pill`,
// `landing-float`), and every one of them is neutralised under
// `prefers-reduced-motion: reduce`.

type NavigateTo = (to: string) => void

const REPOSITORY_URL = "https://git.msgmate.io/open-chat/open-chat-go"
// In-app routes: `/docs` ships with the frontend, `/sign-up` and `/login` are the
// same destinations the landing hero already uses.
const DOCS_PATH = "/docs"
const LOGIN_PATH = "/login"

const TRUST_SIGNALS: { label: string; detail: string }[] = [
  { label: "AGPL-3.0-or-later", detail: "Copyleft, no open-core bait and switch" },
  { label: "Go backend", detail: "One binary, one container, no JVM or Node runtime" },
  { label: "17th generation", detail: "Rebuilt from the lessons of 16 predecessors" },
  { label: "Self-hosted", detail: "Your server, your database, your keys" },
]

const VALUE_PROPS: { icon: string; title: string; body: string }[] = [
  {
    icon: "🔓",
    title: "Open source end to end",
    body: "The server, the web client and the mobile client live in one AGPL repository. There is no closed enterprise tier holding back the parts you actually need.",
  },
  {
    icon: "🧠",
    title: "Bring your own models",
    body: "Providers are pluggable. Talk to hosted APIs, a local inference box or an internal gateway — an organisation-wide default endpoint is just a setting, not a fork.",
  },
  {
    icon: "🧩",
    title: "Integrations, not plugins",
    body: "Tools and integrations are separate repositories that ship their own pages and endpoints, so a deployment only carries the surface it needs.",
  },
  {
    icon: "📱",
    title: "Same chat on every screen",
    body: "Web, PWA and the native mobile shell render the same conversation, the same integrations and the same history — no second-class mobile client.",
  },
]

const CAPABILITIES: { title: string; body: string }[] = [
  {
    title: "Multi-turn chat with tools",
    body: "Streaming responses, tool calls, confirmations and a timeline that keeps every step of a turn auditable.",
  },
  {
    title: "Bots & automation",
    body: "Persistent bots run loops, answer on their own and hand control back to you when they need a decision.",
  },
  {
    title: "Git & code workflows",
    body: "Sessions, workspaces and pull-request helpers are first-class integrations, not an afterthought in a sidebar.",
  },
  {
    title: "Sharing & publishing",
    body: "Share an interaction as a read-only page with the exact renderer that produced it.",
  },
  {
    title: "Accounts you control",
    body: "Sessions, access tokens, 2FA, admin approval and impersonation are built into the server.",
  },
  {
    title: "Operator friendly",
    body: "Runtime configuration, queues, notifications and integrations are inspectable from the same UI.",
  },
]

const SIGN_UP_PATH = "/sign-up"

const STEPS: { step: string; title: string; body: string }[] = [
  {
    step: "01",
    title: "Run it",
    body: "Start the container (or the Go binary) next to the database you already operate. No external control plane is required.",
  },
  {
    step: "02",
    title: "Connect models",
    body: "Point the server at your providers — hosted, self-hosted or both — and pick the defaults your users should get.",
  },
  {
    step: "03",
    title: "Invite people",
    body: "Open sign-ups, admin-approved accounts or SSO-style flows, then add the integrations your team actually uses.",
  },
]

function SectionHeading({
  id,
  eyebrow,
  title,
  lead,
}: {
  id: string
  eyebrow: string
  title: string
  lead?: string
}) {
  return (
    <div className="mx-auto mb-10 max-w-3xl text-center">
      <p className="mb-2 text-xs font-semibold uppercase tracking-[0.2em] text-muted-foreground">
        {eyebrow}
      </p>
      <h2 id={id} className="text-2xl font-bold tracking-tight text-foreground md:text-4xl">
        {title}
      </h2>
      {lead && <p className="mt-3 text-base text-muted-foreground md:text-lg">{lead}</p>}
    </div>
  )
}

export function LandingTrustBand() {
  return (
    <section
      aria-label="Project at a glance"
      className="border-y border-border/60 bg-background/60"
    >
      <ul className="mx-auto grid w-full max-w-6xl grid-cols-2 gap-4 px-4 py-8 md:grid-cols-4 md:px-6">
        {TRUST_SIGNALS.map((signal, index) => (
          <li
            key={signal.label}
            className={`marketing-fade-up marketing-stagger-${Math.min(index + 1, 4)}`}
          >
            <div className="text-sm font-semibold text-foreground">{signal.label}</div>
            <div className="mt-1 text-xs leading-relaxed text-muted-foreground">
              {signal.detail}
            </div>
          </li>
        ))}
      </ul>
    </section>
  )
}

export function LandingValueProps() {
  return (
    <section aria-labelledby="landing-value-props" className="px-4 py-14 md:px-6 md:py-20">
      <div className="mx-auto w-full max-w-6xl">
        <SectionHeading
          id="landing-value-props"
          eyebrow="Why Open-Chat"
          title="A chat surface you can actually own"
          lead="Open-Chat Go is the 17th generation of a chat project that has always put self-hosting and open standards first."
        />
        <div className="grid gap-4 md:grid-cols-2 lg:grid-cols-4">
          {VALUE_PROPS.map((item, index) => (
            <article
              key={item.title}
              className={`marketing-card marketing-fade-up marketing-stagger-${Math.min(index + 1, 4)}`}
            >
              <div className="mb-3 text-2xl leading-none" aria-hidden="true">
                {item.icon}
              </div>
              <h3 className="text-base font-semibold text-foreground">{item.title}</h3>
              <p className="mt-2 text-sm leading-relaxed text-muted-foreground">{item.body}</p>
            </article>
          ))}
        </div>
      </div>
    </section>
  )
}

export function LandingCapabilities() {
  return (
    <section
      aria-labelledby="landing-capabilities"
      className="border-y border-border/60 bg-secondary/40 px-4 py-14 md:px-6 md:py-20"
    >
      <div className="mx-auto w-full max-w-6xl">
        <SectionHeading
          id="landing-capabilities"
          eyebrow="Capabilities"
          title="What you get out of the box"
          lead="Everything below ships with the server — no paid add-ons, no separate license key."
        />
        <ul className="grid gap-4 md:grid-cols-2 lg:grid-cols-3">
          {CAPABILITIES.map((item) => (
            <li key={item.title} className="marketing-card">
              <h3 className="text-sm font-semibold text-foreground">{item.title}</h3>
              <p className="mt-2 text-sm leading-relaxed text-muted-foreground">{item.body}</p>
            </li>
          ))}
        </ul>
      </div>
    </section>
  )
}

export function LandingHowItWorks() {
  return (
    <section aria-labelledby="landing-how-it-works" className="px-4 py-14 md:px-6 md:py-20">
      <div className="mx-auto w-full max-w-6xl">
        <SectionHeading
          id="landing-how-it-works"
          eyebrow="Getting started"
          title="Three steps to a running instance"
          lead="The repository ships the container, the configuration and the documentation; you bring the infrastructure."
        />
        <ol className="grid gap-4 md:grid-cols-3">
          {STEPS.map((item, index) => (
            <li
              key={item.step}
              className={`marketing-card marketing-fade-up marketing-stagger-${Math.min(index + 1, 4)}`}
            >
              <div className="marketing-gradient-text text-2xl font-black tracking-tight">
                {item.step}
              </div>
              <h3 className="mt-2 text-base font-semibold text-foreground">{item.title}</h3>
              <p className="mt-2 text-sm leading-relaxed text-muted-foreground">{item.body}</p>
            </li>
          ))}
        </ol>
      </div>
    </section>
  )
}

export function LandingExplore({ navigateTo }: { navigateTo?: NavigateTo }) {
  const links: { label: string; href: string; external?: boolean }[] = [
    { label: "Software comparison", href: "/compare" },
    { label: "Team", href: "/team" },
    { label: "Documentation", href: DOCS_PATH },
    { label: "Repository", href: REPOSITORY_URL, external: true },
  ]

  return (
    <section
      aria-labelledby="landing-explore"
      className="border-t border-border/60 bg-background/60 px-4 py-12 md:px-6"
    >
      <div className="mx-auto w-full max-w-6xl">
        <h2
          id="landing-explore"
          className="text-xs font-semibold uppercase tracking-[0.2em] text-muted-foreground"
        >
          Explore
        </h2>
        <ul className="mt-4 flex flex-wrap gap-2">
          {links.map((link) => (
            <li key={link.href}>
              <a
                href={link.href}
                className="marketing-pill inline-flex text-sm"
                target={link.external ? "_blank" : undefined}
                rel={link.external ? "noopener noreferrer" : undefined}
                onClick={
                  link.external || !navigateTo
                    ? undefined
                    : (event) => {
                        event.preventDefault()
                        navigateTo(link.href)
                      }
                }
              >
                {link.label}
              </a>
            </li>
          ))}
        </ul>
      </div>
    </section>
  )
}

// Closing call to action. `navigateTo` keeps in-app routing (prefetch + client
// navigation) while the anchors stay real links so the prerendered HTML works
// without JavaScript.
export function LandingCallToAction({
  navigateTo,
  signupAvailable,
}: {
  navigateTo?: NavigateTo
  signupAvailable?: boolean
}) {
  const primaryHref = signupAvailable ? SIGN_UP_PATH : LOGIN_PATH
  const primaryLabel = signupAvailable ? "Create an account" : "Log in"

  const go = (event: React.MouseEvent<HTMLAnchorElement>, href: string) => {
    if (!navigateTo) {
      return
    }
    event.preventDefault()
    navigateTo(href)
  }

  return (
    <section aria-labelledby="landing-cta" className="px-4 pb-16 pt-6 md:px-6 md:pb-24">
      <div className="marketing-surface mx-auto w-full max-w-4xl rounded-3xl border border-border/60 bg-card/70 p-8 text-center backdrop-blur-sm md:p-12">
        <span aria-hidden="true" className="landing-float mx-auto mb-4 block text-3xl leading-none">
          💬
        </span>
        <h2
          id="landing-cta"
          className="text-2xl font-bold tracking-tight text-foreground md:text-3xl"
        >
          Run your own chat, on your own server
        </h2>
        <p className="mx-auto mt-3 max-w-2xl text-sm leading-relaxed text-muted-foreground md:text-base">
          Clone the repository, point it at a model provider and you have a private,
          AGPL-licensed chat workspace with tools, bots and integrations — the same
          information as above, without a hosted middleman.
        </p>
        <div className="mt-6 flex flex-wrap items-center justify-center gap-3">
          <a
            href={primaryHref}
            className="inline-flex items-center justify-center rounded-full bg-primary px-5 py-2.5 text-sm font-semibold text-primary-foreground transition-colors duration-200 hover:bg-primary/90 focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring focus-visible:ring-offset-2 focus-visible:ring-offset-background"
            onClick={(event) => go(event, primaryHref)}
          >
            {primaryLabel}
          </a>
          <a
            href={DOCS_PATH}
            className="inline-flex items-center justify-center rounded-full border border-border/60 px-5 py-2.5 text-sm font-semibold text-foreground transition-colors duration-200 hover:bg-accent hover:text-accent-foreground focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring focus-visible:ring-offset-2 focus-visible:ring-offset-background"
          >
            Read the docs
          </a>
          <a
            href={REPOSITORY_URL}
            target="_blank"
            rel="noopener noreferrer"
            className="inline-flex items-center justify-center rounded-full px-5 py-2.5 text-sm font-semibold text-muted-foreground transition-colors duration-200 hover:text-foreground focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring focus-visible:ring-offset-2 focus-visible:ring-offset-background"
          >
            View source
          </a>
        </div>
      </div>
    </section>
  )
}

// The full marketing tail, in reading order, rendered below the hero.
export function LandingMarketingSections({
  navigateTo,
  signupAvailable,
}: {
  navigateTo?: NavigateTo
  signupAvailable?: boolean
}) {
  return (
    <div className="marketing-surface w-full bg-background text-foreground">
      <LandingTrustBand />
      <LandingValueProps />
      <LandingCapabilities />
      <LandingHowItWorks />
      <LandingExplore navigateTo={navigateTo} />
      <LandingCallToAction navigateTo={navigateTo} signupAvailable={signupAvailable} />
    </div>
  )
}
