import { expect, test, type Page } from "@playwright/test";
import { createUser, signIn, snap } from "../helpers";

const row = (page: Page, subject: string) => page.locator(".conv-row").filter({ hasText: subject });
const sidebar = (page: Page) => page.getByRole("navigation", { name: "Mailboxes" });
const toast = (page: Page, text: string) => page.locator(".toast").filter({ hasText: text });
const lastMessageFrame = (page: Page) => page.locator('iframe[title="Message"]').last().contentFrame();

test("sends a password-protected secure message that the recipient opens", async ({ page, browser }, testInfo) => {
  const sender = await createUser("secure-sender", "Sam Sender");
  const reader = await createUser("secure-reader", "Rita Reader");
  await signIn(page, sender);
  // Send right away instead of after the undo delay.
  const session = await (await page.request.get("/api/session")).json();
  const settings = await (await page.request.get("/api/settings")).json();
  const put = await page.request.put("/api/settings", {
    headers: { "X-CSRF-Token": session.csrf_token },
    data: { ...settings, undo_send_seconds: 0 },
  });
  expect(put.status(), await put.text()).toBe(200);
  await page.reload();

  await page.getByRole("button", { name: "Compose" }).click();
  const win = page.locator("section.compose-win");
  const to = win.getByLabel("To", { exact: true });
  await to.fill(reader.email);
  await to.press("Enter");
  await win.getByLabel("Subject", { exact: true }).fill("Signed contract");
  await win.locator(".editor").click();
  await page.keyboard.type("The account number is 12-3456-789.");
  await win.getByRole("button", { name: "Send as secure message" }).click();
  await expect(win.getByRole("button", { name: "Send as secure message" })).toHaveAttribute("aria-pressed", "true");
  await win.getByLabel("Secure message password").fill("short");
  await win.getByRole("button", { name: "Send", exact: true }).click();
  const tooShort = toast(page, "at least 8 characters");
  await expect(tooShort).toBeVisible();
  await tooShort.getByRole("button", { name: "Dismiss" }).click();
  await expect(tooShort).toBeHidden();
  await win.getByLabel("Secure message password").fill("blue whale 77");
  await win.getByLabel("Password hint").fill("Our first pet, then the number");
  await snap(page, testInfo, "30-secure-compose");
  await win.getByRole("button", { name: "Send", exact: true }).click();
  const sent = toast(page, "Message sent.");
  await expect(sent).toBeVisible();
  await expect(win).toBeHidden();
  await sent.getByRole("button", { name: "Dismiss" }).click();

  // The recipient gets a notification with a link instead of the message.
  const readerContext = await browser.newContext();
  const readerPage = await readerContext.newPage();
  await signIn(readerPage, reader);
  const incoming = row(readerPage, "Signed contract");
  await expect(incoming).toBeVisible({ timeout: 30_000 });
  await expect(incoming).not.toContainText("12-3456-789");
  await incoming.locator(".row-subject").click();
  const notice = lastMessageFrame(readerPage);
  await expect(notice.getByText("sent you a secure, encrypted message")).toBeVisible();
  await expect(notice.getByText("Password hint: Our first pet, then the number")).toBeVisible();
  await expect(notice.getByText("12-3456-789")).toHaveCount(0);
  await snap(readerPage, testInfo, "31-secure-notification");
  const link = await notice.getByRole("link", { name: "Read the secure message" }).getAttribute("href");
  expect(link).toMatch(/\/secure\/[A-Za-z0-9_-]{43}$/);
  await readerContext.close();

  // Anyone with the link and the password can read it, without an account.
  const anonContext = await browser.newContext();
  const anon = await anonContext.newPage();
  await anon.goto(link!);
  await expect(anon.getByRole("heading", { name: "Secure message" })).toBeVisible();
  await expect(anon.getByText("Sam Sender <secure-sender@example.test> sent you an encrypted message.")).toBeVisible();
  await expect(anon.getByText("Hint: Our first pet, then the number")).toBeVisible();
  await anon.getByLabel("Password").fill("blue whale 78");
  await anon.getByRole("button", { name: "Open message" }).click();
  await expect(anon.getByRole("alert")).toHaveText("wrong password; 9 attempts left");
  await snap(anon, testInfo, "32-secure-unlock");
  await anon.getByLabel("Password").fill("blue whale 77");
  await anon.getByRole("button", { name: "Open message" }).click();
  await expect(anon.getByRole("heading", { name: "Signed contract" })).toBeVisible();
  await expect(anon.locator('iframe[title="Message"]').contentFrame().getByText("The account number is 12-3456-789.")).toBeVisible();
  await expect(anon.getByText("Replies sent by email are not encrypted.")).toBeVisible();
  await snap(anon, testInfo, "33-secure-opened");

  // The sender sees that it was opened and can revoke the link.
  await sidebar(page).getByRole("link", { name: "Sent" }).click();
  await row(page, "Signed contract").locator(".row-subject").click();
  const banner = page.locator(".banner").filter({ hasText: "Sent as a secure message." });
  await expect(banner).toContainText("Opened");
  await snap(page, testInfo, "34-secure-sent-status");
  await banner.getByRole("button", { name: "Revoke" }).click();
  await page.getByRole("dialog").getByRole("button", { name: "Revoke" }).click();
  await expect(toast(page, "Secure message revoked.")).toBeVisible();
  await expect(banner).toBeHidden();

  await anon.reload();
  await expect(anon.getByRole("heading", { name: "Secure message unavailable" })).toBeVisible();
  await anonContext.close();
});

test("undoing a secure message reopens the draft in secure mode", async ({ page }, testInfo) => {
  const sender = await createUser("secure-undo", "Uma Undo");
  await signIn(page, sender);
  await page.getByRole("button", { name: "Compose" }).click();
  const win = page.locator("section.compose-win");
  const to = win.getByLabel("To", { exact: true });
  await to.fill("someone@example.test");
  await to.press("Enter");
  await win.getByLabel("Subject", { exact: true }).fill("Undo secure");
  await win.locator(".editor").click();
  await page.keyboard.type("Not for plain email.");
  await win.getByRole("button", { name: "Send as secure message" }).click();
  await win.getByLabel("Secure message password").fill("blue whale 77");
  await win.getByRole("button", { name: "Send", exact: true }).click();
  await toast(page, "Message sent.").getByRole("button", { name: "Undo" }).click();
  await expect(toast(page, "Sending undone.")).toBeVisible();

  // The draft comes back with secure mode on, so it is not sent in the clear by mistake.
  await expect(win.getByLabel("Subject", { exact: true })).toHaveValue("Undo secure");
  await expect(win.getByRole("button", { name: "Send as secure message" })).toHaveAttribute("aria-pressed", "true");
  await expect(win.getByLabel("Secure message password")).toHaveValue("");
  await win.getByRole("button", { name: "Save & close" }).click();
  await page.reload();
  await sidebar(page).getByRole("link", { name: "Drafts" }).click();
  await row(page, "Undo secure").locator(".row-subject").click();
  await expect(win.getByRole("button", { name: "Send as secure message" })).toHaveAttribute("aria-pressed", "true");
  await expect(win.getByLabel("Secure message password")).toHaveValue("");
  await snap(page, testInfo, "35-secure-reopened-draft");
  await win.getByRole("button", { name: "Send", exact: true }).click();
  await expect(toast(page, "at least 8 characters")).toBeVisible();
});
