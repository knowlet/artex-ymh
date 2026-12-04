import { expect, test } from "@playwright/test";

// Synthetic browser regression: the existing mock API never launches an MCP
// process or connects to the demo endpoints. Use playwright.mcp.config.ts.
test("MCP observations and tool cache follow checks and configuration edits", async ({ page, baseURL }, testInfo) => {
  await page.setViewportSize({ width: 1440, height: 1050 });
  const origin = new URL(baseURL!).origin;
  await page.route("**/*", (route) => {
    const url = route.request().url();
    return url.startsWith(`${origin}/`) || url.startsWith("data:") ? route.continue() : route.abort();
  });
  const errors: string[] = [];
  page.on("pageerror", (error) => errors.push(error.message));
  await page.goto("/system/mcp");
  await expect(page.getByRole("heading", { name: "MCP", exact: true })).toBeVisible();
  const card = (name: string) => page.locator('[data-slot="card"]').filter({ has: page.getByText(name, { exact: true }) });
  await expect(card("shodan").getByText("上次檢查成功", { exact: true })).toBeVisible();
  await expect(card("playwright").getByText("上次檢查失敗", { exact: true })).toBeVisible();
  await expect(card("playwright").getByText("3 個快取工具", { exact: true })).toBeVisible();
  const originalTime = await card("playwright").locator("time").getAttribute("datetime");
  await testInfo.attach("mcp-health-cards-synthetic", { body: await page.screenshot({ fullPage: true }), contentType: "image/png" });

  await card("playwright").getByText("playwright", { exact: true }).click();
  const dialog = page.getByRole("dialog");
  await dialog.getByRole("tab", { name: /工具列表/ }).click();
  await expect(dialog.getByText("上次檢查失敗", { exact: true })).toBeVisible();
  await expect(dialog.getByText("工具清單為快取；檢查只連線並讀取工具清單，不會執行工具。", { exact: true })).toBeVisible();
  await expect(dialog.getByText("browser_snapshot", { exact: true })).toBeVisible();
  await dialog.getByRole("button", { name: "檢查連線並更新工具", exact: true }).click();
  await expect(dialog.getByText("上次檢查成功", { exact: true })).toBeVisible();
  await expect(card("playwright").getByText("上次檢查成功", { exact: true })).toBeAttached();
  const checkedTime = await dialog.locator("time").getAttribute("datetime");
  expect(checkedTime).not.toBe(originalTime);
  expect(Number.isFinite(Date.parse(checkedTime!))).toBe(true);
  await testInfo.attach("mcp-health-check-synthetic", { body: await page.screenshot({ fullPage: true }), contentType: "image/png" });

  await dialog.getByRole("tab", { name: "配置", exact: true }).click();
  await dialog.getByLabel("命令", { exact: true }).fill("synthetic-demo-command");
  await dialog.getByRole("button", { name: "保存", exact: true }).click();
  await dialog.getByRole("tab", { name: /工具列表/ }).click();
  await expect(dialog.getByText("尚未檢查", { exact: true })).toBeVisible();
  await expect(dialog.getByText("0 个工具", { exact: true })).toBeVisible();
  await expect(dialog.getByText("browser_snapshot", { exact: true })).toHaveCount(0);
  await expect(card("playwright").getByText("尚無快取工具", { exact: true })).toBeAttached();
  await testInfo.attach("mcp-health-config-reset-synthetic", { body: await page.screenshot({ fullPage: true }), contentType: "image/png" });
  expect(errors).toEqual([]);
});
