import { defineConfig } from "@playwright/test";

const apiProxyTarget =
  process.env.E2E_API_PROXY_TARGET ?? "http://127.0.0.1:18090";
const channel = process.env.PLAYWRIGHT_CHANNEL;

export default defineConfig({
  testDir: "./e2e",
  testIgnore: ["**/._*"],
  fullyParallel: false,
  workers: 1,
  retries: process.env.CI ? 1 : 0,
  reporter: process.env.CI ? "github" : "list",
  use: {
    baseURL: "http://127.0.0.1:4173",
    trace: "retain-on-failure",
    channel: channel || undefined,
  },
  webServer: {
    command: "npm run dev -- --host 127.0.0.1 --port 4173",
    url: "http://127.0.0.1:4173/login",
    reuseExistingServer: !process.env.CI,
    env: {
      VITE_API_PROXY_TARGET: apiProxyTarget,
      VITE_DEV_AUTH: "true",
      VITE_OIDC_ISSUER: "",
    },
  },
});
