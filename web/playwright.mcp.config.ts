import { defineConfig, devices } from "@playwright/test";

const externalBase = process.env.MCP_E2E_WEB_URL?.trim() ?? "";
const baseURL = externalBase || "http://127.0.0.1:3317";
const executablePath = process.env.PLAYWRIGHT_CHROMIUM_EXECUTABLE_PATH?.trim();

export default defineConfig({
  testDir: "./e2e",
  testMatch: "**/mcp-health.spec.ts",
  timeout: 90_000,
  expect: { timeout: 15_000 },
  fullyParallel: false,
  workers: 1,
  reporter: "list",
  use: {
    ...devices["Desktop Chrome"],
    baseURL,
    locale: "zh-TW",
    timezoneId: "Asia/Taipei",
    trace: "retain-on-failure",
    screenshot: "only-on-failure",
    ...(executablePath ? { launchOptions: { executablePath } } : {}),
  },
  webServer: externalBase
    ? undefined
    : {
        command: "npm run dev -- --webpack --hostname 127.0.0.1 --port 3317",
        env: { NEXT_PUBLIC_MOCK: "1", NEXT_TELEMETRY_DISABLED: "1" },
        url: `${baseURL}/system/mcp`,
        reuseExistingServer: false,
        timeout: 180_000,
        cwd: __dirname,
      },
});
