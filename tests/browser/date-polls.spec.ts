import { expect, test, type Page } from "@playwright/test";

import { appURL, becomeGuest, ssoEnabled as enabled, uniqueName } from "./support";

// Date polls: a guest creates a poll with two slots in a time zone; the creator
// and a visitor answer yes, maybe, and no (the visitor becomes a guest on submit), and the
// results show the counts, the voter by slot table, and the best slot.
//
// Opt-in like the other specs: POLLVOTR_SSO_E2E=1 (make e2e) with pollvotr
// running.
test.describe("date polls", () => {
  test.skip(!enabled, "set POLLVOTR_SSO_E2E=1 (make e2e) to run the browser specs");

  const allDay = "2027-03-01 (all day)";
  const evening = "2027-03-02 18:00–19:30";

  async function answer(page: Page, slot: string, choice: "Yes" | "Maybe" | "No") {
    await page.getByTestId("slot-answer").filter({ hasText: slot }).getByRole("radio", { name: choice }).check();
  }

  test("create, answer as guests, see the table and the best slot", async ({ browser }) => {
    const creator = await becomeGuest(browser);
    const title = uniqueName("Meeting");

    await creator.page.getByTestId("home-new-poll").click();
    await creator.page.getByTestId("poll-kind-date").click();
    await expect(creator.page.getByTestId("poll-form")).toContainText("Time zone");
    await creator.page.getByLabel("Event title").fill(title);
    await creator.page.getByLabel("Time zone", { exact: true }).fill("Europe/Budapest");
    // Slots may be entered in any order; the poll lists them by date and time.
    await creator.page.getByLabel("Date of slot 1", { exact: true }).fill("2027-03-02");
    await creator.page.getByLabel("Start time of slot 1", { exact: true }).fill("18:00");
    await creator.page.getByLabel("End time of slot 1", { exact: true }).fill("19:30");
    await creator.page.getByLabel("Date of slot 2", { exact: true }).fill("2027-03-01");
    await creator.page.getByTestId("poll-submit").click();

    await expect(creator.page.getByRole("heading", { level: 1, name: title })).toBeVisible();
    const link = await creator.page.getByTestId("poll-share-link").inputValue();
    await expect(creator.page.getByTestId("poll-time-zone")).toContainText("Europe/Budapest");
    await expect(creator.page.getByTestId("slot-answer").locator("legend")).toHaveText([allDay, evening]);

    // The creator answers yes to both slots (creating a poll does not vote).
    const annPage = creator.page;
    await answer(annPage, allDay, "Yes");
    await answer(annPage, evening, "Yes");
    await annPage.getByLabel("Your name").fill("Ann");
    await annPage.getByTestId("vote-submit").click();
    await expect(annPage.getByTestId("poll-total")).toHaveText("Voters: 1");

    // A visitor says no to the first slot and maybe to the second;
    // the slots tie on yes, so the one with the maybe is the best.
    const bob = await browser.newContext();
    const bobPage = await bob.newPage();
    await bobPage.goto(link);
    await answer(bobPage, allDay, "No");
    await answer(bobPage, evening, "Maybe");
    await bobPage.getByLabel("Your name").fill("Bob");
    await bobPage.getByTestId("vote-submit").click();
    await expect(bobPage.getByTestId("poll-total")).toHaveText("Voters: 2");

    for (const page of [bobPage, creator.page]) {
      await page.reload();
      const rows = page.getByTestId("slot-result");
      await expect(rows).toHaveCount(2);
      await expect(rows.nth(0)).toContainText(allDay);
      await expect(rows.nth(0).getByRole("cell")).toHaveText(["1", "0", "1"]);
      await expect(rows.nth(1)).toContainText(evening);
      await expect(rows.nth(1).getByRole("cell")).toHaveText(["1", "1", "0"]);
      await expect(page.getByTestId("slot-best")).toHaveCount(1);
      await expect(rows.nth(1).getByTestId("slot-best")).toBeVisible();

      const ballots = page.getByTestId("ballot-row");
      await expect(ballots).toHaveCount(2);
      await expect(ballots.nth(0)).toContainText("Ann");
      await expect(ballots.nth(0).getByRole("cell")).toHaveText(["Yes", "Yes"]);
      await expect(ballots.nth(1)).toContainText("Bob");
      await expect(ballots.nth(1).getByRole("cell")).toHaveText(["No", "Maybe"]);
    }

    // Bob changes his mind: the form shows his answers and the counts follow.
    await expect(bobPage.getByTestId("slot-answer").filter({ hasText: evening }).getByRole("radio", { name: "Maybe" })).toBeChecked();
    await answer(bobPage, allDay, "Yes");
    await bobPage.getByTestId("vote-submit").click();
    await expect(bobPage.getByTestId("slot-result").nth(0).getByRole("cell")).toHaveText(["2", "0", "0"]);
    await expect(bobPage.getByTestId("slot-result").nth(0).getByTestId("slot-best")).toBeVisible();

    // An unknown zone is refused and keeps the form.
    await creator.page.goto(`${appURL}/en/polls/new?kind=date`);
    await creator.page.getByLabel("Event title").fill(title);
    await creator.page.getByLabel("Time zone", { exact: true }).fill("Mars/Base");
    await creator.page.getByLabel("Date of slot 1", { exact: true }).fill("2027-03-01");
    await creator.page.getByTestId("poll-submit").click();
    await expect(creator.page.getByText("Enter a valid time zone name")).toBeVisible();

    await bob.close();
    await creator.context.close();
  });
});
