import { expect, test, type Page } from "@playwright/test";

import { appURL, becomeGuest, ssoEnabled as enabled, poolUser, signUpAtProvider, uniqueEmail, uniqueName, uniquePassword, providerURL } from "./support";

// Poll options: results visibility, anonymous voting, vote changes, closing and
// reopening, and signed-in-only polls with the guest upgrade returning to the
// poll. Opt-in like the other specs: POLLVOTR_SSO_E2E=1 (make e2e).
test.describe("poll options", () => {
  test.skip(!enabled, "set POLLVOTR_SSO_E2E=1 (make e2e) to run the browser specs");
  test.describe.configure({ mode: "serial" });

  async function createPoll(page: Page, question: string, fill: (page: Page) => Promise<void>): Promise<string> {
    await page.goto(`${appURL}/en/polls/new`);
    await page.getByLabel("Question").fill(question);
    await page.getByLabel("Option 1", { exact: true }).fill("Pizza");
    await page.getByLabel("Option 2", { exact: true }).fill("Sushi");
    await fill(page);
    await page.getByTestId("poll-submit").click();
    await expect(page.getByRole("heading", { level: 1, name: question })).toBeVisible();
    return page.getByTestId("poll-share-link").inputValue();
  }

  test("results after closing, anonymous, no vote changes, close and reopen", async ({ browser }) => {
    const creator = await becomeGuest(browser);
    const question = uniqueName("Options");
    const link = await createPoll(creator.page, question, async (page) => {
      await expect(page.getByText("Anonymous hides voter names from everyone, including you")).toBeVisible();
      await page.getByLabel("Results visible").selectOption("after_close");
      await page.getByLabel("Anonymous: names are not shown").check();
      await page.getByLabel("Not allowed", { exact: true }).check();
    });
    await expect(creator.page.getByTestId("poll-anonymous")).toBeVisible();

    // A visitor votes without giving a name; the results stay hidden and the
    // vote is final.
    const voterContext = await browser.newContext();
    const voter = await voterContext.newPage();
    await voter.goto(link);
    await expect(voter.getByLabel("Your name")).toHaveCount(0);
    await voter.getByRole("radio", { name: "Pizza" }).check();
    await voter.getByTestId("vote-submit").click();
    await expect(voter.getByText("The results are shown when the poll closes.")).toBeVisible();
    await expect(voter.getByText("This poll does not allow changing votes.")).toBeVisible();
    await expect(voter.getByTestId("vote-form")).toHaveCount(0);

    // The creator closes the poll: results show, without names.
    await creator.page.getByTestId("poll-close").click();
    await expect(creator.page.getByTestId("poll-closed")).toBeVisible();
    await voter.reload();
    await expect(voter.getByTestId("poll-closed")).toBeVisible();
    await expect(voter.getByTestId("poll-total")).toHaveText("Voters: 1");
    await expect(voter.getByTestId("poll-result").filter({ hasText: "Pizza" }).getByTestId("poll-result-count")).toHaveText("1 (100%)");
    await expect(voter.getByText("Unnamed")).toHaveCount(0);

    // A closed poll refuses votes on the server too: the visitor's form is gone.
    const other = await browser.newContext();
    const otherPage = await other.newPage();
    await otherPage.goto(link);
    await expect(otherPage.getByTestId("vote-form")).toHaveCount(0);
    await other.close();

    // Reopening hides the results again and accepts votes.
    await creator.page.getByTestId("poll-reopen").click();
    await expect(creator.page.getByTestId("poll-closed")).toHaveCount(0);
    await voter.reload();
    await expect(voter.getByText("The results are shown when the poll closes.")).toBeVisible();

    // Settings: results always visible, with a deadline in the future.
    await creator.page.getByTestId("poll-settings-link").click();
    await creator.page.getByLabel("Results visible").selectOption("always");
    await creator.page.getByLabel("Deadline (UTC, optional)").fill("2099-01-02T03:04");
    await creator.page.getByTestId("poll-settings-submit").click();
    await expect(creator.page.getByTestId("poll-deadline")).toContainText("2099-01-02 03:04 UTC");
    await voter.reload();
    await expect(voter.getByTestId("poll-total")).toHaveText("Voters: 1");

    // A deadline in the past is refused.
    await creator.page.getByTestId("poll-settings-link").click();
    await creator.page.getByLabel("Deadline (UTC, optional)").fill("2001-01-02T03:04");
    await creator.page.getByTestId("poll-settings-submit").click();
    await expect(creator.page.getByText("Enter a deadline in the future").first()).toBeVisible();

    // Only the creator manages the poll.
    const denied = await voter.goto(`${link}/settings`);
    expect(denied?.status()).toBe(403);

    await voterContext.close();
    await creator.context.close();
  });

  test("signed-in only: a guest signs in and returns to the poll", async ({ browser }) => {
    const creator = await becomeGuest(browser);
    const question = uniqueName("Members");
    const link = await createPoll(creator.page, question, async (page) => {
      await page.getByLabel("Signed-in accounts only").check();
    });
    await expect(creator.page.getByTestId("poll-signed-in-only")).toBeVisible();

    // A visitor sees the poll and a sign-in button, not the vote form.
    const visitorContext = await browser.newContext();
    const visitor = await visitorContext.newPage();
    await visitor.goto(link);
    await expect(visitor.getByTestId("vote-sign-in")).toBeVisible();
    await expect(visitor.getByTestId("vote-form")).toHaveCount(0);
    await visitorContext.close();

    // A guest signs in through the upgrade and lands on the poll again.
    const guest = await becomeGuest(browser);
    await guest.page.goto(link);
    await guest.page.getByTestId("vote-sign-in").click();
    await expect(guest.page).toHaveURL(`${appURL}/en/guest/upgrade`);
    await guest.page.getByTestId("guest-upgrade-sso").click();
    await expect(guest.page).toHaveURL(`${providerURL}/en/sign-in`);
    await signUpAtProvider(guest.page, uniqueEmail("pollvotr-options"), uniquePassword());
    await expect(guest.page).toHaveURL(link);
    await expect(guest.page.getByTestId("vote-sign-in")).toHaveCount(0);
    await guest.page.getByRole("radio", { name: "Sushi" }).check();
    const name = guest.page.getByLabel("Your name");
    if (await name.count()) await name.fill(uniqueName("Sam"));
    await guest.page.getByTestId("vote-submit").click();
    await expect(guest.page.getByTestId("poll-total")).toHaveText("Voters: 1");

    // A signed-in account from the pool votes directly.
    const member = await poolUser(browser, "member");
    await member.page.goto(link);
    await expect(member.page.getByTestId("vote-sign-in")).toHaveCount(0);
    await member.page.getByRole("radio", { name: "Pizza" }).check();
    const memberName = member.page.getByLabel("Your name");
    if (await memberName.count()) await memberName.fill(uniqueName("Mia"));
    await member.page.getByTestId("vote-submit").click();
    await expect(member.page.getByTestId("poll-total")).toHaveText("Voters: 2");

    await member.context.close();
    await guest.context.close();
    await creator.context.close();
  });
});
