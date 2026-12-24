import { describe, expect, it } from "vitest";
import { findOverviewBot, overviewBotChatPath } from "./integrationOverviewBots";

const defaultBot = {
  username: "computer-use-bot",
  name: "computer_use_bot",
};

describe("integration overview default bot resolution", () => {
  it("matches a bot by username or runtime name and returns its new-chat path", () => {
    const rows = [
      { uuid: "other", bot_username: "other-bot", name: "other_bot", bot_contact_token: "other-token" },
      {
        uuid: "bot-1",
        bot_username: "computer-use-bot",
        name: "computer_use_bot",
        bot_contact_token: "token with/slash",
        integration_name: "computer_use",
      },
    ];
    const match = findOverviewBot(rows, defaultBot, "computer_use");
    expect(match?.uuid).toBe("bot-1");
    expect(overviewBotChatPath(match)).toBe("/chat/new/token%20with%2Fslash");
  });

  it("prefers the record declared by the current integration", () => {
    const rows = [
      {
        uuid: "personal",
        bot_username: "computer-use-bot",
        name: "computer_use_bot",
        bot_contact_token: "personal-token",
        integration_name: "",
      },
      {
        uuid: "default",
        bot_username: "computer-use-bot",
        name: "computer_use_bot",
        bot_contact_token: "default-token",
        integration_name: "computer_use",
      },
    ];
    expect(findOverviewBot(rows, defaultBot, "computer_use")?.uuid).toBe("default");
  });

  it("returns undefined for unreadable, missing, or inactive bots", () => {
    expect(findOverviewBot(undefined, defaultBot)).toBeUndefined();
    expect(
      findOverviewBot(
        [{ uuid: "private", bot_username: "someone-else", name: "someone_else", bot_contact_token: "secret" }],
        defaultBot,
        "computer_use",
      ),
    ).toBeUndefined();
    expect(
      findOverviewBot(
        [
          {
            uuid: "inactive",
            bot_username: "computer-use-bot",
            name: "computer_use_bot",
            bot_contact_token: "secret",
            is_active: false,
          },
        ],
        defaultBot,
        "computer_use",
      ),
    ).toBeUndefined();
  });

  it("never builds a chat path without a contact token", () => {
    expect(overviewBotChatPath(undefined)).toBeNull();
    expect(overviewBotChatPath({ bot_contact_token: "   " })).toBeNull();
    expect(overviewBotChatPath({ bot_contact_token: "abc" })).toBe("/chat/new/abc");
  });
});
