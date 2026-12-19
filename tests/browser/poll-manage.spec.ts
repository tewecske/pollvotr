import { execFileSync } from "node:child_process";
import { readFileSync } from "node:fs";
import { join } from "node:path";
import { expect, test, type Page } from "@playwright/test";

import { appURL, poolUser, repositoryRoot, ssoEnabled as enabled, uniqueName } from "./support";
import { parseDotEnv } from "./support/env";

// Editing and deleting polls, the administrator poll list, and the creation
// rate limit. Opt-in like the other specs: POLLVOTR_SSO_E2E=1 (make e2e) with
// pollvotr running.
test.describe("manage polls", () => {
  test.skip(!enabled, "set POLLVOTR_SSO_E2E=1 (make e2e) to run the browser specs");
  test.describe.configure({ mode: "serial" });

  async function createChoicePoll(page: Page, title: string, options: string[]): Promise<string> {
    await page.goto(`${appURL}/en/polls/new`);
    await page.getByLabel("Question").fill(title);
    for (const [index, option] of options.entries()) {
      await page.getByLabel(`Option ${index + 1}`, { exact: true }).fill(option);
    }
    await page.getByTestId("poll-submit").click();
    await expect(page.getByRole("heading", { level: 1, name: title })).toBeVisible();
    return page.getByTestId("poll-share-link").inputValue();
  }

  test("creator edits options with a vote count confirmation, then deletes the poll", async ({ browser }) => {
    const creator = await poolUser(browser, "pollcreator");
    const title = uniqueName("Edit");
    const link = await createChoicePoll(creator.page, title, ["Pizza", "Sushi", "Soup"]);

    const voterContext = await browser.newContext();
    const voter = await voterContext.newPage();
    await voter.goto(link);
    await voter.getByRole("radio", { name: "Pizza" }).check();
    await voter.getByLabel("Your name").fill("Vera");
    await voter.getByTestId("vote-submit").click();
    await expect(voter.getByTestId("poll-total")).toHaveText("Voters: 1");

    // Another account may not edit or delete.
    const outsiderContext = await browser.newContext();
    const outsider = await outsiderContext.newPage();
    expect((await outsider.goto(`${appURL}/en/polls`))?.url()).toBe(`${appURL}/en/`);
    await outsiderContext.close();
    // The voter is another (guest) account.
    const pollPath = new URL(link).pathname;
    expect((await voter.goto(`${appURL}${pollPath}/edit`))?.status()).toBe(403);
    expect((await voter.goto(`${appURL}${pollPath}/delete`))?.status()).toBe(403);
    await voter.goto(link);

    // Rename, change an option, add one, and remove the voted Pizza.
    await creator.page.getByTestId("poll-edit-link").click();
    const newTitle = `${title} v2`;
    await creator.page.getByLabel("Question").fill(newTitle);
    await creator.page.getByLabel("Option 2", { exact: true }).fill("Ramen");
    await creator.page.getByLabel("Option 4", { exact: true }).fill("Salad");
    await creator.page.getByLabel("Option 1", { exact: true }).fill("");
    await creator.page.getByTestId("poll-edit-submit").click();

    // The removal needs a confirmation that names the vote count.
    await expect(creator.page.getByTestId("poll-edit-confirm")).toContainText("Pizza (1 vote)");
    await creator.page.getByTestId("poll-edit-submit").click();
    await expect(creator.page.getByTestId("poll-edit-confirm")).toBeVisible();
    await creator.page.getByTestId("poll-edit-confirm-removal").check();
    await creator.page.getByTestId("poll-edit-submit").click();

    await expect(creator.page.getByRole("heading", { level: 1, name: newTitle })).toBeVisible();
    await expect(creator.page.getByTestId("poll-result").locator("span").first()).toBeVisible();
    await expect(creator.page.getByTestId("poll-result")).toHaveCount(3);
    await expect(creator.page.getByTestId("poll-result").filter({ hasText: "Pizza" })).toHaveCount(0);
    await expect(creator.page.getByTestId("poll-result").filter({ hasText: "Ramen" })).toHaveCount(1);
    await expect(creator.page.getByTestId("poll-result").filter({ hasText: "Salad" })).toHaveCount(1);
    await expect(creator.page.getByTestId("poll-total")).toHaveText("Voters: 0");

    // The voter's vote went with the option: the form is open again.
    await voter.reload();
    await expect(voter.getByRole("heading", { level: 1, name: newTitle })).toBeVisible();
    await expect(voter.getByTestId("vote-form")).toBeVisible();
    await expect(voter.getByRole("radio", { name: "Ramen" })).toBeVisible();

    // Removing an option without votes needs no confirmation.
    await creator.page.getByTestId("poll-edit-link").click();
    await creator.page.getByLabel("Option 3", { exact: true }).fill("");
    await creator.page.getByTestId("poll-edit-submit").click();
    await expect(creator.page.getByTestId("poll-result")).toHaveCount(2);

    // Switching to multiple select works; the poll lets a voter pick two.
    await creator.page.getByTestId("poll-edit-link").click();
    await creator.page.getByRole("radio", { name: /^Multiple select/ }).check();
    await creator.page.getByTestId("poll-edit-submit").click();
    await voter.reload();
    await expect(voter.getByTestId("vote-form").getByRole("checkbox")).toHaveCount(2);

    // Delete with a confirmation page.
    await creator.page.getByTestId("poll-delete-link").click();
    await creator.page.getByTestId("poll-delete-confirm").click();
    await expect(creator.page).toHaveURL(`${appURL}/en/polls`);
    await expect(creator.page.getByRole("link", { name: newTitle })).toHaveCount(0);
    expect((await voter.goto(link))?.status()).toBe(404);

    await voterContext.close();
    await creator.context.close();
  });

  test("creator edits the slots of a date poll", async ({ browser }) => {
    const creator = await poolUser(browser, "pollcreator");
    const title = uniqueName("Slots");
    await creator.page.goto(`${appURL}/en/polls/new?kind=date`);
    await creator.page.getByLabel("Event title").fill(title);
    await creator.page.getByLabel("Time zone", { exact: true }).fill("Europe/Budapest");
    await creator.page.getByLabel("Date of slot 1", { exact: true }).fill("2027-03-01");
    await creator.page.getByLabel("Date of slot 2", { exact: true }).fill("2027-03-02");
    await creator.page.getByTestId("poll-submit").click();
    await expect(creator.page.getByTestId("slot-answer")).toHaveCount(2);

    // The creator answers, then moves a slot, adds one, and removes the other.
    await creator.page.getByTestId("slot-answer").first().getByRole("radio", { name: "Yes" }).check();
    if ((await creator.page.getByLabel("Your name").count()) > 0) {
      await creator.page.getByLabel("Your name").fill("Cora");
    }
    await creator.page.getByTestId("vote-submit").click();
    await expect(creator.page.getByTestId("poll-total")).toHaveText("Voters: 1");

    await creator.page.getByTestId("poll-edit-link").click();
    await expect(creator.page.getByTestId("poll-time-zone")).toContainText("Europe/Budapest");
    await creator.page.getByLabel("Date of slot 1", { exact: true }).fill("2027-03-05");
    await creator.page.getByLabel("Start time of slot 1", { exact: true }).fill("10:00");
    await creator.page.getByLabel("Date of slot 3", { exact: true }).fill("2027-03-03");
    await creator.page.getByLabel("Date of slot 2", { exact: true }).fill("");
    await creator.page.getByTestId("poll-edit-submit").click();
    // The removed slot carries the creator's answer, so it asks first.
    await expect(creator.page.getByTestId("poll-edit-confirm")).toContainText("2027-03-02 (1 vote)");
    await creator.page.getByTestId("poll-edit-confirm-removal").check();
    await creator.page.getByTestId("poll-edit-submit").click();
    await expect(creator.page.getByTestId("slot-answer").locator("legend")).toHaveText(["2027-03-03 (all day)", "2027-03-05 10:00"]);
    // The moved slot kept the answer; the new slot counts as no.
    await expect(creator.page.getByTestId("slot-result").filter({ hasText: "2027-03-05" })).toContainText("1");
    await expect(creator.page.getByTestId("poll-total")).toHaveText("Voters: 1");

    // A malformed slot is refused with a message.
    await creator.page.getByTestId("poll-edit-link").click();
    await creator.page.getByLabel("End time of slot 1", { exact: true }).fill("09:00");
    await creator.page.getByLabel("Start time of slot 1", { exact: true }).fill("");
    await creator.page.getByTestId("poll-edit-submit").click();
    await expect(creator.page.getByRole("alert").first()).toBeVisible();
    await creator.context.close();
  });

  // The test creates polls until the account's budget (30 per hour) is spent.
  // A pooled account of its own spends guest creations, which the provider-less
  // guest limit shares with every other spec; budget left over from an earlier
  // run only makes the block come sooner.
  test("poll creation is rate limited per account", async ({ browser }) => {
    test.setTimeout(180_000);
    const creator = await poolUser(browser, "pollflood");
    const title = uniqueName("Limit");
    let blocked = false;
    for (let index = 0; index < 32 && !blocked; index++) {
      await creator.page.goto(`${appURL}/en/polls/new`);
      await creator.page.getByLabel("Question").fill(`${title} ${index}`);
      await creator.page.getByLabel("Option 1", { exact: true }).fill("A");
      await creator.page.getByLabel("Option 2", { exact: true }).fill("B");
      await creator.page.getByTestId("poll-submit").click();
      blocked = await creator.page.getByText("You created too many polls recently").isVisible();
    }
    expect(blocked).toBe(true);
    await creator.context.close();
  });

  test("an administrator lists and deletes any poll", async ({ browser }) => {
    const env = parseDotEnv(readFileSync(join(repositoryRoot, ".env.local"), "utf8"));
    const database = new URL(env.POLLVOTR_DATABASE_URL ?? "").pathname.slice(1);
    const admin = await poolUser(browser, "polladmin");
    try {
      execFileSync("docker", ["exec", "goweb-postgres", "psql", "-U", "goweb", "-d", database, "-c",
        `UPDATE users SET is_admin = TRUE, version = version + 1 WHERE email = lower(btrim('${admin.email.replace(/'/g, "''")}')) AND is_admin = FALSE;`], { stdio: "ignore" });
    } catch {
      test.skip(true, "promoting an administrator needs docker access to goweb-postgres");
    }

    // The pooled member creates the poll, so no guest is spent.
    const creator = await poolUser(browser, "pollmember");
    const title = uniqueName("Admin");
    const link = await createChoicePoll(creator.page, title, ["Yes", "No"]);

    await admin.page.goto(`${appURL}/en/admin/polls`);
    const row = admin.page.locator("tbody tr").filter({ hasText: title });
    await expect(row).toHaveCount(1);
    admin.page.once("dialog", (dialog) => void dialog.accept());
    await row.getByTestId("admin-poll-delete").click();
    await expect(admin.page.getByText("The poll was deleted.")).toBeVisible();
    await expect(admin.page.locator("tbody tr").filter({ hasText: title })).toHaveCount(0);
    expect((await creator.page.goto(link))?.status()).toBe(404);

    // The deletion is in the audit log.
    await admin.page.goto(`${appURL}/en/admin/audit?action=admin.poll.deleted`);
    await expect(admin.page.locator("tbody tr").filter({ hasText: title }).first()).toContainText("admin.poll.deleted");

    // A signed-in account that is not an administrator is turned away.
    expect((await creator.page.goto(`${appURL}/en/admin/polls`))?.status()).toBe(403);
    await creator.context.close();
    await admin.context.close();
  });
});
