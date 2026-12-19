import { expect, type Browser, type BrowserContext, type Page } from "@playwright/test";

import { submitWithBackoff, type BackoffOptions, type ProviderOutcome } from "./backoff";
import { appURL, clientName, providerURL } from "./env";
import { uniqueEmail, uniquePassword } from "./names";

/** A browser context signed in to pollvotr, with the account it used. */
export interface SignedInUser {
  context: BrowserContext;
  page: Page;
  email: string;
  password: string;
}

/**
 * Signs up a new account at the provider. The provider's sign-up form
 * redirects straight back to Hydra when a login challenge is pending, so this
 * finishes a pollvotr sign-in that is already under way. A rate-limited
 * attempt is waited out and retried (backoff.ts); callers assert the page
 * they expect next, and the outcome is returned for those that branch.
 */
export async function signUpAtProvider(
  page: Page,
  email: string,
  password: string,
  options?: BackoffOptions,
): Promise<ProviderOutcome> {
  return submitWithBackoff(
    page,
    "sign-up",
    async () => {
      await page.goto(`${providerURL}/en/sign-up`);
      await expect(page.getByTestId("sso-client-name")).toContainText(clientName);
      await page.getByLabel("Email", { exact: true }).fill(email);
      await page.getByLabel("Password", { exact: true }).fill(password);
      await page.getByRole("button", { name: /create account/i }).click();
    },
    options,
  );
}

/**
 * Fills and submits the provider's sign-in form: on the current page the
 * first time, on a freshly loaded sign-in page for a retry. A rate-limited
 * attempt is waited out and retried. Pass retryInvalidCredentials only for
 * credentials known to be right: a limited sign-in just says "not correct".
 */
export async function signInAtProvider(
  page: Page,
  identifier: string,
  password: string,
  options?: BackoffOptions,
): Promise<ProviderOutcome> {
  let first = true;
  return submitWithBackoff(
    page,
    "sign-in",
    async () => {
      if (!first) {
        await page.goto(`${providerURL}/en/sign-in`);
      }
      first = false;
      await page.getByLabel("Email or username", { exact: true }).fill(identifier);
      await page.getByLabel("Password", { exact: true }).fill(password);
      await page.getByRole("button", { name: /^sign in$/i }).click();
    },
    options,
  );
}

/** Starts pollvotr's single sign-on flow from its sign-in page. */
export async function startSignIn(page: Page): Promise<void> {
  await page.goto(`${appURL}/en/sign-in`);
  await page.getByTestId("sso-sign-in").click();
}

/**
 * A brand-new person opens pollvotr in a fresh context, is sent to the
 * provider, signs up there, and lands on the pollvotr home signed in. Every
 * call spends one provider sign-up; prefer poolUser (pool.ts) unless the
 * scenario is about a first sign-up.
 */
export async function signUpUser(browser: Browser, prefix = "pollvotr"): Promise<SignedInUser> {
  const context = await browser.newContext();
  const page = await context.newPage();
  const email = uniqueEmail(prefix);
  const password = uniquePassword();
  await startSignIn(page);
  await expect(page).toHaveURL(`${providerURL}/en/sign-in`);
  await expect(page.getByTestId("sso-client-name")).toContainText(clientName);
  await signUpAtProvider(page, email, password);
  await expect(page).toHaveURL(`${appURL}/en/home`);
  return { context, page, email, password };
}

/**
 * Signs an existing provider account in to pollvotr in a fresh context
 * (for example a user from signUpUser after its context was closed).
 */
export async function signIn(browser: Browser, email: string, password: string): Promise<SignedInUser> {
  const context = await browser.newContext();
  const page = await context.newPage();
  await startSignIn(page);
  await expect(page).toHaveURL(`${providerURL}/en/sign-in`);
  await signInAtProvider(page, email, password, { retryInvalidCredentials: true });
  await expect(page).toHaveURL(`${appURL}/en/home`);
  return { context, page, email, password };
}

/** A browser context holding a pollvotr guest account. */
export interface Guest {
  context: BrowserContext;
  page: Page;
}

/** Becomes a guest in a fresh context from the home page. */
export async function becomeGuest(browser: Browser): Promise<Guest> {
  const context = await browser.newContext();
  const page = await context.newPage();
  await page.goto(`${appURL}/en/`);
  await page.getByTestId("home-create-poll").click();
  await page.waitForURL(`${appURL}/en/home`);
  await expect(page.locator("[data-guest-banner]")).toBeVisible();
  return { context, page };
}
