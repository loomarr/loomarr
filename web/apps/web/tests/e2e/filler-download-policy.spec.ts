import { expect, test } from "@playwright/test";
import { installMockBackend } from "./mock-backend";

test("automatic downloads expose simple defaults with optional per-source control", async ({ page }) => {
  const backend = await installMockBackend(page, {
    authed: true,
    role: "admin",
    fillerEnabled: true,
  });

  await page.goto("/filler/manage");

  // The web mock's Manage is one list of tools, each opened by its own row (#1659).
  await expect(page.getByRole("region", { name: "Filler tools" })).toBeVisible({ timeout: 10_000 });
  await page.getByRole("link", { name: "Open Settings" }).click();
  await expect(page.getByRole("heading", { name: "Filler settings" })).toBeVisible({
    timeout: 10_000,
  });
  await page.getByRole("link", { name: /^Automatic downloads/ }).click();

  await expect(page.getByRole("heading", { name: "Automatic downloads" })).toBeVisible({
    timeout: 10_000,
  });
  await expect(
    page.getByText(
      "Every 6 hours, each source using these defaults can add up to 10 clips. Across 1 enabled source, one full check can add up to 10 clips.",
    ),
  ).toBeVisible({ timeout: 10_000 });
  const globalSchedule = page.getByRole("combobox", { name: "Look for new clips" });
  const globalLimit = page.getByRole("textbox", { name: "Add up to" });
  await expect(globalSchedule.locator("option:checked")).toHaveText("Every 6 hours");
  await expect(globalLimit).toHaveValue("10");
  await expect(page.getByRole("link", { name: "Storage limits", exact: true })).toBeVisible();

  await globalSchedule.selectOption({ label: "Every 12 hours" });
  await globalLimit.fill("4");
  await expect(
    page.getByText(
      "Every 12 hours, each source using these defaults can add up to 4 clips. Across 1 enabled source, one full check can add up to 4 clips.",
    ),
  ).toBeVisible();
  await page.getByRole("button", { name: "Save changes" }).click();

  await expect
    .poll(() => backend.state.edits)
    .toMatchObject({
      "filler.fetch.every": "12h0m0s",
      "filler.fetch.max_per_run": "4",
    });

  await page.goto("/filler/sources");
  await page
    .getByRole("button", {
      name: "Manage Classic television commercials from a deliberately long collection name",
    })
    .click();
  await page.getByRole("button", { name: /^Source settings/, expanded: false }).click();

  await expect(page.getByText("Uses your defaults: every 12 hours, up to 4 clips each check.")).toBeVisible();
  await expect(page.getByText(/^Next automatic check /)).toBeVisible();
  await page.getByRole("button", { name: /^Automatic downloads for this source/ }).click();
  await page.getByRole("radio", { name: "Use a different schedule" }).click();
  await page.getByRole("button", { name: /^Source check schedule/ }).click();
  await page.getByRole("radio", { name: "Custom" }).click();
  await page.getByRole("textbox", { name: "Source check interval" }).fill("2");
  await page.getByRole("textbox", { name: "Clips per source check" }).fill("3");
  await page.getByRole("button", { name: "Save automatic downloads" }).click();

  // The schedule is sent alone: naming the switch would make it the operator's choice (#5142).
  await expect
    .poll(() => backend.state.fillerSourcePatches)
    .toEqual([
      {
        id: "archive:long",
        body: {
          automaticDownloads: { mode: "custom", everySeconds: 7200, maxPerCheck: 3 },
        },
      },
    ]);

  await page.getByRole("button", { name: /^Automatic downloads for this source/ }).click();
  await page.getByRole("radio", { name: "Use automatic-download defaults" }).click();
  await page.getByRole("button", { name: "Save automatic downloads" }).click();
  await expect.poll(() => backend.state.fillerSourcePolicy).toEqual({ mode: "defaults" });

  await page.getByRole("button", { name: /^Automatic downloads for this source/ }).click();
  await page.getByRole("radio", { name: "Never download automatically" }).click();
  await page.getByRole("button", { name: "Save automatic downloads" }).click();
  await expect.poll(() => backend.state.fillerSourcePolicy).toEqual({ mode: "never" });
  await expect(
    page.getByText("Doesn’t download automatically. You can still look for clips yourself."),
  ).toBeVisible();
  await expect(page.getByText(/^Next automatic check /)).toHaveCount(0);

  await page.goto("/filler/settings/downloads");
  // A native <select>: its options are picked, not clicked (they are never "visible" to click).
  await page.getByRole("combobox", { name: "Look for new clips" }).selectOption({ label: "Never" });
  await expect(
    page.getByText(
      "Automatic downloads are off for sources using these defaults. No enabled sources are currently downloading automatically.",
    ),
  ).toBeVisible();
});

test("automatic download controls stay usable on a narrow, zoomed screen and from the keyboard", async ({
  page,
}) => {
  await installMockBackend(page, { authed: true, role: "admin", fillerEnabled: true });
  await page.setViewportSize({ width: 390, height: 844 });
  await page.goto("/filler/manage");

  const settingsLink = page.getByRole("link", { name: "Open Settings" });
  await settingsLink.focus();
  await page.keyboard.press("Enter");
  const downloadsLink = page.getByRole("link", { name: /^Automatic downloads/ });
  await downloadsLink.focus();
  await page.keyboard.press("Enter");
  await expect(page.getByRole("combobox", { name: "Look for new clips" })).toBeVisible();
  await expect(page.getByRole("textbox", { name: "Add up to" })).toBeVisible();

  await page.evaluate(() => {
    document.body.style.zoom = "2";
  });
  await expect(page.getByText(/one full check can add up to 10 clips/i)).toBeVisible();

  await page.goto("/filler/sources");
  await page.evaluate(() => {
    document.body.style.zoom = "2";
  });
  const manage = page.getByRole("button", {
    name: "Manage Classic television commercials from a deliberately long collection name",
  });
  await manage.focus();
  await page.keyboard.press("Enter");
  const workspace = page.getByRole("dialog", {
    name: "Classic television commercials from a deliberately long collection name",
  });
  await expect(workspace).toBeVisible();
  const sourceSettings = workspace.getByRole("button", { name: /^Source settings/, expanded: false });
  await sourceSettings.focus();
  await page.keyboard.press("Enter");
  // The DS Select is a button that names its value: "Automatic downloads for this source, Use …".
  await expect(workspace.getByRole("button", { name: /^Automatic downloads for this source/ })).toBeVisible();
  await expect(workspace.getByRole("button", { name: "Save automatic downloads" })).toBeVisible();
});
