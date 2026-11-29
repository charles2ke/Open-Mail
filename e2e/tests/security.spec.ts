import { expect, request, test, type APIRequestContext } from "@playwright/test";
import { baseURL } from "../env";
import { admin, apiSession, createUser, signIn, snap, type Account } from "../helpers";

const iPhone =
  "Mozilla/5.0 (iPhone; CPU iPhone OS 18_0 like Mac OS X) AppleWebKit/605.1.15 (KHTML, like Gecko) Version/18.0 Mobile/15E148 Safari/604.1";
const firefoxOnWindows = "Mozilla/5.0 (Windows NT 10.0; Win64; x64; rv:140.0) Gecko/20100101 Firefox/140.0";

let grace: Account;

test.beforeAll(async () => {
  grace = await createUser("grace", "Grace Lee");
});

/** Signs the account in from another browser, identified by its User-Agent. */
async function signInElsewhere(account: Account, userAgent: string): Promise<APIRequestContext> {
  const api = await request.newContext({ baseURL, userAgent });
  const res = await api.post("/api/login", { data: { email: account.email, password: account.password } });
  expect(res.status(), await res.text()).toBe(200);
  return api;
}

async function signedIn(api: APIRequestContext): Promise<boolean> {
  return (await api.get("/api/mailboxes")).status() === 200;
}

test("lists signed-in browsers and signs them out", async ({ page }, testInfo) => {
  const phone = await signInElsewhere(grace, iPhone);
  const laptop = await signInElsewhere(grace, firefoxOnWindows);
  await signIn(page, grace);
  await page.goto("/settings/account");
  const rows = page.getByRole("row");
  await expect(rows.filter({ hasText: "This browser" })).toContainText("Chrome on Linux");
  await expect(rows.filter({ hasText: "Safari on iOS" })).toContainText("127.0.0.1");
  await expect(rows.filter({ hasText: "Firefox on Windows" })).toBeVisible();
  await expect(rows.first()).toContainText("This browser");
  await page.getByRole("button", { name: "Sign out all other browsers" }).scrollIntoViewIfNeeded();
  await snap(page, testInfo, "24-signed-in-browsers");

  await rows.filter({ hasText: "Safari on iOS" }).getByRole("button", { name: /^Sign out/ }).click();
  await expect(page.locator(".toast").filter({ hasText: "Safari on iOS was signed out." })).toBeVisible();
  await expect(rows.filter({ hasText: "Safari on iOS" })).toHaveCount(0);
  expect(await signedIn(phone)).toBe(false);
  expect(await signedIn(laptop)).toBe(true);

  await page.getByRole("button", { name: "Sign out all other browsers" }).click();
  await page.getByRole("dialog", { name: "Sign out all other browsers?" }).getByRole("button", { name: "Sign out" }).click();
  await expect(page.locator(".toast").filter({ hasText: "Signed out 1 other browser." })).toBeVisible();
  await expect(rows.filter({ hasText: "Firefox on Windows" })).toHaveCount(0);
  expect(await signedIn(laptop)).toBe(false);
  await page.reload();
  await expect(rows.filter({ hasText: "This browser" })).toBeVisible();
  await phone.dispose();
  await laptop.dispose();
});

test("sanitizes draft markup before inserting it in the composer", async ({ page }) => {
  const { api, csrf } = await apiSession(grace);
  try {
    const res = await api.post("/api/drafts", {
      headers: { "X-CSRF-Token": csrf },
      data: {
        subject: "Sanitizer draft",
        html: '<div class="modal-backdrop modal" style="--p:fixed;position:var(--p);inset:0;z-index:9999;background:white"><div class="tm_quote"><span class="tm_signature">Safe signature</span><strong style="color:red;font-weight:bold">Body</strong></div></div>',
      },
    });
    expect(res.status(), await res.text()).toBe(200);
  } finally {
    await api.dispose();
  }

  await signIn(page, grace);
  await page.getByRole("navigation", { name: "Mailboxes" }).getByRole("link", { name: "Drafts" }).click();
  const row = page.locator(".conv-row").filter({ hasText: "Sanitizer draft" });
  await row.locator(".row-subject").click();
  const editor = page.locator(".compose-win .editor");
  await expect.poll(() => editor.evaluate((el) => el.innerHTML)).toContain("Body");
  await expect(editor.locator(".modal-backdrop, .modal")).toHaveCount(0);
  await expect(editor.locator(".tm_quote")).toHaveCount(1);
  await expect(editor.locator(".tm_signature")).toHaveCount(1);
  await expect(editor.locator("[style]")).toHaveCount(1);
  await expect(editor.locator("strong")).toHaveAttribute("style", /color:\s*red/);
});

test("lets an administrator sign a user out and review the audit log", async ({ page }, testInfo) => {
  const guess = await request.newContext({ baseURL });
  expect((await guess.post("/api/login", { data: { email: grace.email, password: "not-her-password" } })).status()).toBe(401);
  await guess.dispose();
  const phone = await signInElsewhere(grace, iPhone);

  await signIn(page, admin);
  await page.goto("/admin/users");
  await page.getByRole("button", { name: `Sign out ${grace.email}` }).click();
  await page.getByRole("dialog", { name: `Sign out ${grace.email}?` }).getByRole("button", { name: "Sign out" }).click();
  await expect(page.locator(".toast").filter({ hasText: /Ended \d+ browser sessions?\./ })).toBeVisible();
  expect(await signedIn(phone)).toBe(false);
  await phone.dispose();

  await page.getByRole("link", { name: "Audit log" }).click();
  await expect(page).toHaveURL(/\/admin\/audit$/);
  const rows = page.getByRole("row");
  const signOut = rows.filter({ hasText: "Signed out user" }).first();
  await expect(signOut).toContainText(admin.email);
  await expect(signOut).toContainText(grace.email);
  await expect(rows.filter({ hasText: "Failed sign-in" }).filter({ hasText: grace.email })).toContainText("wrong password");
  await snap(page, testInfo, "25-admin-audit-log");

  await page.getByLabel("Search the audit log").fill("failed");
  await expect(rows.filter({ hasText: "Signed out user" })).toHaveCount(0);
  await expect(rows.filter({ hasText: "Failed sign-in" }).filter({ hasText: grace.email })).toBeVisible();
});
