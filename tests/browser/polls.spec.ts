import { expect, test } from "@playwright/test";

import { appURL, becomeGuest, ssoEnabled as enabled, uniqueName } from "./support";

// Choice polls: a guest creates a poll, shares its link, a visitor without an
// account votes (becoming a guest on submit), and both see the results.
//
// Opt-in like the other specs: POLLVOTR_SSO_E2E=1 (make e2e) with pollvotr
// running. Guests are enough here, so no provider account is used.
test.describe("choice polls", () => {
  test.skip(!enabled, "set POLLVOTR_SSO_E2E=1 (make e2e) to run the browser specs");

  test("create, share, vote as a guest, see results", async ({ browser }) => {
    const creator = await becomeGuest(browser);
    const question = uniqueName("Lunch");

    await creator.page.getByTestId("home-new-poll").click();
    await expect(creator.page.getByRole("heading", { level: 1, name: "Create a poll" })).toBeVisible();
    await creator.page.getByLabel("Question").fill(question);
    await creator.page.getByLabel("Description (optional)").fill("Where do we eat?");
    await creator.page.getByLabel("Option 1", { exact: true }).fill("Pizza");
    await creator.page.getByLabel("Option 2", { exact: true }).fill("Sushi");
    await creator.page.getByLabel("Option 3", { exact: true }).fill("Soup");
    await creator.page.getByTestId("poll-submit").click();

    // The poll page shows the share link; the creator sees empty results.
    await expect(creator.page.getByRole("heading", { level: 1, name: question })).toBeVisible();
    const link = await creator.page.getByTestId("poll-share-link").inputValue();
    expect(link).toMatch(new RegExp(`^${appURL}/en/p/[0-9A-HJKMNP-TV-Z]{16}$`));
    await expect(creator.page.getByTestId("poll-total")).toHaveText("Voters: 0");
    await creator.page.getByTestId("poll-copy-link").click();
    await expect(creator.page.locator("#poll-copy-status")).toHaveText("Link copied");

    // A visitor without an account opens the link: the poll, but no results yet.
    const visitorContext = await browser.newContext();
    const visitor = await visitorContext.newPage();
    await visitor.goto(link);
    await expect(visitor.getByRole("heading", { level: 1, name: question })).toBeVisible();
    await expect(visitor.getByText("The results are shown after you vote.")).toBeVisible();

    // Submitting without a name is refused and creates nothing.
    await visitor.getByRole("radio", { name: "Sushi" }).check();
    await visitor.getByTestId("vote-submit").click();
    await expect(visitor.getByRole("alert").filter({ hasText: "Enter your name." }).first()).toBeVisible();

    const voter = uniqueName("Vera");
    await visitor.getByRole("radio", { name: "Sushi" }).check();
    await visitor.getByLabel("Your name").fill(voter);
    await visitor.getByTestId("vote-submit").click();

    // Now a guest: the results show with the voter's name and the choice.
    await expect(visitor).toHaveURL(link);
    await expect(visitor.getByTestId("poll-total")).toHaveText("Voters: 1");
    const sushi = visitor.getByTestId("poll-result").filter({ hasText: "Sushi" });
    await expect(sushi.getByTestId("poll-result-count")).toHaveText("1 (100%)");
    await expect(sushi).toContainText(voter);
    await expect(sushi).toContainText("your choice");

    // The vote can be changed, and the poll is under "My polls".
    await visitor.getByRole("radio", { name: "Pizza" }).check();
    await visitor.getByTestId("vote-submit").click();
    await expect(visitor.getByTestId("poll-result").filter({ hasText: "Pizza" }).getByTestId("poll-result-count")).toHaveText("1 (100%)");
    await visitor.goto(`${appURL}/en/polls`);
    await expect(visitor.getByRole("link", { name: question })).toBeVisible();

    // The creator sees the same results and finds the poll under "My polls".
    await creator.page.reload();
    await expect(creator.page.getByTestId("poll-total")).toHaveText("Voters: 1");
    await expect(creator.page.getByTestId("poll-result").filter({ hasText: "Pizza" })).toContainText(voter);
    await creator.page.goto(`${appURL}/en/polls`);
    await expect(creator.page.getByRole("link", { name: question })).toBeVisible();

    // An unknown link is a 404.
    const missing = await visitor.goto(`${appURL}/en/p/0000000000000000`);
    expect(missing?.status()).toBe(404);

    await visitorContext.close();
    await creator.context.close();
  });
});
