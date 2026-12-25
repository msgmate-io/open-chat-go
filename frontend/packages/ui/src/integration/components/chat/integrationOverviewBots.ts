export type OverviewDefaultBotIdentity = {
  username: string;
  name: string;
};

export type OverviewBotListRow = {
  uuid?: string;
  bot_username?: string;
  name?: string;
  bot_contact_token?: string;
  is_public?: boolean;
  is_active?: boolean;
  integration_name?: string;
};

function normalizeIdentifier(value: unknown): string {
  return String(value ?? "").trim().toLowerCase();
}

/**
 * Resolve a pre-registered/default bot card from the readable bot list returned
 * by GET /api/v1/bots/list?include_public=true. Only readable bots appear in
 * that list, so a missing match means the bot is not visible to the caller and
 * no contact token is ever guessed or exposed.
 */
export function findOverviewBot(
  rows: OverviewBotListRow[] | undefined | null,
  defaultBot: OverviewDefaultBotIdentity,
  integrationName?: string,
): OverviewBotListRow | undefined {
  const wanted = new Set(
    [normalizeIdentifier(defaultBot.username), normalizeIdentifier(defaultBot.name)].filter(Boolean),
  );
  if (wanted.size === 0) return undefined;
  const integration = normalizeIdentifier(integrationName);

  let best: OverviewBotListRow | undefined;
  let bestScore = 0;
  for (const row of rows ?? []) {
    if (!row || row.is_active === false) continue;
    let score = 0;
    if (wanted.has(normalizeIdentifier(row.bot_username))) score += 2;
    if (wanted.has(normalizeIdentifier(row.name))) score += 2;
    if (score === 0) continue;
    if (integration && normalizeIdentifier(row.integration_name) === integration) score += 2;
    if (
      defaultBot.username &&
      normalizeIdentifier(row.bot_username) === normalizeIdentifier(defaultBot.username)
    ) {
      score += 1;
    }
    if (score > bestScore) {
      best = row;
      bestScore = score;
    }
  }
  return best;
}

export function overviewBotChatPath(row: OverviewBotListRow | undefined): string | null {
  const token = String(row?.bot_contact_token ?? "").trim();
  if (!token) return null;
  return `/chat/new/${encodeURIComponent(token)}`;
}
