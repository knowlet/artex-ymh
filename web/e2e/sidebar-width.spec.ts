import { readFileSync } from "node:fs";
import { join } from "node:path";

import { expect, test } from "@playwright/test";

const tokenPath = join(__dirname, ".runtime/access-token.txt");

test.beforeEach(async ({ context }) => {
  const token = readFileSync(tokenPath, "utf8").trim();
  await context.addInitScript((t) => {
    window.localStorage.setItem("artex_token", t);
  }, token);
});

for (const variant of ["sidebar", "floating", "inset"] as const) {
  test(`desktop ${variant} sidebar uses the compact width and releases space when collapsed`, async ({
    page,
    context,
    baseURL,
  }) => {
    await page.setViewportSize({ width: 1280, height: 900 });
    await context.addCookies([
      { name: "sidebar_variant", value: variant, url: baseURL! },
      { name: "sidebar_collapsible", value: "icon", url: baseURL! },
      { name: "sidebar_state", value: "true", url: baseURL! },
    ]);
    await page.goto("/function/findings");

    const sidebar = page.locator('[data-slot="sidebar"][data-variant]');
    const gap = page.locator('[data-slot="sidebar-gap"]');
    const container = page.locator('[data-slot="sidebar-container"]');
    const trigger = page.getByRole("button", { name: "Toggle Sidebar" });

    await expect(sidebar).toHaveAttribute("data-variant", variant);
    await expect(sidebar).toHaveAttribute("data-state", "expanded");
    await expect(gap).toHaveCSS("width", "224px");
    await expect(container).toHaveCSS("width", "224px");

    await trigger.click();
    await expect(sidebar).toHaveAttribute("data-state", "collapsed");
    await expect(gap).toHaveCSS("width", variant === "sidebar" ? "48px" : "64px");

    await trigger.click();
    await expect(sidebar).toHaveAttribute("data-state", "expanded");
    await expect(gap).toHaveCSS("width", "224px");
    await expect(container).toHaveCSS("width", "224px");
  });
}

test("mobile sidebar retains its independent drawer width", async ({ page }) => {
  await page.setViewportSize({ width: 390, height: 844 });
  await page.goto("/function/findings");
  await page.getByRole("button", { name: "Toggle Sidebar" }).click();

  const drawer = page.locator('[data-slot="sidebar"][data-mobile="true"]');
  await expect(drawer).toBeVisible();
  await expect(drawer).toHaveCSS("width", "288px");
  await expect(page.locator('[data-slot="sidebar-gap"]')).toHaveCount(0);
});
