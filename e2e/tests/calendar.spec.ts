import { expect, test, type APIRequestContext, type Page } from "@playwright/test";
import { apiSession, createUser, sendMail, signIn, snap, type Account } from "../helpers";

// The browser runs in New York, like the times of the events below.
test.use({ timezoneId: "America/New_York" });

// Wednesday, December 18, 2030, 10:20 in New York.
const now = new Date("2030-12-18T15:20:00Z");
const ny = (day: string, time: string) => `${day}T${time}:00-05:00`;

let priya: Account;
let diego: Account;
let sam: Account;

test.beforeAll(async () => {
  priya = await createUser("priya", "Priya Patel");
  diego = await createUser("diego", "Diego Alvarez");
  sam = await createUser("sam", "Sam Okafor");
});

const toast = (page: Page, text: string) => page.locator(".toast").filter({ hasText: text });
const sidebar = (page: Page) => page.getByRole("navigation", { name: "Calendars" });
const escape = (s: string) => s.replace(/[.*+?^${}()|[\]\\]/g, "\\$&");
/** An event in a calendar view; its accessible name starts with the title. */
const event = (page: Page, title: string) => page.getByRole("button", { name: new RegExp(`^${escape(title)},`) });

/** Signs in and opens path, with the browser clock stopped at `now` unless the real time is wanted. */
async function open(page: Page, account: Account, path: string, { realTime = false } = {}) {
  if (!realTime) await page.clock.setFixedTime(now);
  await signIn(page, account);
  await page.goto(path);
}

/** Runs fn with an API session of the account. */
async function withAPI<T>(account: Account, fn: (api: APIRequestContext, headers: Record<string, string>) => Promise<T>): Promise<T> {
  const { api, csrf } = await apiSession(account);
  try {
    return await fn(api, { "X-CSRF-Token": csrf });
  } finally {
    await api.dispose();
  }
}

interface EventJSON {
  id: number;
  guests: { email: string; status: string }[];
}

/** Creates events in the account's default calendar. Guests are only emailed if an event sets notify. */
async function addEvents(account: Account, events: Record<string, unknown>[]): Promise<EventJSON[]> {
  return withAPI(account, async (api, headers) => {
    const out: EventJSON[] = [];
    for (const ev of events) {
      const res = await api.post("/api/calendar/events", { data: { time_zone: "America/New_York", notify: false, ...ev }, headers });
      expect(res.status(), await res.text()).toBe(201);
      out.push(await res.json());
    }
    return out;
  });
}

test("shows extra time zones chosen in the calendar settings", async ({ page }, testInfo) => {
  await open(page, priya, "/calendar");
  await expect(page.locator(".cal-title")).toHaveText("December 2030");
  // The first visit keeps the time zone of the device.
  await expect
    .poll(async () => (await (await page.request.get("/api/settings")).json()).calendar?.time_zone)
    .toBe("America/New_York");

  await sidebar(page).getByRole("link", { name: "Calendar settings" }).click();
  await expect(page).toHaveURL(/\/settings\/calendar$/);
  await expect(page.getByLabel("Primary time zone")).toHaveValue("America/New_York");
  await page.getByRole("button", { name: "Add time zone" }).click();
  await page.getByLabel("Time zone 2", { exact: true }).selectOption("Europe/London");
  await page.getByRole("button", { name: "Add time zone" }).click();
  await page.getByLabel("Time zone 3", { exact: true }).selectOption("Asia/Tokyo");
  await page.getByLabel("Label for time zone 3").fill("Tokyo office");
  await snap(page, testInfo, "33-settings-calendar");
  await page.getByRole("button", { name: "Save changes" }).click();
  await expect(toast(page, "Settings saved.")).toBeVisible();
  const saved = (await (await page.request.get("/api/settings")).json()).calendar;
  expect(saved.extra_zones).toEqual([
    { zone: "Europe/London", label: "" },
    { zone: "Asia/Tokyo", label: "Tokyo office" },
  ]);

  await page.goto("/calendar");
  await expect(page.locator(".cal-thead .cal-zone-name")).toHaveText(["GMT+0", "Tokyo office", "EST"]);
  // At 10:20 in New York it is 15:20 in London and 00:20 the next day in Tokyo.
  const clock = sidebar(page).locator(".world-clock li");
  await expect(clock).toHaveText([/^London\s*3:20\sPM$/, /^Tokyo office\s*12:20\sAM\s*\+1 day$/]);
});

test("plans a meeting with guests in the week view", async ({ page }, testInfo) => {
  await addEvents(priya, [
    { title: "Standup", start: ny("2030-12-02", "09:00"), end: ny("2030-12-02", "09:30"), rrule: "FREQ=WEEKLY;BYDAY=MO,TU,WE,TH,FR", location: "Video call" },
    { title: "Design review", start: ny("2030-12-16", "10:00"), end: ny("2030-12-16", "11:00"), location: "Room 4B" },
    { title: "Vendor call", start: ny("2030-12-16", "10:30"), end: ny("2030-12-16", "11:30") },
    { title: "1:1 with Diego", start: ny("2030-12-17", "14:00"), end: ny("2030-12-17", "14:30") },
    { title: "Sync with Tokyo office", start: ny("2030-12-17", "18:00"), end: ny("2030-12-17", "19:00"), location: "Video call" },
    { title: "Lunch with Ada", start: ny("2030-12-18", "12:30"), end: ny("2030-12-18", "13:30"), location: "Noodle Bar" },
    { title: "Focus time", start: ny("2030-12-19", "13:00"), end: ny("2030-12-19", "16:00") },
    { title: "Release freeze", start: "2030-12-19T00:00:00Z", end: "2030-12-21T00:00:00Z", all_day: true },
  ]);
  // An invitation from a colleague lands in Priya's calendar, waiting for an answer.
  await addEvents(diego, [
    {
      title: "Architecture sync",
      start: ny("2030-12-19", "10:00"),
      end: ny("2030-12-19", "11:00"),
      location: "Room 2A",
      guests: [{ email: priya.email, name: priya.name }],
      notify: true,
    },
  ]);

  await open(page, priya, "/calendar");
  await expect(event(page, "Design review")).toBeVisible();
  await expect(event(page, "Standup")).toHaveCount(5);
  await expect(event(page, "Architecture sync")).toHaveClass(/\bpending\b/);

  // Schedule view, then back to the week, with the keyboard.
  await page.keyboard.press("a");
  await expect(page).toHaveURL(/\/calendar\/schedule$/);
  await expect(page.locator(".cal-schedule")).toContainText("Lunch with Ada");
  await page.keyboard.press("w");
  await expect(page).toHaveURL(/\/calendar\/week$/);

  await sidebar(page).getByRole("button", { name: "Create" }).click();
  const editor = page.getByRole("dialog", { name: "New event" });
  await editor.getByLabel("Title", { exact: true }).fill("Quarterly planning");
  await editor.getByLabel("Start date").fill("2030-12-20");
  await editor.getByLabel("Start time").fill("11:00");
  await editor.getByLabel("End time").fill("12:00");
  const guests = editor.getByLabel("Add guests", { exact: true });
  await guests.pressSequentially("die");
  await page.getByRole("option", { name: /Diego Alvarez/ }).click();
  await guests.pressSequentially("sam");
  await page.getByRole("option", { name: /Sam Okafor/ }).click();
  await expect(editor.locator(".ee-guests li")).toHaveText([/Diego Alvarez/, /Sam Okafor/]);
  await editor.getByLabel("Location").fill("Main conference room");
  await editor.getByLabel("Description").fill("Agenda: review the Q4 numbers and agree on Q1 priorities.");
  await snap(page, testInfo, "27-calendar-new-meeting");

  await editor.getByRole("button", { name: "Save" }).click();
  await page.getByRole("dialog", { name: "Send invitations?" }).getByRole("button", { name: "Send", exact: true }).click();
  await expect(toast(page, "Event created.")).toBeVisible();
  await expect(event(page, "Quarterly planning")).toBeVisible();
  await expect(toast(page, "Event created.")).toBeHidden();
  await snap(page, testInfo, "26-calendar-week");
});

test("answers an invitation from the message", async ({ page }, testInfo) => {
  // The real clock, so the message isn't shown as sent years ago.
  await open(page, diego, "/mail/inbox", { realTime: true });
  await page.locator(".conv-row").filter({ hasText: "Invitation: Quarterly planning" }).locator(".row-subject").click();
  const card = page.getByRole("region", { name: "Calendar event" });
  await expect(card.getByRole("heading", { name: "Invitation: Quarterly planning" })).toBeVisible();
  await expect(card).toContainText("Main conference room");
  await expect(card).toContainText("Priya Patel");
  await snap(page, testInfo, "28-calendar-invitation");

  await card.getByRole("button", { name: "Yes", exact: true }).click();
  await expect(toast(page, "Replied “Yes” to Priya Patel.")).toBeVisible();
  await expect(card.getByRole("button", { name: "Yes", exact: true })).toHaveAttribute("aria-pressed", "true");
  await card.getByRole("button", { name: "View in calendar" }).click();
  await expect(page).toHaveURL(/\/calendar\/week\/2030-12-20$/);
  await expect(event(page, "Quarterly planning")).toBeVisible();
  await expect(event(page, "Quarterly planning")).not.toHaveClass(/\bpending\b/);
});

test("answers an invitation from the calendar", async ({ page }) => {
  await open(page, sam, "/calendar/week/2030-12-20");
  await event(page, "Quarterly planning").click();
  const details = page.getByRole("dialog", { name: "Quarterly planning" });
  await expect(details.getByText("Priya Patel invited you. Let them know if you are going.")).toBeVisible();
  await details.getByRole("group", { name: "Going?" }).getByRole("button", { name: "Maybe" }).click();
  await expect(toast(page, "Replied “Maybe” to Priya Patel.")).toBeVisible();
  await expect(details.getByRole("button", { name: "Maybe" })).toHaveAttribute("aria-pressed", "true");
});

test("shows the organizer how guests answered", async ({ page }, testInfo) => {
  await open(page, priya, "/mail/inbox");
  const reply = page.locator(".conv-row").filter({ hasText: "Diego Alvarez" }).filter({ hasText: "Quarterly planning" });
  await reply.locator(".row-subject").click();
  await expect(page.getByRole("heading", { name: "Diego Alvarez accepted: Quarterly planning" })).toBeVisible();

  await page.goto("/calendar/week/2030-12-20");
  await event(page, "Quarterly planning").click();
  const details = page.getByRole("dialog", { name: "Quarterly planning" });
  const guests = details.getByRole("group", { name: "Guests" });
  await expect(guests).toContainText("3 guests");
  await expect(guests).toContainText("2 yes, 1 maybe");
  await expect(guests.locator(".evd-person").filter({ hasText: "Diego Alvarez" }).getByLabel("Yes")).toBeVisible();
  await expect(guests.locator(".evd-person").filter({ hasText: "Sam Okafor" }).getByLabel("Maybe")).toBeVisible();
  await snap(page, testInfo, "29-calendar-event-details");
});

test("keeps an event when a stale cancellation arrives", async ({ page }, testInfo) => {
  // Another server invites Sam, then the cancellation of an earlier version
  // arrives late. The calendar keeps the event, and the card says so.
  const imip = (method: "REQUEST" | "CANCEL", sequence: number, subject: string) => {
    const ics = [
      "BEGIN:VCALENDAR",
      "VERSION:2.0",
      "PRODID:-//Partner//Calendar//EN",
      `METHOD:${method}`,
      "BEGIN:VEVENT",
      "UID:roadmap-review@partner.example",
      `SEQUENCE:${sequence}`,
      "DTSTAMP:20301201T120000Z",
      "DTSTART;TZID=America/New_York:20301218T140000",
      "DTEND;TZID=America/New_York:20301218T150000",
      "SUMMARY:Roadmap review",
      `STATUS:${method === "CANCEL" ? "CANCELLED" : "CONFIRMED"}`,
      "ORGANIZER;CN=Olivia Chen:mailto:olivia@partner.example",
      `ATTENDEE;PARTSTAT=NEEDS-ACTION;RSVP=TRUE:mailto:${sam.email}`,
      "END:VEVENT",
      "END:VCALENDAR",
      "",
    ].join("\r\n");
    return sendMail({
      from: { name: "Olivia Chen", address: "olivia@partner.example" },
      to: [{ name: sam.name, address: sam.email }],
      subject,
      text: subject,
      attachments: [{ filename: "invite.ics", contentType: `text/calendar; method=${method}; charset=utf-8`, content: Buffer.from(ics) }],
    });
  };
  await imip("REQUEST", 1, "Invitation: Roadmap review");
  await imip("CANCEL", 0, "Cancelled: Roadmap review");

  await open(page, sam, "/mail/inbox", { realTime: true });
  await page.locator(".conv-row").filter({ hasText: "Cancelled: Roadmap review" }).locator(".row-subject").click();
  const card = page.getByRole("region", { name: "Calendar event" }).filter({ hasText: "Cancelled: Roadmap review" });
  await expect(card.getByRole("heading", { name: "Cancelled: Roadmap review" })).toBeVisible();
  await expect(card).toContainText("The event is still in your calendar.");
  await snap(page, testInfo, "35-calendar-stale-cancellation");
  await card.getByRole("button", { name: "View in calendar" }).click();
  await expect(event(page, "Roadmap review")).toHaveClass(/\bpending\b/);
});

test("shares a calendar, publishes a feed and adds holidays", async ({ page, request }, testInfo) => {
  await open(page, priya, "/calendar");
  await sidebar(page).getByRole("button", { name: "Options for Calendar" }).click();
  await page.getByRole("menuitem", { name: "Settings and sharing" }).click();
  const dialog = page.getByRole("dialog", { name: "Settings and sharing" });
  await dialog.getByLabel("Description", { exact: true }).fill("Meetings, focus time and travel.");
  await dialog.getByRole("button", { name: "Save", exact: true }).click();
  await expect(toast(page, "Calendar saved.")).toBeVisible();

  await dialog.getByLabel("Email address to share with").fill(sam.email);
  await dialog.getByLabel("Permission", { exact: true }).selectOption("read");
  await dialog.getByRole("button", { name: "Share", exact: true }).click();
  await expect(toast(page, `Shared with ${sam.email}.`)).toBeVisible();
  await expect(dialog.getByLabel(`Permission of ${sam.email}`)).toHaveValue("read");

  const feedSwitch = dialog.getByRole("checkbox", { name: "Let apps subscribe to this calendar with a secret address" });
  await feedSwitch.click();
  await expect(feedSwitch).toBeChecked();
  const feed = dialog.getByRole("textbox", { name: "Secret address" });
  await expect(feed).toHaveValue(/\/ical\/[^/]+\/basic\.ics$/);
  // The confirmations go away before the screenshot.
  await expect(page.locator(".toast")).toHaveCount(0, { timeout: 15_000 });
  await snap(page, testInfo, "31-calendar-sharing");
  // Other calendar apps read the feed without signing in.
  const res = await request.get(await feed.inputValue());
  expect(res.status()).toBe(200);
  expect(res.headers()["content-type"]).toContain("text/calendar");
  const ics = await res.text();
  expect(ics).toContain("BEGIN:VCALENDAR");
  expect(ics).toContain("SUMMARY:Quarterly planning");
  await dialog.getByRole("button", { name: "Done" }).click();

  await sidebar(page).getByRole("button", { name: "Add calendar" }).click();
  await page.getByRole("menuitem", { name: "Browse calendars of holidays" }).click();
  const holidays = page.getByRole("dialog", { name: "Holiday calendars" });
  const us = holidays.getByRole("checkbox", { name: "United States" });
  await us.click();
  await expect(toast(page, "Added holidays in United States.")).toBeVisible();
  await expect(us).toBeChecked();
  await holidays.getByRole("button", { name: "Done" }).click();
  await expect(sidebar(page).getByText("Holidays in United States")).toBeVisible();

  await page.keyboard.press("m");
  await expect(page).toHaveURL(/\/calendar\/month$/);
  await expect(event(page, "Christmas Day")).toBeVisible();
  // Text on solid event colors meets the WCAG AA contrast ratio, 4.5:1.
  const ratios = await page.locator(".ev-bar:not(.pending, .tentative, .declined)").evaluateAll((bars) => {
    const luminance = (rgb: string) => {
      const [r, g, b] = (rgb.match(/\d+/g) ?? []).map((c) => {
        const s = Number(c) / 255;
        return s <= 0.04045 ? s / 12.92 : ((s + 0.055) / 1.055) ** 2.4;
      });
      return 0.2126 * r + 0.7152 * g + 0.0722 * b;
    };
    return bars.map((bar) => {
      const style = getComputedStyle(bar);
      const [hi, lo] = [luminance(style.color), luminance(style.backgroundColor)].sort((a, b) => b - a);
      return (hi + 0.05) / (lo + 0.05);
    });
  });
  expect(ratios.length).toBeGreaterThan(0);
  expect(Math.min(...ratios)).toBeGreaterThanOrEqual(4.5);
  await expect(toast(page, "Added holidays in United States.")).toBeHidden();
  await snap(page, testInfo, "30-calendar-month");
});

test("shows calendars shared with the user", async ({ page }) => {
  await open(page, sam, "/calendar/week/2030-12-16");
  await expect(sidebar(page).getByText("Priya Patel", { exact: true })).toBeVisible();
  await event(page, "Design review").click();
  const details = page.getByRole("dialog", { name: "Design review" });
  await expect(details).toContainText("Room 4B");
  // Sam may see the events, not change them.
  await expect(details.getByRole("button", { name: "Edit event" })).toHaveCount(0);
});

test("declines invitations while out of office", async ({ page }, testInfo) => {
  await open(page, priya, "/calendar/week/2030-12-23");
  await expect(page.getByRole("heading", { level: 1 })).toHaveText("December 2030");
  await page.keyboard.press("c");
  const editor = page.locator(".modal.event-editor");
  await editor.getByRole("button", { name: "Out of office" }).click();
  await expect(editor.getByRole("heading", { name: "New out of office" })).toBeVisible();
  await expect(editor.getByLabel("Title", { exact: true })).toHaveValue("Out of office");
  await editor.getByRole("checkbox", { name: "All day" }).check();
  await editor.getByLabel("Start date").fill("2030-12-23");
  await editor.getByLabel("End date").fill("2030-12-27");
  await editor.getByLabel("Invitations during this time").selectOption("new");
  const message = "I'm away for the holidays and back on December 30. For anything urgent, please contact Diego.";
  await editor.getByRole("textbox", { name: "Message" }).fill(message);
  await editor.getByRole("checkbox", { name: "Automatically reply to email with this message" }).check();
  await snap(page, testInfo, "32-calendar-out-of-office");
  await editor.getByRole("button", { name: "Save" }).click();
  await expect(toast(page, "Out of office scheduled.")).toBeVisible();
  await expect(event(page, "Out of office")).toBeVisible();

  // An invitation for that time is declined with the message.
  const [party] = await addEvents(diego, [
    {
      title: "Holiday party planning",
      start: ny("2030-12-24", "15:00"),
      end: ny("2030-12-24", "16:00"),
      guests: [{ email: priya.email, name: priya.name }],
      notify: true,
    },
  ]);
  await expect
    .poll(
      () =>
        withAPI(diego, async (api) => {
          const ev: EventJSON = await (await api.get(`/api/calendar/events/${party.id}`)).json();
          return ev.guests.find((g) => g.email === priya.email)?.status;
        }),
      { timeout: 20_000 },
    )
    .toBe("declined");
  await expect(event(page, "Holiday party planning")).toHaveClass(/\bdeclined\b/);
});

test.describe("on a phone", () => {
  test.use({ viewport: { width: 390, height: 844 }, deviceScaleFactor: 2, isMobile: true, hasTouch: true });

  test("shows a day at a time", async ({ page }, testInfo) => {
    await open(page, priya, "/calendar");
    await expect(page.locator(".cal-title")).toHaveText("Dec 18, 2030");
    await expect(event(page, "Lunch with Ada")).toBeVisible();
    await expect(event(page, "Standup")).toBeVisible();
    // The day fits the screen.
    expect(await page.evaluate(() => document.documentElement.scrollWidth <= window.innerWidth)).toBe(true);
    await snap(page, testInfo, "34-mobile-calendar");
  });
});
