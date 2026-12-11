import React from "react"
import {
  MarketingCard,
  MarketingSectionTitle,
  MarketingShell,
} from "../../components/marketing/MarketingShell"

// Placeholder team page (ci#1314).
//
// The public marketing surface needs a real `/team` sub-route so the header and
// footer navigation never lead to a 404. The roster copy is maintained outside
// the repository, so this route ships the layout and describes the roles
// honestly instead of inventing names. It has no data dependencies and renders
// fine from prerendered HTML (see `PublicRoutes` in backend/server/middleware.go).

type TeamRole = {
  role: string
  focus: string
  blurb: string
}

const TEAM_ROLES: TeamRole[] = [
  {
    role: "Maintainer",
    focus: "Platform, agent runtime, release engineering",
    blurb:
      "Owns the backend services, the MCP tool layer and the coding sandbox that turns a chat into a working repository.",
  },
  {
    role: "Frontend",
    focus: "Chat UI, marketing surface, accessibility",
    blurb:
      "Builds the chat experience and the public pages, keeping keyboard navigation and reduced-motion behaviour intact.",
  },
  {
    role: "Integrations",
    focus: "Model gateways, tool providers, federation",
    blurb:
      "Connects new model APIs and tool providers so an instance can be pointed at hosted or self-hosted runtimes.",
  },
]

const WORKING_IN_THE_OPEN = [
  "Every change lands through a pull request against the integration branch and is reviewed before it reaches the deployment branch.",
  "The issue tracker, the CI configuration and the source are publicly readable, so the state of a feature is traceable rather than announced.",
  "Reproducible bug reports and documentation fixes are as useful as patches; both are reviewed the same way.",
]

export default function Page() {
  return (
    <MarketingShell
      eyebrow="Team"
      title="The people behind Open-Chat Go"
      lead="Open-Chat Go is developed in the open by a small maintainer team together with everyone who files issues, reproduces bugs and sends patches."
      active="/team"
      testId="team-page"
    >
      <section aria-label="Roles">
        <MarketingSectionTitle
          eyebrow="Who does what"
          title="Roles, not a roster"
          lead="The names and biographies are published separately; the split of responsibilities below is what the repository actually reflects."
        />
        <div className="grid gap-4 md:grid-cols-3">
          {TEAM_ROLES.map((member) => (
            <MarketingCard key={member.role} title={member.role}>
              {member.focus} - {member.blurb}
            </MarketingCard>
          ))}
        </div>
      </section>

      <section className="mt-16" aria-label="Working in the open">
        <MarketingSectionTitle eyebrow="Project" title="Working in the open" />
        <ul className="max-w-3xl space-y-3 text-sm leading-relaxed text-muted-foreground">
          {WORKING_IN_THE_OPEN.map((item) => (
            <li key={item} className="border-l-2 border-border/60 pl-4">
              {item}
            </li>
          ))}
        </ul>
      </section>
    </MarketingShell>
  )
}
