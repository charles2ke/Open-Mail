import { expect, test } from "@playwright/test";
import crypto from "node:crypto";
import { admin, createUser, signIn, snap } from "../helpers";

/** The code an authenticator app shows for the base32 secret, steps periods from now. */
function totp(secret: string, steps = 0): string {
  const bits = [...secret.replace(/[\s=]/g, "")].map((c) => "ABCDEFGHIJKLMNOPQRSTUVWXYZ234567".indexOf(c).toString(2).padStart(5, "0")).join("");
  const key = Buffer.from(bits.match(/.{8}/g)!.map((b) => parseInt(b, 2)));
  const counter = Buffer.alloc(8);
  counter.writeBigUInt64BE(BigInt(Math.floor(Date.now() / 30000) + steps));
  const mac = crypto.createHmac("sha1", key).update(counter).digest();
  const n = mac.readUInt32BE(mac[19] & 15) & 0x7fffffff;
  return String(n % 1_000_000).padStart(6, "0");
}

test("two-factor authentication guards signing in", async ({ page, browser }, testInfo) => {
  const user = await createUser("twofactor", "Tess Factor");
  await signIn(page, user);
  await page.goto("/settings/account");
  await page.getByRole("button", { name: "Turn on" }).click();
  const dialog = page.getByRole("dialog");
  await dialog.getByLabel("Current password").fill(user.password);
  await dialog.getByRole("button", { name: "Continue" }).click();
  const secret = (await dialog.locator(".totp-secret").textContent())!;
  await expect(dialog.getByRole("img", { name: /QR code/ })).toBeVisible();
  await snap(page, testInfo, "60-two-factor-setup");
  await dialog.getByLabel("6-digit code").fill(totp(secret));
  await dialog.getByRole("button", { name: "Turn on" }).click();
  await expect(page.getByRole("list", { name: "Recovery codes" }).getByRole("listitem")).toHaveCount(10);
  const recovery = (await page.getByRole("list", { name: "Recovery codes" }).getByRole("listitem").first().textContent())!;
  await page.getByRole("button", { name: "I saved them" }).click();
  await expect(page.getByText("10 recovery codes left")).toBeVisible();

  const ctx = await browser.newContext();
  const other = await ctx.newPage();
  const password = async () => {
    await other.goto("/login");
    await other.locator("input[type=email]").fill(user.email);
    await other.locator("input[type=password]").fill(user.password);
    await other.getByRole("button", { name: "Sign in" }).click();
    await expect(other.getByRole("heading", { name: "Enter your code" })).toBeVisible();
    await expect(other.getByRole("alert")).toHaveCount(0);
  };
  await password();
  await other.getByLabel("Authentication code").fill("abcdef");
  await other.getByRole("button", { name: "Sign in" }).click();
  await expect(other.getByRole("alert")).toBeVisible();
  await other.getByLabel("Authentication code").fill(totp(secret, 1));
  await snap(other, testInfo, "61-two-factor-sign-in");
  await other.getByRole("button", { name: "Sign in" }).click();
  await expect(other.getByRole("button", { name: "Compose" })).toBeVisible();

  await other.context().clearCookies();
  await password();
  await other.getByLabel("Authentication code").fill(recovery);
  await other.getByRole("button", { name: "Sign in" }).click();
  await expect(other.getByRole("button", { name: "Compose" })).toBeVisible();
  await ctx.close();
  await page.reload();
  await expect(page.getByText("9 recovery codes left")).toBeVisible();

  // An administrator can turn it off for a user who is locked out.
  const adminCtx = await browser.newContext();
  const adminPage = await adminCtx.newPage();
  await signIn(adminPage, admin);
  await adminPage.goto("/admin/users");
  await adminPage.getByRole("button", { name: `Turn off two-factor authentication for ${user.email}` }).click();
  await adminPage.getByRole("dialog").getByRole("button", { name: "Turn off" }).click();
  await expect(adminPage.getByText(`Two-factor authentication is off for ${user.email}.`)).toBeVisible();
  await adminCtx.close();
});

test("app passwords can be created and revoked", async ({ page }, testInfo) => {
  const user = await createUser("apppass", "Ada Pass");
  await signIn(page, user);
  await page.goto("/settings/apps");
  await page.getByRole("button", { name: "Create app password" }).click();
  const dialog = page.getByRole("dialog");
  await dialog.getByLabel("Name").fill("Phone");
  await dialog.getByLabel("Current password").fill(user.password);
  await dialog.getByRole("button", { name: "Create", exact: true }).click();
  await expect(page.locator(".app-password")).toHaveText(/^([a-z2-7]{4}-){4}[a-z2-7]{4}$/i);
  await page.getByRole("button", { name: "Done" }).click();
  await expect(page.getByText("never used")).toBeVisible();
  await snap(page, testInfo, "62-app-passwords");
  await page.getByRole("button", { name: "Revoke Phone" }).click();
  await page.getByRole("dialog").getByRole("button", { name: "Revoke" }).click();
  await expect(page.getByRole("button", { name: "Revoke Phone" })).toHaveCount(0);
});
