import { readFileSync } from "node:fs";
import { join } from "node:path";

import { expect, test } from "@playwright/test";

test.beforeEach(async ({ context }) => {
  const token = readFileSync(join(__dirname, ".runtime/access-token.txt"), "utf8").trim();
  await context.addInitScript((value) => {
    window.localStorage.setItem("artex_token", value);
    document.cookie = "sidebar_state=true; path=/";
  }, token);
});

for (const width of [768, 1024, 1440]) {
  test(`chat uses its available space at ${width}px`, async ({ page }) => {
    await page.setViewportSize({ width, height: 900 });
    await page.goto("/chat");
    const layout = page.getByTestId("chat-layout");
    await expect(layout.getByRole("button", { name: "新建对话" })).toBeVisible();
    const panes = layout.locator(":scope > div");
    await expect(panes).toHaveCount(2);
    await expect.poll(async () => {
      return layout.evaluate((grid) => {
        const parent = grid.parentElement!;
        const available = parent.clientWidth - parseFloat(getComputedStyle(parent).paddingLeft) - parseFloat(getComputedStyle(parent).paddingRight);
        const first = grid.children[0].getBoundingClientRect();
        const second = grid.children[1].getBoundingClientRect();
        const stacked = second.top >= first.bottom - 1;
        const sideBySide = second.left >= first.right - 1;
        return available >= 832 ? sideBySide : stacked;
      });
    }).toBe(true);
    const overflow = await layout.evaluate((grid) => grid.scrollWidth - grid.clientWidth);
    expect(overflow).toBeLessThanOrEqual(1);
  });
}

test("findings scroll inside the table at tablet width", async ({ page }) => {
  await page.setViewportSize({ width: 768, height: 900 });
  await page.goto("/function/findings");
  await expect(page.getByRole("heading", { name: "发现", exact: true })).toBeVisible();
  await page.getByRole("tab", { name: "全部发现" }).click();
  const table = page.locator('[data-slot="table-container"]').first();
  await expect(table).toBeVisible();
  const geometry = await table.evaluate((container) => {
    const main = container.closest("main")!;
    const box = container.getBoundingClientRect();
    const mainBox = main.getBoundingClientRect();
    container.scrollLeft = container.scrollWidth;
    return {
      canScroll: container.scrollLeft > 0,
      contained: box.left >= mainBox.left - 1 && box.right <= mainBox.right + 1,
      mainOverflow: main.scrollWidth - main.clientWidth,
    };
  });
  expect(geometry.canScroll).toBe(true);
  expect(geometry.contained).toBe(true);
  expect(geometry.mainOverflow).toBeLessThanOrEqual(1);
});
