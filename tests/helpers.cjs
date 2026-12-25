const { expect } = require("playwright/test");

const calculator = "/sites/llm-self-hosting/";
const contextCalculator = "/sites/mcp-context-cost/";

const apiModelNames = [
  "Claude Haiku 5.5",
  "GPT-6 Luna",
  "Gemini 3.5 Flash-Lite",
  ...(new Date().toISOString().slice(0, 10) > "2026-12-31"
    ? ["Amazon Ergo 1.0", "GPT-6.1 Terra", "Gemini 3.8 Flash"]
    : ["Gemini 3.8 Flash", "Amazon Ergo 1.0", "GPT-6.1 Terra"]),
  "Gemini 4 Hydrogen",
  "Claude Sonnet 5.5",
  "GPT-6.2 Sol",
  "Gemini 4 Neon",
  "Gemini 4 Carbon",
  "Claude Opus 5.5",
  "Claude Fable 5.2",
  "GPT-6.2 Astra",
];

// The `page` fixture guard below never sees pages of a context a journey opens itself.
const failOnPageErrors = (context) =>
  context.on("weberror", (webError) => {
    throw webError.error();
  });

const registerPageErrorGuard = (test) => {
  test.beforeEach(async ({ page }) => {
    page.on("pageerror", (error) => {
      throw error;
    });
  });
};

async function assertPagesRender(page, baseURL, paths) {
  const external = [];
  page.on("request", (request) => {
    if (new URL(request.url()).origin !== new URL(baseURL).origin) external.push(request.url());
  });
  for (const path of paths) {
    const response = await page.goto(path);
    expect(response.status(), path).toBe(200);
    await expect(page.locator("h1")).toHaveCount(1);
    const feed = page.locator("head link[rel=\"alternate\"][type=\"application/atom+xml\"]");
    await expect(feed).toHaveCount(1);
    const feedPath = path.startsWith("/news/") ? "/news/feed.xml" : "/articles/feed.xml";
    await expect(feed).toHaveAttribute("href", `https://www.fmind.dev${feedPath}`);
    const subscribe = page.locator("a[href=\"/articles/feed.xml\"]").first();
    if (path === "/connect" || path === "/scan") {
      await expect(subscribe).toHaveCount(0);
    } else {
      await expect(subscribe).toBeVisible();
      await expect(subscribe.locator("svg[aria-hidden=\"true\"]")).toBeVisible();
    }
    if (path.startsWith("/articles/") && path !== "/articles/") {
      const follow = page.getByRole("navigation", { name: "Follow Fmind", exact: true });
      await expect(follow.getByRole("link")).toHaveText(["Follow on LinkedIn", "Follow on X"]);
      await expect(page.locator("main a[href=\"/articles/feed.xml\"]")).toHaveCount(0);
    }
    const geometry = await page.evaluate(() => ({
      width: document.documentElement.clientWidth,
      content: document.documentElement.scrollWidth,
    }));
    expect(geometry.content, path).toBeLessThanOrEqual(geometry.width + 1);
    for (const image of await page.locator("img").all()) {
      await image.scrollIntoViewIfNeeded();
      await expect
        .poll(() => image.evaluate((element) => element.complete && element.naturalWidth > 0), { timeout: 30000 })
        .toBe(true);
    }
  }
  expect(external).toEqual([]);
}

module.exports = {
  apiModelNames,
  assertPagesRender,
  calculator,
  contextCalculator,
  failOnPageErrors,
  registerPageErrorGuard,
};
