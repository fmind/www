const { test, expect } = require("playwright/test");
const { setTimeout: delay } = require("node:timers/promises");

const calculator = "/sites/llm-self-hosting/";
const contextCalculator = "/sites/mcp-context-cost/";

// The `page` fixture guard below never sees pages of a context a journey opens itself.
const failOnPageErrors = (context) =>
  context.on("weberror", (webError) => {
    throw webError.error();
  });

test("portfolio navigation remains usable without JavaScript", async ({ browser }, testInfo) => {
  const context = await browser.newContext({ ...testInfo.project.use, javaScriptEnabled: false });
  try {
    const page = await context.newPage();
    await page.goto("/");
    const navigation = page.getByRole("navigation", { name: "Primary navigation" });
    await page.setViewportSize({ width: 1024, height: 900 });
    await page.locator("#section-menu summary").click();
    await page.getByRole("navigation", { name: "Portfolio sections" }).getByRole("link", {
      name: "Services",
      exact: true,
    }).click();
    await expect(page).toHaveURL(/#services$/);
    await navigation.getByRole("link", { name: "Articles", exact: true }).click();
    await expect(page).toHaveURL(/\/articles\/$/);
    await navigation.getByRole("link", { name: "News", exact: true }).click();
    await expect(page).toHaveURL(/\/news\/$/);
    await navigation.getByRole("link", { name: "Sites", exact: true }).click();
    await expect(page).toHaveURL(/\/sites\/$/);
  } finally {
    await context.close();
  }
});

test(
  "consent choices can be revised on every page without loading analytics before acceptance",
  async ({ browser, baseURL }, testInfo) => {
    // Exercise the production hostname with candidate responses; Google requests
    // are fulfilled locally so accepting in this test never sends analytics.
    const context = await browser.newContext({ ...testInfo.project.use, storageState: undefined });
    failOnPageErrors(context);
    try {
      if (new URL(baseURL).origin !== "https://www.fmind.dev") {
        await context.route("https://www.fmind.dev/**", async (route) => {
          const url = new URL(route.request().url());
          const response = await route.fetch({ url: new URL(url.pathname + url.search, baseURL).href });
          await route.fulfill({ response });
        });
      }
      await context.route(
        /https:\/\/([^/]+\.)?google(tagmanager|-analytics)?\.com\//,
        (route) => route.fulfill({ contentType: "application/javascript", body: "" }),
      );
      const page = await context.newPage();
      const google = [];
      page.on("request", (request) => {
        if (/(^|\.)google(tagmanager|-analytics)?\.com$/.test(new URL(request.url()).hostname)) {
          google.push(request.url());
        }
      });
      await page.goto("https://www.fmind.dev/");
      const banner = page.getByRole("region", { name: "Cookie consent" });
      await expect(banner).toBeVisible();
      await expect(banner.locator("p")).toHaveCount(2);
      await expect(banner.locator("p").first()).toHaveText(
        "With your consent, Google Analytics measures which pages help visitors so I can improve them.",
      );
      const settings = page.getByRole("button", { name: "Cookie settings", exact: true });
      await banner.getByRole("button", { name: "Reject", exact: true }).click();
      await expect(banner).toBeHidden();
      // Initial dismissal moves focus into main content without jumping down to the footer.
      await expect(page.locator("#main-content")).toBeFocused();
      expect(await page.evaluate(() => scrollY)).toBe(0);
      expect(await page.evaluate(() => localStorage.getItem("fmind-consent"))).toBe("denied");
      await page.reload();
      await expect(banner).toBeHidden();
      await page.locator("footer").getByRole("link", { name: "Privacy", exact: true }).click();
      await expect(page).toHaveURL(/\/privacy$/);
      expect(google).toEqual([]);
      // Reopening from Cookie settings supports Escape to dismiss and returns focus to the opener.
      await settings.click();
      await expect(banner).toBeVisible();
      await page.keyboard.press("Escape");
      await expect(banner).toBeHidden();
      await expect(settings).toBeFocused();
      await settings.click();
      await banner.getByRole("button", { name: "Accept", exact: true }).click();
      await expect.poll(() => google.length).toBe(1);
      expect(await page.evaluate(() => localStorage.getItem("fmind-consent"))).toBe("granted");
      // gtag.js checks this flag before sending; consent "denied" alone still sends cookieless pings.
      const optOut = "ga-disable-" + new URL(google[0]).searchParams.get("id");
      expect(await page.evaluate((flag) => window[flag], optOut)).toBe(false);
      for (const choice of ["Reject", "Accept"]) {
        await settings.click();
        await banner.getByRole("button", { name: choice, exact: true }).click();
        await expect(settings).toBeFocused();
        const consent = await page.evaluate(() =>
          window.dataLayer.filter((entry) => entry[0] === "consent").at(-1)[2].analytics_storage
        );
        expect(consent).toBe(choice === "Accept" ? "granted" : "denied");
        expect(await page.evaluate((flag) => window[flag], optOut)).toBe(choice === "Reject");
      }
      expect(google).toHaveLength(1);
      await settings.click();
      await banner.getByRole("button", { name: "Reject", exact: true }).click();
      for (const path of ["/connect", "/scan"]) {
        await page.goto("https://www.fmind.dev" + path);
        await expect(banner).toBeHidden();
        await settings.click();
        await expect(banner).toBeVisible();
        await expect(banner.getByRole("button", { name: "Accept", exact: true })).toBeFocused();
        await page.keyboard.press("Tab");
        await expect(banner.getByRole("button", { name: "Reject", exact: true })).toBeFocused();
        await page.keyboard.press("Enter");
        await expect(banner).toBeHidden();
        await expect(settings).toBeFocused();
      }
      expect(google).toHaveLength(1);
      await page.setViewportSize({ width: 320, height: 568 });
      await page.evaluate(() => document.fonts.ready);
      expect(await page.evaluate(() => document.documentElement.scrollHeight <= innerHeight)).toBe(true);
      await expect(settings).toBeInViewport();
      await page.screenshot({ path: testInfo.outputPath("scan-small-phone-consent.png"), fullPage: true });
    } finally {
      await context.unrouteAll({ behavior: "ignoreErrors" });
      await context.close();
    }
  },
);

test.beforeEach(async ({ page }) => {
  page.on("pageerror", (error) => {
    throw error;
  });
});

test("the open consent banner never hides keyboard focus", async ({ browser, baseURL }, testInfo) => {
  // Reduced motion makes focus scrolling instant, so each position is final when measured.
  const context = await browser.newContext({
    ...testInfo.project.use,
    storageState: undefined,
    reducedMotion: "reduce",
    viewport: { width: 375, height: 800 },
  });
  failOnPageErrors(context);
  try {
    if (new URL(baseURL).origin !== "https://www.fmind.dev") {
      await context.route("https://www.fmind.dev/**", async (route) => {
        const url = new URL(route.request().url());
        await route.fulfill({ response: await route.fetch({ url: new URL(url.pathname + url.search, baseURL).href }) });
      });
    }
    await context.route(/https:\/\/([^/]+\.)?google(tagmanager|-analytics)?\.com\//, (route) => route.abort());
    const page = await context.newPage();
    for (const path of ["/", "/articles/", contextCalculator]) {
      await page.goto(`https://www.fmind.dev${path}`);
      const banner = page.getByRole("region", { name: "Cookie consent" });
      await expect(banner).toBeVisible();
      // The banner follows the skip link, so its choices are reached first.
      await page.keyboard.press("Tab");
      await page.keyboard.press("Tab");
      await expect(banner.getByRole("link", { name: "Privacy" })).toBeFocused();
      for (let index = 0; index < 75; index += 1) {
        await page.keyboard.press("Tab");
        const hidden = await page.evaluate(() => {
          const active = document.activeElement;
          const consent = document.getElementById("consent");
          if (!active || active === document.body || consent.contains(active)) return "";
          const box = active.getBoundingClientRect();
          const consentTop = consent.getBoundingClientRect().top;
          const scrollFloor = window.innerHeight
            - parseFloat(getComputedStyle(document.documentElement).scrollPaddingBottom);
          // A scrollable region taller than the space above the banner cannot fit both edges at once;
          // it must stay in view above the banner while every control inside fits whole.
          const obscured = active.getAttribute("tabindex") === "0" && box.height > scrollFloor
            ? box.top >= consentTop - 48 || box.bottom <= 48
            : box.bottom > consentTop + 0.5;
          return box.height > 0 && obscured
            ? (active.textContent || active.getAttribute("aria-label") || active.tagName).trim()
            : "";
        });
        expect(hidden, `${path} focus under the banner`).toBe("");
      }
    }
  } finally {
    await context.unrouteAll({ behavior: "ignoreErrors" });
    await context.close();
  }
});

test("readers can subscribe and follow without JavaScript", async ({ browser }, testInfo) => {
  const context = await browser.newContext({ ...testInfo.project.use, javaScriptEnabled: false });
  try {
    const page = await context.newPage();
    await page.goto("/articles/");
    const subscribe = page.locator("main header").getByRole("link", { name: "Subscribe via RSS" });
    await expect(subscribe).toBeVisible();
    await expect(subscribe.locator("svg")).toBeVisible();
    const hint = "Get new articles in your feed reader. Copy the RSS link into your reader to subscribe.";
    await expect(page.locator("main header").getByText(hint, { exact: true })).toBeVisible();
    const hintBounds = await page.locator("main header").getByText(hint, { exact: true }).boundingBox();
    const buttonBounds = await subscribe.boundingBox();
    expect(hintBounds.y + hintBounds.height).toBeLessThanOrEqual(buttonBounds.y);
    await subscribe.focus();
    await expect(subscribe).toBeFocused();
    const [response] = await Promise.all([
      page.waitForResponse((response) => new URL(response.url()).pathname === "/articles/feed.xml"),
      subscribe.press("Enter"),
    ]);
    expect(response.status()).toBe(200);
    expect(response.headers()["content-type"]).toContain("application/atom+xml");
    expect(await response.text()).toContain("xmlns=\"http://www.w3.org/2005/Atom\"");
    await page.goto("/articles/the-affordable-ai-agents/");
    await expect(page.locator("main").getByText(hint, { exact: true })).toHaveCount(0);
    await expect(page.locator("main a[href=\"/articles/feed.xml\"]")).toHaveCount(0);
    const follow = page.getByRole("navigation", { name: "Follow Fmind", exact: true });
    await follow.scrollIntoViewIfNeeded();
    for (
      const [name, href] of [
        ["Follow on LinkedIn", "https://www.linkedin.com/in/fmind-dev/"],
        ["Follow on X", "https://x.com/fmind_dev"],
      ]
    ) {
      const link = follow.getByRole("link", { name, exact: true });
      await expect(link).toBeVisible();
      await expect(link).toHaveAttribute("href", href);
      await expect(link).toHaveAttribute("rel", "noopener noreferrer");
      await expect(link.locator("svg")).toBeVisible();
      await link.focus();
      await expect(link).toBeFocused();
    }
    await page.locator("main footer > div").first().screenshot({ path: testInfo.outputPath("article-follow.png") });
  } finally {
    await context.close();
  }
});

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

test(
  "published portfolio, news, and site pages render without overflow, missing images, or external assets",
  async ({ page, request, baseURL }) => {
    test.setTimeout(180000);
    const profile = await (await request.get("/api/profile")).json();
    const sitemapResponse = await request.get("/sitemap.xml");
    expect(sitemapResponse.status()).toBe(200);
    const sitemapPaths = [...(await sitemapResponse.text()).matchAll(/<loc>([^<]+)<\/loc>/g)]
      .map(([, location]) => new URL(location).pathname);
    // News editions are noindex, so they stay out of the sitemap; /news/ links every one of them.
    const newsIndex = await (await request.get("/news/")).text();
    const newsEditions = [
      ...new Set([...newsIndex.matchAll(/href="(\/news\/\d{4}-\d{2}-\d{2}(?:-[a-z0-9]+(?:-[a-z0-9]+)*)?\/)"/g)]
        .map(([, path]) => path)),
    ];
    expect(newsEditions.length).toBeGreaterThan(0);
    expect(sitemapPaths.filter((path) => /^\/news\/./.test(path))).toEqual([]);
    const nonArticlePaths = [
      "/",
      "/connect",
      "/privacy",
      "/agents",
      "/articles/",
      "/news/",
      "/sites/",
      ...profile.site_pages.map((site) => new URL(site.url).pathname),
    ];
    const paths = [
      ...nonArticlePaths,
      ...profile.articles.map((article) => new URL(article.url).pathname),
    ];
    // Discovery must stay closed over the indexable pages.
    expect([...new Set(sitemapPaths)].sort()).toEqual([...new Set(paths)].sort());
    expect(sitemapPaths).toHaveLength(paths.length);
    // The QR display and representative news editions (newest, special-topic slug, oldest)
    // are intentionally noindex but need the same rendering checks; all editions are
    // validated at startup and use the same image-free template.
    const specialNewsEdition = newsEditions.find((path) => !/^\/news\/\d{4}-\d{2}-\d{2}\/$/.test(path));
    const sampledNewsEditions = [
      ...new Set([newsEditions[0], specialNewsEdition ?? newsEditions[1], newsEditions.at(-1)].filter(Boolean)),
    ];
    await assertPagesRender(page, baseURL, [...nonArticlePaths, "/scan", ...sampledNewsEditions]);
  },
);

const articleSweepShards = 4;
for (let shard = 0; shard < articleSweepShards; shard += 1) {
  test(
    `published articles (${
      shard + 1
    }/${articleSweepShards}) render without overflow, missing images, or external assets`,
    async ({ page, request, baseURL }) => {
      test.setTimeout(180000);
      const profile = await (await request.get("/api/profile")).json();
      const paths = profile.articles
        .filter((_, index) => index % articleSweepShards === shard)
        .map((article) => new URL(article.url).pathname);
      await assertPagesRender(page, baseURL, paths);
    },
  );
}

test("cost chart labels remain legible and contained at the tablet breakpoint", async ({ page }) => {
  await page.setViewportSize({ width: 640, height: 900 });
  await page.goto(calculator + "?mode=advanced");

  const geometry = await page.locator("[data-cost-explorer] svg").evaluate((svg) => {
    const chart = svg.getBoundingClientRect();
    const labels = [...svg.querySelectorAll("text")]
      .filter((label) => getComputedStyle(label).display !== "none")
      .map((label) => {
        const bounds = label.getBoundingClientRect();
        return {
          label: label.textContent.trim(),
          height: bounds.height,
          left: bounds.left,
          right: bounds.right,
          top: bounds.top,
          bottom: bounds.bottom,
        };
      });
    const overlaps = [];
    for (let left = 0; left < labels.length; left += 1) {
      for (let right = left + 1; right < labels.length; right += 1) {
        const first = labels[left];
        const second = labels[right];
        if (
          first.left < second.right && first.right > second.left
          && first.top < second.bottom && first.bottom > second.top
        ) {
          overlaps.push(`${first.label} / ${second.label}`);
        }
      }
    }
    return {
      chart: { left: chart.left, right: chart.right, top: chart.top, bottom: chart.bottom },
      labels,
      overlaps,
      viewportWidth: document.documentElement.clientWidth,
      contentWidth: document.documentElement.scrollWidth,
    };
  });

  expect(geometry.labels.length).toBeGreaterThan(0);
  expect(geometry.contentWidth).toBeLessThanOrEqual(geometry.viewportWidth + 1);
  expect(geometry.overlaps).toEqual([]);
  for (const label of geometry.labels) {
    expect(label.height, label.label).toBeGreaterThanOrEqual(12);
    expect(label.left, label.label).toBeGreaterThanOrEqual(geometry.chart.left - 1);
    expect(label.right, label.label).toBeLessThanOrEqual(geometry.chart.right + 1);
    expect(label.top, label.label).toBeGreaterThanOrEqual(geometry.chart.top - 1);
    expect(label.bottom, label.label).toBeLessThanOrEqual(geometry.chart.bottom + 1);
  }
});

test("conference contact actions and QR display work without JavaScript", async ({ browser }, testInfo) => {
  const context = await browser.newContext({ ...testInfo.project.use, javaScriptEnabled: false });
  try {
    const page = await context.newPage();
    await page.goto("/connect");
    await expect(page.getByRole("heading", { name: "Médéric Hurier (Fmind)", exact: true })).toBeVisible();
    await expect(page.getByText("Based in Luxembourg", { exact: true })).toBeVisible();
    await expect(page.getByText("Médéric Hurier (Fmind)", { exact: true })).toBeVisible();
    const linkedIn = page.getByRole("link", { name: "Connect on LinkedIn" });
    await expect(linkedIn).toBeInViewport();
    await expect(linkedIn).toHaveAttribute("href", "https://www.linkedin.com/in/fmind-dev/");
    const save = page.getByRole("link", { name: "Save my contact" });
    await expect(save).toBeInViewport();
    const cardDownload = page.waitForEvent("download");
    await save.click();
    const card = await cardDownload;
    expect(card.suggestedFilename()).toBe("mederic-hurier.vcf");
    expect(await card.failure()).toBeNull();
    await expect(page.getByRole("navigation", { name: "Connect with Médéric" }).getByRole("link"))
      .toHaveText(["Connect on LinkedIn", "Go to my website", "💾Save my contact"]);
    const website = page.getByRole("link", { name: "Go to my website", exact: true });
    await expect(website).toHaveAttribute("href", "/");
    await expect(website).toBeInViewport();
    await expect(page.getByRole("link", { name: "Email me" })).toHaveCount(0);
    await expect(page.getByRole("link", { name: "Explore my work" })).toHaveCount(0);
    const home = page.locator("header").getByRole("link", { name: "Fmind.dev", exact: true });
    await expect(home).toHaveAttribute("href", "/");
    await home.focus();
    await expect(home).toBeFocused();
    await page.keyboard.press("Tab");
    await expect(linkedIn).toBeFocused();
    await page.keyboard.press("Tab");
    await expect(website).toBeFocused();
    await page.keyboard.press("Tab");
    await expect(save).toBeFocused();
    await expect(page.getByRole("img", { name: /QR code/ })).toHaveCount(0);
    await page.screenshot({ path: testInfo.outputPath("connect.png"), fullPage: true });
    await website.click();
    await expect(page).toHaveURL(/\/$/);
    await page.goto("/scan");
    await expect(page.getByRole("heading", { name: "Médéric Hurier (Fmind)", exact: true })).toBeVisible();
    await expect(page.getByText("Based in Luxembourg", { exact: true })).toBeVisible();
    const qr = page.getByRole("img", { name: /QR code opening Médéric Hurier/ });
    await expect(qr).toBeVisible();
    await expect(qr).toHaveJSProperty("naturalWidth", 296);
    await expect(qr).toBeInViewport();
    await page.screenshot({ path: testInfo.outputPath("scan.png"), fullPage: true });
    const destination = page.getByRole("link", { name: "www.fmind.dev/connect", exact: true });
    await expect(destination).toHaveAttribute("href", "https://www.fmind.dev/connect");
    await expect(page.getByText("Open your phone’s camera to connect on LinkedIn or save my contact.")).toHaveCount(0);
    await expect(page.getByText("Already on your phone? Tap the link above.")).toHaveCount(0);
    await page.setViewportSize({ width: 320, height: 568 });
    await page.evaluate(() => document.fonts.ready);
    expect(await page.evaluate(() => document.documentElement.scrollHeight <= innerHeight)).toBe(true);
    await page.screenshot({ path: testInfo.outputPath("scan-small-phone.png"), fullPage: true });
    for (const path of ["/connect", "/scan"]) {
      await page.setViewportSize({ width: 320, height: 740 });
      await page.goto(path);
      await page.evaluate(() => document.fonts.ready);
      expect(await page.evaluate(() => document.documentElement.scrollWidth <= innerWidth)).toBe(true);
      const brand = page.locator("header").getByRole("link", { name: "Fmind.dev", exact: true });
      await expect(brand).toHaveAttribute("href", "/");
      const logo = brand.locator("img");
      await expect(logo).toBeVisible();
      await expect(logo).toHaveAttribute("alt", "");
      expect(await logo.evaluate((img) => img.complete && img.naturalWidth > 0)).toBe(true);
      const logoBounds = await logo.boundingBox();
      const labelBounds = await brand.locator("span").boundingBox();
      expect(logoBounds.x + logoBounds.width).toBeLessThan(labelBounds.x);
      expect(Math.abs(logoBounds.y + logoBounds.height / 2 - labelBounds.y - labelBounds.height / 2))
        .toBeLessThanOrEqual(1);
      await expect(page.locator("h1")).toHaveCount(1);
      const portrait = page.getByRole("img", { name: "Médéric Hurier", exact: true });
      await expect(portrait).toBeVisible();
      const headingBounds = await page.locator("h1").boundingBox();
      const portraitBounds = await portrait.boundingBox();
      expect(portraitBounds.y + portraitBounds.height).toBeLessThanOrEqual(headingBounds.y);
      await expect(page.locator("h1")).toHaveCSS("color", "rgb(23, 78, 166)");
      await expect(page.getByText("AI Agents, MLOps & Security", { exact: true })).toBeVisible();
      await expect(page.getByRole("link", { name: /RSS/ })).toHaveCount(0);
    }
  } finally {
    await context.close();
  }
});

test("menu remains usable when storage is blocked", async ({ page }) => {
  await page.addInitScript(() =>
    Object.defineProperty(window, "localStorage", {
      get() {
        throw new DOMException("Storage blocked", "SecurityError");
      },
    })
  );
  await page.goto("/");
  await expect(page.locator("html")).toHaveAttribute("data-theme", "light");
  await page.setViewportSize({ width: 1024, height: 844 });
  await page.locator("#section-menu summary").click();
  await expect(page.locator("#section-menu nav")).toBeVisible();
  await page.keyboard.press("Escape");
  await expect(page.locator("#section-menu nav")).toBeHidden();
  await expect(page.locator("#section-menu summary")).toBeFocused();
});

test("short desktop menu scrolls to every destination", async ({ page }) => {
  // A short desktop viewport exercises the dropdown scrolling boundary.
  await page.setViewportSize({ width: 1024, height: 320 });
  await page.goto("/");
  await page.locator("#section-menu summary").click();
  const menu = page.locator("#section-menu nav");
  const bounds = await menu.boundingBox();
  expect(bounds.y + bounds.height).toBeLessThanOrEqual(320);
  const last = menu.getByRole("link").last();
  await last.focus();
  await expect(last).toBeInViewport();
  expect(await menu.evaluate((element) => element.scrollTop)).toBeGreaterThan(0);
  await page.keyboard.press("Escape");
  await expect(page.locator("#section-menu summary")).toBeFocused();
});

test("Theme and CLI appear only in the footer", async ({ page }) => {
  for (const width of [page.viewportSize().width, 640, 1280, 1536]) {
    await page.setViewportSize({ width, height: 900 });
    await page.goto("/");
    const navigation = page.getByRole("navigation", { name: "Primary navigation" });
    const footer = page.getByRole("navigation", { name: "Footer navigation" });
    for (const [label, repository] of [["Theme", "theme"], ["CLI", "cli"]]) {
      const name = `${label} (external GitHub page)`;
      await expect(navigation.getByRole("link", { name, exact: true, includeHidden: true })).toHaveCount(0);
      const link = footer.getByRole("link", { name, exact: true });
      await expect(link).toHaveCount(1);
      await expect(link).toBeVisible();
      await expect(link).toHaveAttribute("href", `https://github.com/fmind/${repository}`);
      await expect(link).toHaveAttribute("rel", "noopener noreferrer");
      await expect(link).toHaveAttribute("target", "_blank");
    }
    expect(await page.evaluate(() => document.documentElement.scrollWidth <= innerWidth)).toBe(true);
  }
});

test("homepage presents the headline, six skills, and responsive social links", async ({ page }, testInfo) => {
  await page.goto("/");
  await expect(page.locator("header").getByRole("img", { name: "Fmind.dev logo", exact: true })).toBeVisible();
  await expect(page.locator("header a[href='/'] span")).toHaveText("Fmind.dev");
  await expect(page.locator("header a[href='/'] span")).toBeVisible({ visible: page.viewportSize().width >= 1280 });
  const sections = await page.locator("main section").evaluateAll((items) => items.map((item) => item.id));
  expect(sections).toEqual(["about", "services", "work-experience", "certifications", "projects"]);
  const white = "rgb(255, 255, 255)";
  const gray = await page.locator("main .hero").evaluate((element) => getComputedStyle(element).backgroundColor);
  expect(gray).not.toBe(white);
  const backgrounds = await page.locator("main section").evaluateAll((items) =>
    items.map((item) => getComputedStyle(item).backgroundColor)
  );
  expect(backgrounds).toEqual([white, gray, white, gray, white]);
  for (
    const [selector, color] of [
      ["#services .card", white],
      ["#work-experience .card-side", gray],
      ["#projects .card", gray],
    ]
  ) {
    await expect(page.locator(selector).first()).toHaveCSS("background-color", color);
  }
  const project = page.getByRole("link", { name: "Send Email", exact: true }).first();
  await expect(project).toHaveAttribute("href", "mailto:contact@fmind.dev");
  const mentoring = page.getByRole("link", { name: "Book Mentoring", exact: true }).first();
  await expect(page.getByText("Mentoring is a paid, one-hour session.", { exact: true })).toHaveCount(0);
  await expect(mentoring).not.toHaveAttribute("aria-describedby");
  await expect(mentoring).toHaveAttribute("href", /^https:\/\/calendar\.google\.com\//);
  await expect(page.locator("#services")).toContainText("Not available for new missions");
  const headline = page.locator("[data-hero-headline]");
  await expect(headline.locator(":scope > span")).toHaveText([
    "Freelance AI Architect • AI Agents, MLOps & Security",
    "PhD • VC Expert Advisor • AAIF Ambassador",
  ]);
  await expect(headline).toBeVisible();
  expect(await headline.evaluate((element) => parseFloat(getComputedStyle(element).fontSize)))
    .toBe(page.viewportSize().width >= 768 ? 24 : 18);
  if (page.viewportSize().width >= 1280) {
    const geometry = await headline.evaluate((element) => ({
      height: element.getBoundingClientRect().height,
      lineHeight: parseFloat(getComputedStyle(element).lineHeight),
    }));
    expect(geometry.height).toBeCloseTo(geometry.lineHeight * 2, 0);
  }
  await expect(page.locator("#about h4")).toHaveText([
    "Agentic Orchestration",
    "Production MLOps",
    "Security-First AI",
    "Technical Strategy",
    "Data Science & ML",
    "Python Development",
  ]);
  await expect(page.locator("#certifications").getByText("Active", { exact: true })).toHaveCount(2);
  await expect(page.locator("#certifications").getByText("Past credential", { exact: true })).toHaveCount(4);
  const socials = page.locator("header").getByRole("group", { name: "Social profiles" });
  await expect(page.locator("footer").getByRole("group", { name: "Social profiles" })).toHaveCount(0);
  const brand = await page.getByRole("link", { name: "Fmind.dev home", exact: true }).boundingBox();
  const socialBounds = await socials.boundingBox();
  expect(brand.x + brand.width).toBeLessThanOrEqual(socialBounds.x);
  expect(Math.abs(brand.y + brand.height / 2 - socialBounds.y - socialBounds.height / 2)).toBeLessThan(1);
  if (page.viewportSize().width < 1280) {
    const portfolio = await page.getByRole("navigation", { name: "Primary navigation" })
      .getByRole("link", { name: "Portfolio", exact: true }).boundingBox();
    expect(Math.abs(portfolio.y + portfolio.height / 2 - socialBounds.y - socialBounds.height / 2)).toBeLessThan(1);
    expect(portfolio.x + portfolio.width).toBeLessThanOrEqual(socialBounds.x);
    await expect(page.locator("#section-menu summary")).toBeHidden();
  }
  const profiles = {
    "LinkedIn": "https://www.linkedin.com/in/fmind-dev/",
    "GitHub": "https://github.com/fmind",
    "X (Twitter)": "https://x.com/fmind_dev",
    "YouTube": "https://www.youtube.com/@fmind-dev",
  };
  await expect(socials.getByRole("link")).toHaveCount(Object.keys(profiles).length);
  for (const [name, url] of Object.entries(profiles)) {
    const link = socials.getByRole("link", { name, exact: true });
    await expect(link).toBeInViewport();
    await expect(link).toHaveAttribute("href", url);
    const bounds = await link.locator("svg").boundingBox();
    expect(await link.evaluate((element) => getComputedStyle(element).color)).toBe(
      "rgb(32, 33, 36)",
    );
    const iconSize = page.viewportSize().width < 640 ? 16 : 20;
    expect(bounds.width).toBe(iconSize);
    expect(bounds.height).toBe(iconSize);
    const target = await link.boundingBox();
    expect(target.width).toBeGreaterThanOrEqual(page.viewportSize().width < 640 ? 24 : 44);
    expect(target.height).toBeGreaterThanOrEqual(40);
  }
  await page.evaluate(() => window.scrollTo(0, 0));
  await page.screenshot({ path: testInfo.outputPath("home-header.png") });
  await page.locator("#about").scrollIntoViewIfNeeded();
  const biography = await page.locator("#about .prose").boundingBox();
  if (page.viewportSize().width >= 1280) expect(biography.width).toBeGreaterThan(1000);
  await page.screenshot({ path: testInfo.outputPath("home-about.png") });
  const footer = page.locator("footer");
  await expect(footer.locator("a[href^=\"https://\"]")).toHaveCount(2);
  // Resolve deferred section heights before inspecting the footer position.
  for (const section of await page.locator("main section").all()) await section.scrollIntoViewIfNeeded();
  await footer.scrollIntoViewIfNeeded();
  const rows = await footer.locator("p, nav").evaluateAll((elements) =>
    elements.map((element) => {
      const bounds = element.getBoundingClientRect();
      return bounds.y + bounds.height / 2;
    })
  );
  if (page.viewportSize().width >= 1280) {
    expect(Math.max(...rows) - Math.min(...rows)).toBeLessThan(1);
  }
  expect(await footer.evaluate((element) => element.getBoundingClientRect().height)).toBeGreaterThan(80);
  expect(await footer.locator("nav").evaluate((element) => parseFloat(getComputedStyle(element).fontSize)))
    .toBe(14);
  for (const link of await footer.locator("nav a").all()) {
    expect(await link.evaluate((element) => getComputedStyle(element).textDecorationLine)).toBe("underline");
    expect(await link.evaluate((element) => getComputedStyle(element).color)).toBe(
      "rgb(23, 78, 166)",
    );
  }
  await footer.getByRole("link", { name: "MCP", exact: true }).focus();
  await expect(footer.getByRole("link", { name: "MCP", exact: true })).toBeInViewport();
  await page.screenshot({ path: testInfo.outputPath("home-footer.png") });
});

test("hidden mobile section navigation avoids layout work and resumes on desktop", async ({ page }) => {
  await page.addInitScript(() => {
    window.sectionLayoutReads = 0;
    const measure = Element.prototype.getBoundingClientRect;
    Element.prototype.getBoundingClientRect = function() {
      if (this.matches(".portfolio-content section[id]")) window.sectionLayoutReads += 1;
      return measure.call(this);
    };
  });
  await page.setViewportSize({ width: 390, height: 844 });
  await page.goto("/");
  await page.evaluate(async () => {
    await document.fonts.ready;
    document.getElementById("services").scrollIntoView({ behavior: "instant" });
    await new Promise((resolve) => requestAnimationFrame(() => requestAnimationFrame(resolve)));
  });
  expect(await page.evaluate(() => window.sectionLayoutReads)).toBe(0);
  await page.setViewportSize({ width: 1440, height: 900 });
  await page.evaluate(() => {
    location.hash = "services";
  });
  await expect(page.locator("#section-menu a[href$='#services']")).toHaveAttribute("aria-current", "location");
  expect(await page.evaluate(() => window.sectionLayoutReads)).toBeGreaterThan(0);
});

test(
  "pages render off-screen content without transitions from browser defaults",
  async ({ browser, baseURL }, testInfo) => {
    // A style pass forced before the stylesheet arrives leaves content-visibility content with
    // browser-default styles; when it renders, every transition runs at once from those defaults.
    // A fresh context per page keeps the stylesheet uncached, as on a first visit.
    // Every page layout: content-visibility on content that keeps hover transitions fails here.
    const paths = [
      "/articles/",
      "/",
      "/articles/cag-vs-rag-choosing-the-right-strategy-for-your-ai-application/",
      "/news/",
      "/agents",
      "/privacy",
      "/sites/",
      "/sites/llm-self-hosting/",
      "/sites/mcp-context-cost/",
    ];
    for (const path of paths) {
      const context = await browser.newContext({ ...testInfo.project.use, baseURL });
      failOnPageErrors(context);
      try {
        const page = await context.newPage();
        await page.addInitScript(() => {
          window.startedTransitions = [];
          document.addEventListener("transitionrun", (event) => {
            if (event.target.closest("main")) {
              window.startedTransitions.push(`${event.target.tagName}.${event.target.className} ${event.propertyName}`);
            }
          }, true);
        });
        await page.goto(path);
        // Count only what scrolling renders. Load-time transitions are a separate local timing
        // effect that production does not show.
        await page.evaluate(() => {
          window.startedTransitions = [];
        });
        await page.evaluate(async () => {
          for (let top = 0; top < document.documentElement.scrollHeight; top += window.innerHeight / 2) {
            window.scrollTo({ top, behavior: "instant" });
            await new Promise((resolve) => requestAnimationFrame(() => requestAnimationFrame(resolve)));
          }
        });
        expect(await page.evaluate(() => window.startedTransitions), path).toEqual([]);
        if (path === "/") {
          // The approved hover motion still animates.
          const card = page.locator("#about .card").first();
          await card.scrollIntoViewIfNeeded();
          await card.hover();
          await expect.poll(() => card.evaluate((element) => element.getAnimations().length)).toBeGreaterThan(0);
        }
      } finally {
        await context.close();
      }
    }
  },
);

test("late font downloads keep the article layout stable", async ({ page }) => {
  await page.addInitScript(() => {
    window.layoutShifts = [];
    new PerformanceObserver((list) => {
      for (const entry of list.getEntries()) {
        if (!entry.hadRecentInput) window.layoutShifts.push(entry.value);
      }
    }).observe({ type: "layout-shift", buffered: true });
  });
  await page.route("**/static/fonts/*.woff2?v=*", async (route) => {
    // A cold connection delivers fonts after the initial font-display window.
    await delay(600);
    await route.continue();
  });
  await page.goto("/articles/agentgateway-vs-litellm/");
  await page.evaluate(() => document.fonts.ready);
  const fontLoads = await page.evaluate(async () =>
    Promise.all(
      ["Google Sans Subset", "Google Sans Code Subset"].map(async (family) => {
        const faces = await document.fonts.load(`16px "${family}"`);
        return { family, statuses: faces.map((face) => face.status) };
      }),
    )
  );
  for (const { family, statuses } of fontLoads) {
    expect(statuses, `${family} font face was not loaded`).not.toHaveLength(0);
    expect(statuses, `${family} font face was not ready`).toEqual(statuses.map(() => "loaded"));
  }
  await page.evaluate(() => new Promise((resolve) => requestAnimationFrame(() => requestAnimationFrame(resolve))));
  const shift = await page.evaluate(() => window.layoutShifts.reduce((sum, value) => sum + value, 0));
  expect(shift).toBeLessThan(0.001);
});

test("keyboard skip link reaches main content", async ({ page }) => {
  await page.goto("/");
  await page.keyboard.press("Tab");
  await expect(page.getByRole("link", { name: "Skip to content" })).toBeFocused();
  await page.keyboard.press("Enter");
  await expect(page.locator("main")).toBeFocused();
});

test("selected article filters expose their state and retain readable contrast", async ({ page }) => {
  await page.emulateMedia({ reducedMotion: "reduce" });
  await page.goto("/articles/");
  const filters = page.getByRole("navigation", { name: "Filter articles by tag" });
  const destinations = await filters.locator("a").evaluateAll((links) => links.map((link) => link.href));
  for (const destination of destinations) {
    await page.goto(destination);
    const current = filters.locator("[aria-current=\"page\"]");
    await expect(current).toHaveCount(1);
    await current.hover();
    const contrast = await current.evaluate((element) => {
      const canvas = document.createElement("canvas");
      canvas.width = canvas.height = 1;
      const context = canvas.getContext("2d");
      const surface = getComputedStyle(element.closest("section")).backgroundColor;
      const luminance = (color) => {
        context.clearRect(0, 0, 1, 1);
        context.fillStyle = surface;
        context.fillRect(0, 0, 1, 1);
        context.fillStyle = color;
        context.fillRect(0, 0, 1, 1);
        return [...context.getImageData(0, 0, 1, 1).data].slice(0, 3).map((channel) => {
          const value = channel / 255;
          return value <= 0.04045 ? value / 12.92 : ((value + 0.055) / 1.055) ** 2.4;
        }).reduce((sum, value, index) => sum + value * [0.2126, 0.7152, 0.0722][index], 0);
      };
      const style = getComputedStyle(element);
      const foreground = luminance(style.color);
      const background = luminance(style.backgroundColor);
      return (Math.max(foreground, background) + 0.05) / (Math.min(foreground, background) + 0.05);
    });
    expect(contrast, destination).toBeGreaterThanOrEqual(4.5);
  }
});

test("site stays light with a dark system preference and an old saved theme", async ({ page }) => {
  await page.emulateMedia({ colorScheme: "dark" });
  await page.addInitScript(() => localStorage.setItem("theme", "dark"));
  for (const path of ["/", "/connect", "/articles/", calculator, contextCalculator]) {
    await page.goto(path);
    await expect(page.locator("html")).toHaveAttribute("data-theme", "light");
    await expect(page.locator("#theme-toggle")).toHaveCount(0);
    await expect(page.locator("meta[name=\"color-scheme\"]")).toHaveAttribute("content", "light");
    expect(await page.locator("html").evaluate((element) => getComputedStyle(element).colorScheme)).toBe("light");
  }
});

test("calculator updates preserve focus, open sections, and shareable values", async ({ page }) => {
  await page.goto(calculator + "?mode=advanced");
  await expect(page.locator("#concurrency")).toBeVisible();
  await page.locator("#requests").fill("234");
  await page.locator("#requests").press("Enter");
  await expect(page.locator("[data-update-status]")).toHaveText("Comparison updated.");
  await expect(page.locator("#requests")).toHaveValue("234");
  await expect(page.locator("#requests")).toBeFocused();
  await expect(page.locator("#concurrency")).toBeVisible();
  expect(new URL(page.url()).searchParams.get("requests")).toBe("234");
  await page.locator("#preset-document-pipeline").click();
  await expect(page.locator("#requests")).toHaveValue("1000");
  await expect(page.locator("#days")).toHaveValue("30");
  await page.locator("#cost-volume").focus();
  await page.locator("#cost-volume").press("End");
  const scenario = await page.locator("#apply-demand").getAttribute("href");
  await page.locator("#apply-demand").click();
  await expect(page).toHaveURL(new URL(scenario, page.url()).href);
  await expect(page.locator("#apply-demand")).toBeFocused();
});

test("calculator reports network failure and recovers on retry", async ({ page }) => {
  await page.goto(calculator + "?mode=advanced");
  await page.route("**/sites/llm-self-hosting/?*", (route) => route.abort("failed"));
  await page.locator("#update-comparison").click();
  await expect(page.getByRole("alert")).toContainText("Could not update");
  await expect(page.locator("[data-hosting-calculator]")).not.toHaveAttribute("aria-busy", "true");
  await page.unroute("**/sites/llm-self-hosting/?*");
  await page.locator("#update-comparison").click();
  await expect(page.locator("[data-update-status]")).toHaveText("Comparison updated.");
});

test("calculator actions still work from a non-canonical calculator path", async ({ page }) => {
  for (const path of ["/sites//llm-self-hosting/?mode=advanced", "/sites/llm%2Dself-hosting/?mode=advanced"]) {
    await page.goto(path);
    await page.locator("#requests").fill("234");
    await page.locator("#update-comparison").click();
    // The update falls back to normal navigation on the canonical calculator URL.
    await expect(page).toHaveURL(/\/sites\/llm-self-hosting\/\?.*requests=234/);
    await expect(page.locator("#requests")).toHaveValue("234");
    // Once canonical, progressive enhancement updates in place again.
    await page.locator("#requests").fill("345");
    await page.locator("#update-comparison").click();
    await expect(page.locator("[data-update-status]")).toHaveText("Comparison updated.");
    expect(new URL(page.url()).searchParams.get("requests")).toBe("345");
  }
});

test("calculator keeps edits made while an update is in flight", async ({ page }) => {
  await page.goto(calculator + "?mode=advanced");
  let release;
  const held = new Promise((resolve) => {
    release = resolve;
  });
  let settle;
  const settled = new Promise((resolve) => {
    settle = resolve;
  });
  await page.route("**/sites/llm-self-hosting/?*", async (route) => {
    expect(route.request().headers()["x-requested-with"]).toBe("fetch");
    await held;
    // The edit aborts this request, so the late continuation may be rejected.
    await route.continue().catch(() => {});
    settle();
  });
  await page.locator("#requests").fill("234");
  await page.locator("#requests").press("Enter");
  await expect(page.locator("[data-hosting-calculator]")).toHaveAttribute("aria-busy", "true");
  await page.locator("#days").fill("5");
  await expect(page.locator("[data-hosting-calculator]")).not.toHaveAttribute("aria-busy", "true");
  release();
  await settled;
  await expect(page.locator("#days")).toHaveValue("5");
  await expect(page.locator("#days")).toBeFocused();
  await expect(page.locator("#requests")).toHaveValue("234");
  await page.unroute("**/sites/llm-self-hosting/?*");
  await page.locator("#days").press("Enter");
  await expect(page.locator("[data-update-status]")).toHaveText("Comparison updated.");
  await expect(page.locator("#days")).toHaveValue("5");
  await expect(page.locator("#days")).toBeFocused();
  expect(new URL(page.url()).searchParams.get("days")).toBe("5");
  // The single status node lives outside the replaced calculator markup.
  await expect(page.locator("[data-update-status]")).toHaveCount(1);
  await expect(page.locator("[data-hosting-calculator] [data-update-status]")).toHaveCount(0);
});

test("calculator submits exact decimal scenarios without browser step errors", async ({ page }) => {
  await page.goto(`${calculator}?requests=1234567&throughput=123.4567&duty=50.55&overhead=12.5`);
  await expect(page.locator("#requests")).toHaveValue("1234567");
  await expect(page.locator("#throughput")).toHaveValue("123.4567");
  await expect(page.locator("#duty")).toHaveValue("50.55");
  expect(await page.locator("#calculator").evaluate((form) => form.checkValidity())).toBe(true);
  await page.locator("#preset-department").click();
  await expect(page.locator("[data-update-status]")).toHaveText("Comparison updated.");
  expect(new URL(page.url()).searchParams.get("throughput")).toBe("123.4567");
  expect(new URL(page.url()).searchParams.get("duty")).toBe("50.55");
});

test("cost slider stays synchronized after back navigation", async ({ page }) => {
  await page.goto(calculator + "?mode=advanced");
  await page.locator("#cost-volume").focus();
  await page.locator("#cost-volume").press("ArrowRight");
  await page.goto("/sites/");
  await page.goBack();
  const state = await page.locator("[data-cost-explorer]").evaluate((chart) => {
    const range = chart.querySelector("[data-cost-range]");
    const frame = chart.querySelectorAll("[data-cost-frame]")[Number(range.value)];
    return {
      expected: frame.dataset.summary,
      output: chart.querySelector("[data-cost-output]").textContent,
      cursor: chart.querySelector("[data-cost-cursor]").getAttribute("x1"),
      x: frame.dataset.x,
      href: chart.querySelector("[data-cost-apply]").getAttribute("href"),
      url: frame.dataset.url,
    };
  });
  expect(state.output).toBe(state.expected);
  expect(state.cursor).toBe(state.x);
  expect(state.href).toBe(state.url);
});

test("hash-only navigation preserves unsaved calculator edits without refetching", async ({ page }) => {
  await page.goto(calculator + "?mode=advanced");
  let fetches = 0;
  await page.route("**/sites/llm-self-hosting/?*", async (route) => {
    fetches += 1;
    await route.continue();
  });
  await page.locator("#requests").fill("777");
  await page.locator("a[href=\"#cost-explorer\"]").click();
  await expect(page).toHaveURL(/#cost-explorer$/);
  await expect(page.locator("#requests")).toHaveValue("777");
  await page.goBack();
  await expect(page).not.toHaveURL(/#cost-explorer$/);
  await expect(page.locator("#requests")).toHaveValue("777");
  expect(fetches).toBe(0);
});

test("in-place scenario links keep focus inside the updated section", async ({ page }) => {
  await page.goto(`${calculator}?model=gemma-4-26b-a4b`);
  const planLink = page.locator("#recommended-fleet a[data-scenario-link]").first();
  const planHref = await planLink.getAttribute("href");
  await planLink.focus();
  await planLink.press("Enter");
  await expect(page).toHaveURL(new URL(planHref, page.url()).href);
  await expect(page.locator("[data-update-status]")).toHaveText("Comparison updated.");
  await expect(page.locator("#recommended-fleet")).toBeFocused();
  await expect(page.locator("#recommended-fleet")).toBeInViewport();
  const inspectLink = page.locator("#hosting-accelerators a[data-scenario-link]").first();
  const inspectHref = await inspectLink.getAttribute("href");
  await inspectLink.focus();
  await inspectLink.press("Enter");
  await expect(page).toHaveURL(new URL(inspectHref, page.url()).href);
  await expect(page.locator("[data-update-status]")).toHaveText("Comparison updated.");
  await expect(page.locator("#hosting-accelerators")).toBeFocused();
  await expect(page.locator("#hosting-accelerators")).toBeInViewport();
  const precisionLink = page.locator("a[id^='precision-'][data-scenario-link]").first();
  const precisionId = await precisionLink.getAttribute("id");
  const precisionHref = await precisionLink.getAttribute("href");
  await precisionLink.focus();
  await precisionLink.press("Enter");
  await expect(page).toHaveURL(new URL(precisionHref, page.url()).href);
  await expect(page.locator("[data-update-status]")).toHaveText("Comparison updated.");
  await expect(page.locator(`#${precisionId}`)).toBeFocused();
  await expect(page.locator(`#${precisionId}`)).toBeInViewport();
  // Navigating back while focused on an ID-less link inside a surviving section anchors focus on that section.
  const idlessAccelLink = page.locator("#hosting-accelerators a[data-scenario-link]").first();
  await idlessAccelLink.focus();
  await page.goBack();
  await expect(page).toHaveURL(new URL(inspectHref, page.url()).href);
  await expect(page.locator("[data-update-status]")).toHaveText("Comparison updated.");
  await expect(page.locator("#hosting-accelerators")).toBeFocused();
  await expect(page.locator("#hosting-accelerators")).toBeInViewport();
  // Navigating back from a deep advanced-only control to simple mode scrolls focus onto the visible results heading.
  await page.locator(`#${precisionId}`).focus();
  await page.goBack();
  await expect(page).toHaveURL(new URL(planHref, page.url()).href);
  await expect(page.locator("[data-update-status]")).toHaveText("Comparison updated.");
  await expect(page.locator("#executive-result")).toBeFocused();
  await expect(page.locator("#executive-result")).toBeInViewport();
});

test("invalid optional inputs are visible when they receive focus", async ({ page }) => {
  await page.goto(calculator + "?mode=advanced");
  await page.locator("#measured-first").fill("4000");
  await page.locator("#update-comparison").click();
  await expect(page.locator("#measured-first")).toBeFocused();
  await expect(page.locator("#measured-first")).toBeInViewport();
});

test("calculator and article search work without JavaScript", async ({ browser, baseURL }) => {
  const context = await browser.newContext({ javaScriptEnabled: false, baseURL });
  const page = await context.newPage();
  await page.goto(calculator + "?mode=advanced");
  await page.locator("#node").selectOption("g4-standard-48");
  await page.locator("#quant").selectOption("fp16");
  await page.locator("#billing").selectOption("cud-1y");
  await page.locator("#requests").fill("345");
  await page.locator("#update-comparison").click();
  await expect(page.locator("#requests")).toHaveValue("345");
  await expect(page.locator("#node")).toHaveValue("g4-standard-48");
  await expect(page.locator("#billing")).toHaveValue("cud-1y");
  await expect(page.locator("#billing-help")).toContainText("$2,266.65/node/month");
  expect(new URL(page.url()).searchParams.get("requests")).toBe("345");
  await page.goto("/articles/?q=agents");
  await expect(page.locator("main")).toContainText("agents");
  await context.close();
});

test("simple calculator chooses compatible native hardware and preserves commitments", async ({ page }, testInfo) => {
  await page.goto(calculator);
  await expect(page.locator("#preset")).toHaveValue("small-team");
  await expect(page.locator("#quant, #node, #throughput")).toHaveCount(0);
  await expect(page.locator("#calculator select, #calculator input[type=number]")).toHaveCount(5);
  await expect(page.getByRole("link", { name: "Try a scenario", exact: true })).toHaveCount(0);
  await expect(page.getByRole("link", { name: "Compare costs", exact: true })).toHaveCount(0);
  await expect(page.locator("#platform, #hosting-reading"))
    .toHaveCount(0);
  await expect(page.locator("#model option[value=qwen4-35b-a3b]")).toHaveText(
    "Qwen4 35B A3B · 35B / 3B active",
  );
  await expect(page.locator("#model option[value=muse-glimmer-30b]")).toContainText("Muse Glimmer 30B");
  await expect(page.locator("#model option[value=amazon-ergo]")).toContainText("Amazon Ergo");
  await expect(page.locator("#model option[value=gemma-4-26b-a4b]")).toContainText("Gemma 4 26B A4B");
  await expect(page.locator("#model option[value=gemma-4-31b]")).toContainText("Gemma 4 31B");
  await expect(page.locator("#model option[value=kimi-k3-1-pro]")).toContainText("Kimi K3.1 Pro");
  await expect(page.locator("#preset option[value=small-team]")).toContainText("Team assistant");
  await expect(page.locator("#requests-help")).toContainText("= 5 calls/day for 200 employees");
  expect(await page.locator("#preset option").evaluateAll((options) => options.map((option) => option.value)))
    .toEqual([
      "small-team",
      "document-pipeline",
      "department",
      "service",
    ]);
  await expect(page.locator("#model option").first()).toHaveAttribute("value", "qwen3-5-4b");
  await expect(page.locator("#model option").last()).toHaveAttribute("value", "kimi-k3-1-pro");
  await expect(page.locator("#model option").first()).toHaveText("Qwen3.5 4B · 4B");
  await expect(page.locator("details")).toHaveCount(0);
  await expect(page.locator("#hosting-method ul")).toBeVisible();
  await expect(page.locator("#hosting-sources ul")).toBeVisible();
  await expect(page.locator("#recommended-fleet")).toBeVisible();
  await page.locator("#preset").selectOption("department");
  await expect(page.locator("#requests-help")).toContainText("= 5 calls/day for 2,000 employees");
  await page.locator("#window").selectOption("8");
  await page.locator("#model").selectOption("qwen4-35b-a3b");
  await page.locator("#billing").selectOption("cud-3y");
  await page.locator("#update-comparison").click();
  await expect(page.locator("[data-update-status]")).toHaveText("Comparison updated.");
  await expect(page.locator("#update-comparison")).toBeFocused();
  await expect(page.locator("#recommended-fleet")).toContainText("G4");
  await expect(page.locator("#recommended-fleet")).toContainText("FP8");
  await expect(page.locator("main")).toContainText("6 replicas");
  await expect(page.locator("#recommended-fleet")).toContainText("Always-on service");
  await expect(page.locator("#billing-help")).toContainText("even while idle");
  await expect(page.locator("main")).toContainText("Enterprise & agents");
  await expect(page.locator("main")).toContainText("= 5 calls/day for 2,000 employees");
  const apiComparison = page.getByRole("region", { name: "API monthly cost comparison" });
  await expect(apiComparison).toContainText("Claude Haiku 5.5");
  await expect(apiComparison).toContainText("Claude Fable 5.2");
  await expect(apiComparison).toContainText("Gemini 4 Carbon");
  await expect(page.locator("#hosting-break-even")).toContainText(/break-even/i);
  expect(await apiComparison.locator("tbody th a, h4 a").allTextContents())
    .toEqual([
      "Claude Haiku 5.5",
      "GPT-6 Luna",
      "Gemini 3.5 Flash-Lite",
      "Gemini 3.8 Flash",
      "Amazon Ergo 1.0",
      "GPT-6.1 Terra",
      "Gemini 4 Hydrogen",
      "Claude Sonnet 5.5",
      "GPT-6.2 Sol",
      "Gemini 4 Neon",
      "Gemini 4 Carbon",
      "Claude Opus 5.5",
      "Claude Fable 5.2",
      "GPT-6.2 Astra",
    ]);
  await expect(page.locator("main")).toContainText("not measured GPU utilization");
  await page.screenshot({ path: testInfo.outputPath("gke-simple.png"), fullPage: true });
  expect(await page.evaluate(() => document.documentElement.scrollWidth > innerWidth)).toBe(false);
  await page.locator("#advanced-mode").click();
  await expect(page.locator("#quant")).toHaveValue("fp8");
  await expect(page.locator("#node")).toHaveValue("g4-standard-48");
  await expect(page.locator("#requests")).toHaveValue("10000");
  await expect(page.locator("#window")).toHaveValue("8");
  await expect(page.locator("#replicas")).toHaveValue("6");
  await page.locator("#quant").selectOption("fp16");
  await page.locator("#node").selectOption("auto");
  await page.locator("#update-comparison").click();
  await expect(page.locator("#node")).toHaveValue("g4-standard-48");
  await expect(page.locator("#billing")).toHaveValue("cud-3y");
  await page.locator("#simple-mode").click();
  await expect(page.locator("#quant")).toHaveCount(0);
  await expect(page.locator("#recommended-fleet")).toContainText("FP8");
  await expect(page.locator("#preset")).toHaveValue("department");
  await expect(page.locator("#window")).toHaveValue("8");
  await page.goto(calculator + "?preset=service&model=kimi-k3-1-pro&window=1");
  await expect(page.locator("main")).toContainText("129 replicas");
  await expect(page.locator("main")).toContainText("Confirm this multi-host configuration with a pilot");
  for (const width of [320, 768, 1024]) {
    await page.setViewportSize({ width, height: 844 });
    await page.evaluate(() => new Promise((resolve) => requestAnimationFrame(resolve)));
    expect(await page.evaluate(() => document.documentElement.scrollWidth > innerWidth)).toBe(false);
  }
});

test("simple calculator works without JavaScript", async ({ browser, baseURL }) => {
  const context = await browser.newContext({ javaScriptEnabled: false, baseURL });
  try {
    const page = await context.newPage();
    await page.goto(calculator);
    await page.locator("#preset").selectOption("document-pipeline");
    await page.locator("#window").selectOption("1");
    await page.locator("#model").selectOption("qwen4-35b-a3b");
    await page.locator("#billing").selectOption("cud-1y");
    await page.locator("#update-comparison").click();
    await expect(page.locator("#preset")).toHaveValue("document-pipeline");
    await expect(page.locator("#window")).toHaveValue("1");
    await expect(page.locator("main")).toContainText("Start with an API on cost grounds");
    await expect(page.locator("main")).toContainText("3 replicas");
    await expect(page.locator("#recommended-fleet")).toContainText("G4");
    expect(new URL(page.url()).searchParams.get("mode")).toBe("simple");
    await page.locator("#advanced-mode").click();
    await expect(page.locator("#quant")).toHaveValue("fp8");
    await expect(page.locator("#requests")).toHaveValue("1000");
    await expect(page.locator("#window")).toHaveValue("1");
    await expect(page.locator("#replicas")).toHaveValue("3");
  } finally {
    await context.close();
  }
});

test(
  "simple volume overrides and workload defaults survive sharing with or without JavaScript",
  async ({ browser, baseURL }, testInfo) => {
    for (const javaScriptEnabled of [true, false]) {
      const context = await browser.newContext({ ...testInfo.project.use, javaScriptEnabled, baseURL });
      failOnPageErrors(context);
      try {
        const page = await context.newPage();
        await page.goto(calculator);
        await page.locator("#preset").selectOption("department");
        await page.locator("#requests").fill("2000");
        await page.locator("#update-comparison").click();
        await expect(page.locator("#requests")).toHaveValue("2000");
        await expect(page.locator("main")).toContainText("44,000 calls/month");
        await expect(page).toHaveURL(/[?&]requests=2000\b/);
        await page.reload();
        await expect(page.locator("#requests")).toHaveValue("2000");
        await page.locator("#requests").fill("");
        await page.locator("#preset").selectOption("document-pipeline");
        if (javaScriptEnabled) {
          // The default-plan label follows the workload before the server responds.
          await expect(page.locator("#billing option[value=auto]")).toHaveText(
            "Workload default · Flex-start or on-demand",
          );
        }
        await page.locator("#window").selectOption("auto");
        await page.locator("#update-comparison").click();
        await expect(page.locator("main")).toContainText("30,000 calls/month");
        await expect(page.locator("#recommended-fleet")).toContainText("240 h/month");
        // A batch job defaults to queued Flex-start nodes and batch API rates.
        await expect(page.locator("#billing")).toHaveValue("auto");
        await expect(page.locator("#recommended-fleet")).toContainText("Flex-start queues each start");
        await expect(page.locator("main")).toContainText("Batch rates, half the standard price");
        await page.locator("#reset-scenario").click();
        await expect(page.locator("#preset")).toHaveValue("small-team");
        await expect(page.locator("#requests")).toHaveValue("");
      } finally {
        await context.close();
      }
    }
  },
);

test("switching away from a Flex-start batch preset resets billing without validation warnings", async ({ page }) => {
  await page.goto(calculator + "?mode=simple&preset=document-pipeline&billing=flex");
  await expect(page.locator("#billing")).toHaveValue("flex");
  await expect(page.locator("#billing option[value=\"flex\"]")).toHaveCount(1);

  await page.locator("#preset").selectOption("small-team");
  await expect(page.locator("#billing")).toHaveValue("auto");
  await expect(page.locator("#billing option[value=\"flex\"]")).toHaveCount(0);

  await page.locator("#update-comparison").click();
  await expect(page.locator("#preset")).toHaveValue("small-team");
  await expect(page.locator("#billing")).toHaveValue("auto");
  await expect(page.locator("main")).not.toContainText("was not recognized");

  await page.locator("#preset").selectOption("document-pipeline");
  await expect(page.locator("#billing option[value=\"flex\"]")).toHaveCount(1);
});

test("Fmind palette reaches page surfaces, controls, charts, and code", async ({ page, request }) => {
  await page.goto("/");
  await expect(page.locator("body")).toHaveCSS("background-color", "rgb(255, 255, 255)");
  await expect(page.locator("body")).toHaveCSS("color", "rgb(32, 33, 36)");
  await expect(page.locator("h1")).toHaveCSS("color", "rgb(23, 78, 166)");
  await expect(page.locator("footer")).toHaveCSS("background-color", "rgb(241, 243, 244)");
  const button = page.getByRole("link", { name: "Book Mentoring", exact: true }).first();
  await expect(button).toHaveCSS("background-color", "rgb(23, 78, 166)");
  await expect(button).toHaveCSS("color", "rgb(255, 255, 255)");
  await button.focus();
  await expect(button).toBeFocused();
  await expect(button).toHaveCSS("outline-color", "rgb(23, 78, 166)");
  expect(await page.locator("h1").evaluate((element) => getComputedStyle(element, "::selection").backgroundColor))
    .toBe("rgb(210, 227, 252)");
  await expect(page.locator("meta[name=\"theme-color\"]")).toHaveAttribute("content", "#174ea6");

  await page.goto(calculator + "?mode=advanced");
  for (
    const [selector, color] of [
      [".stroke-primary", "rgb(23, 78, 166)"],
      [".stroke-info", "rgb(0, 99, 109)"],
      [".stroke-warning", "rgb(147, 73, 0)"],
      [".stroke-secondary", "rgb(104, 29, 168)"],
    ]
  ) {
    await expect(page.locator(selector).first()).toHaveCSS("stroke", color);
  }

  await expect(page.locator("input.input").first()).toHaveCSS("border-color", "rgb(89, 93, 98)");
  await expect(page.locator("select.select").first()).toHaveCSS("border-color", "rgb(89, 93, 98)");

  const profile = await (await request.get("/api/profile")).json();
  let foundCode = false;
  for (const article of profile.articles) {
    await page.goto(new URL(article.url).pathname);
    if (!(await page.locator(".chroma .k").count())) continue;
    foundCode = true;
    await expect(page.locator(".chroma").first()).toHaveCSS("background-color", "rgb(241, 243, 244)");
    await expect(page.locator(".chroma").first()).toHaveCSS("color", "rgb(32, 33, 36)");
    await expect(page.locator(".chroma .k").first()).toHaveCSS("color", "rgb(23, 78, 166)");
    await expect(page.locator(".chroma .k").first()).toHaveCSS("font-weight", "700");
    expect(
      await page.locator(".chroma .k").first().evaluate((element) =>
        getComputedStyle(element, "::selection").backgroundColor
      ),
    )
      .toBe("rgb(210, 227, 252)");
    break;
  }
  expect(foundCode).toBe(true);
});

test("footer stays compact with ordered discovery links", async ({ page }) => {
  await page.goto("/");
  const footer = page.locator("body > footer");
  const links = footer.getByRole("navigation", { name: "Footer navigation" }).getByRole("link");
  await expect(links).toHaveText([
    "RSS",
    "MCP",
    "Scan",
    "Connect",
    "JSON Profile",
    "For AI Agents",
    "Privacy",
    "Theme",
    "CLI",
  ]);
  expect(await links.evaluateAll((items) => items.map((item) => item.getAttribute("href"))))
    .toEqual([
      "/articles/feed.xml",
      "/.well-known/mcp/server-card.json",
      "/scan",
      "/connect",
      "/api/profile",
      "/agents",
      "/privacy",
      "https://github.com/fmind/theme",
      "https://github.com/fmind/cli",
    ]);
  const scan = footer.getByRole("link", { name: "Scan", exact: true });
  await expect(scan).toHaveAttribute("href", "/scan");
  const padding = await footer.evaluate((element) => parseFloat(getComputedStyle(element).paddingTop));
  expect(padding).toBeLessThanOrEqual(24);
  await expect(links.first()).toHaveCSS("font-size", "14px");
  await expect(footer.locator("p").last()).toHaveCSS("font-size", "14px");
  const navigation = await footer.locator("nav").boundingBox();
  const bounds = await footer.boundingBox();
  expect(Math.abs(navigation.x + navigation.width / 2 - bounds.x - bounds.width / 2)).toBeLessThan(1);
});

test("narrow screens reflow and keep navigation reachable", async ({ page }, testInfo) => {
  await page.setViewportSize({ width: 320, height: 740 });
  for (const path of ["/", "/articles/", "/news/", "/sites/", "/sites/llm-self-hosting/"]) {
    await page.goto(path);
    expect(await page.evaluate(() => document.documentElement.scrollWidth <= innerWidth)).toBe(true);
    const navigation = page.getByRole("navigation", { name: "Primary navigation" });
    for (const name of ["Portfolio", "Articles", "News", "Sites"]) {
      await expect(navigation.getByRole("link", { name, exact: true })).toBeInViewport();
    }
    const headerLinks = navigation.locator("a").filter({ visible: true });
    const boxes = await headerLinks.evaluateAll((links) =>
      links.map((link) => {
        const { x, y, width, height } = link.getBoundingClientRect();
        return { x, right: x + width, center: y + height / 2 };
      })
    );
    expect(boxes).toHaveLength(9); // brand, four sections, four social profiles
    for (const box of boxes) {
      expect(box.x).toBeGreaterThanOrEqual(12);
      expect(box.right).toBeLessThanOrEqual(308);
      expect(box.center).toBe(boxes[0].center);
    }
    for (let index = 1; index < boxes.length; index++) {
      expect(boxes[index].x).toBeGreaterThanOrEqual(boxes[index - 1].right);
    }
    if (path === "/") {
      await expect(page.locator("#section-toolbar")).toBeHidden();
    } else {
      await expect(page.getByRole("navigation", { name: "Portfolio sections" })).toHaveCount(0);
    }
    // Visit deferred homepage sections as a reader would before reaching the footer.
    if (path === "/") {
      for (const section of await page.locator("main section").all()) await section.scrollIntoViewIfNeeded();
    }
    const footerNavigation = page.getByRole("navigation", { name: "Footer navigation" });
    await footerNavigation.scrollIntoViewIfNeeded();
    await expect(footerNavigation).toBeInViewport();
  }
  await page.goto("/");
  await page.screenshot({ path: testInfo.outputPath("home-320.png") });
  for (
    const [width, wordmarkVisible] of [
      [390, false],
      [430, false],
      [480, false],
      [540, true],
      [640, false],
      [820, true],
      [840, true],
      [1024, true],
    ]
  ) {
    await page.setViewportSize({ width, height: 740 });
    const primary = page.getByRole("navigation", { name: "Primary navigation" });
    const brand = page.getByRole("link", { name: "Fmind.dev home", exact: true });
    await expect(brand.locator("span")).toBeVisible({ visible: wordmarkVisible });
    const brandBounds = await brand.boundingBox();
    const first = await primary.getByRole("link", { name: "Portfolio", exact: true }).boundingBox();
    const last = await primary.getByRole("link", { name: "Sites", exact: true }).boundingBox();
    const socials = await primary.getByRole("group", { name: "Social profiles" }).boundingBox();
    const linksWidth = last.x + last.width - first.x;
    expect(first.x).toBeGreaterThan(brandBounds.x + brandBounds.width);
    expect(last.x + last.width).toBeLessThan(socials.x);
    if (width < 540) {
      // On phones without the wordmark, nav links sit balanced between the logo and socials.
      const leftGap = first.x - (brandBounds.x + brandBounds.width);
      const rightGap = socials.x - (last.x + last.width);
      expect(Math.abs(leftGap - rightGap)).toBeLessThanOrEqual(2);
    } else {
      const centered = Math.abs(first.x + linksWidth / 2 - width / 2) < 0.5;
      if (width === 540 || width >= 840) {
        expect(first.x + linksWidth / 2).toBeCloseTo(width / 2, 0);
      } else if (!centered) {
        // When the social group prevents exact centering, use the nearest free position.
        expect(socials.x - last.x - last.width).toBeLessThanOrEqual(8);
      }
    }
    expect(await page.evaluate(() => document.documentElement.scrollWidth)).toBe(width);
  }
});

test("section toolbar stays below the header and clears content", async ({ page }) => {
  await page.emulateMedia({ reducedMotion: "reduce" });
  for (const width of [1024, 1280, 1440, 1599]) {
    await page.setViewportSize({ width, height: 740 });
    await page.goto("/");
    const toolbar = page.locator("#section-toolbar");
    const summary = page.locator("#section-menu summary");
    const header = await page.locator("header").boundingBox();
    const bounds = await toolbar.boundingBox();
    expect(bounds.y).toBe(header.y + header.height);
    expect((await page.locator("main").boundingBox()).y).toBeGreaterThanOrEqual(bounds.y + bounds.height);
    await expect(page.locator("header #section-menu")).toHaveCount(0);
    expect((await summary.boundingBox()).height).toBeGreaterThanOrEqual(44);
    await summary.focus();
    await page.keyboard.press("Enter");
    await page.locator("#section-menu").getByRole("link", { name: "Services", exact: true }).click();
    await expect(page.locator("#services")).toBeFocused();
    await expect.poll(async () => (await page.locator("#services").boundingBox()).y)
      .toBeGreaterThanOrEqual(bounds.y + bounds.height);
    expect((await toolbar.boundingBox()).y).toBe(bounds.y);
    await summary.click();
    await page.locator("#services h2").click();
    await expect(page.locator("#section-menu")).not.toHaveAttribute("open");
  }
  await page.locator("#section-menu summary").click();
  await page.setViewportSize({ width: 1600, height: 900 });
  await expect(page.locator("#section-toolbar")).toBeHidden();
  await expect(page.locator("#section-menu")).not.toHaveAttribute("open");
  await page.setViewportSize({ width: 390, height: 844 });
  await expect(page.locator("#section-toolbar")).toBeHidden();
  await expect(page.locator("#section-menu nav")).toBeHidden();
});

test("section links, privacy, and browser-only presentation", async ({ page }) => {
  await page.goto("/");
  await expect(page.locator("link[rel=\"manifest\"]")).toHaveCount(0);
  await expect(page.locator("#services").getByRole("link", { name: "Send Email", exact: true })).toHaveAttribute(
    "href",
    "mailto:contact@fmind.dev",
  );
  await expect(page.locator("#services").getByRole("link", { name: "Book Mentoring", exact: true })).toHaveAttribute(
    "href",
    /^https:\/\/calendar\.google\.com\//,
  );
  const credentials = page.locator("[data-hero-headline] > span").nth(1);
  await expect(credentials.locator("span").first()).toHaveText("PhD • VC Expert Advisor");
  await page.locator("footer").getByRole("link", { name: "Privacy", exact: true }).click();
  await expect(page.getByRole("heading", { name: "Privacy", exact: true })).toBeVisible();
  await expect(page.getByRole("heading", { name: "Operational logs", exact: true })).toHaveCount(0);
  // Only the consent controller runs, and it loads nothing off-origin outside www.fmind.dev.
  await expect(page.locator("script:not([type=\"application/ld+json\"])")).toHaveCount(1);
  await expect(page.locator("script[src]")).toHaveCount(0);
  await expect(page.locator("#consent")).toBeHidden();
  await page.goto("/articles/cag-vs-rag-choosing-the-right-strategy-for-your-ai-application/");
  const anchor = page.locator(".heading-anchor").first();
  const fragment = await anchor.getAttribute("href");
  await anchor.click();
  await expect(page).toHaveURL(new RegExp(fragment + "$"));
  await page.reload();
  await expect(page.locator(fragment)).toBeInViewport();
});

test("section navigation follows clicks, scrolling, and direct links", async ({ page }, testInfo) => {
  if (page.viewportSize().width < 1024) await page.setViewportSize({ width: 1024, height: 900 });
  await page.goto("/");
  const mobile = page.viewportSize().width < 1600;
  const navigation = page.getByRole("navigation", { name: "Portfolio sections" });
  if (!mobile) {
    const hero = page.locator("main .hero");
    const initial = await hero.boundingBox();
    expect(initial.x).toBe(0);
    expect(initial.width).toBe(page.viewportSize().width);
    await expect(navigation).toHaveCSS("width", "192px");
    await expect(navigation.getByRole("link", { name: "About", exact: true }).locator("span").last()).toHaveCSS(
      "opacity",
      "1",
    );
    await navigation.getByRole("link", { name: "About", exact: true }).focus();
    expect(await hero.boundingBox()).toEqual(initial);
    await page.getByRole("link", { name: "Fmind.dev home", exact: true }).focus();
    await expect(navigation).toHaveCSS("width", "192px");
  }
  if (mobile) await page.locator("#section-menu summary").click();
  await navigation.getByRole("link", { name: "Services", exact: true }).click();
  await expect(page).toHaveURL(/#services$/);
  if (mobile) {
    await expect(page.locator("#section-menu")).not.toHaveAttribute("open");
    await expect(page.locator("#services")).toBeFocused();
  }
  const links = page.locator("[data-section-link][href=\"/#services\"]");
  await expect(links.first()).toHaveAttribute("aria-current", "location");
  const header = await page.locator("header").boundingBox();
  const services = await page.locator("#services").boundingBox();
  expect(services.y).toBeGreaterThanOrEqual(header.y + header.height);
  if (!mobile) {
    const bounds = await navigation.boundingBox();
    expect(bounds.x).toBeGreaterThanOrEqual(0);
    expect(bounds.width).toBeLessThanOrEqual(192);
    expect(services.x).toBe(0);
    expect(services.width).toBe(page.viewportSize().width);
    await expect(navigation).toBeInViewport();
  }
  await page.locator("#work-experience").evaluate((section) => section.scrollIntoView());
  await expect(page.locator("[data-section-link][href=\"/#work-experience\"]").first()).toHaveAttribute(
    "aria-current",
    "location",
  );
  await page.screenshot({ path: testInfo.outputPath("section-navigation.png") });
  await page.goto("/#projects");
  await expect.poll(async () => {
    const target = await page.locator("#projects").boundingBox();
    const top = await page.locator("header").boundingBox();
    const toolbar = await page.locator("#section-toolbar").boundingBox();
    return target.y - Math.max(top.y + top.height, toolbar ? toolbar.y + toolbar.height : 0);
  }).toBeGreaterThanOrEqual(0);
  await expect.poll(async () => {
    const target = await page.locator("#projects").boundingBox();
    const top = await page.locator("header").boundingBox();
    const toolbar = await page.locator("#section-toolbar").boundingBox();
    return target.y - Math.max(top.y + top.height, toolbar ? toolbar.y + toolbar.height : 0);
  }).toBeLessThanOrEqual(24);
  await expect(page.locator("[data-section-link][href=\"/#projects\"]").first()).toHaveAttribute(
    "aria-current",
    "location",
  );
  await page.evaluate(() => window.scrollTo(0, 0));
  await expect(page.locator("[data-section-link][aria-current]")).toHaveCount(0);
  const primary = page.getByRole("navigation", { name: "Primary navigation" });
  await primary.getByRole("link", { name: "Articles", exact: true }).click();
  await expect(primary.getByRole("link", { name: "Articles", exact: true })).toHaveAttribute("aria-current", "page");
  await expect(page.locator("[data-section-link]")).toHaveCount(0);
  await primary.getByRole("link", { name: "Sites", exact: true }).click();
  await expect(primary.getByRole("link", { name: "Sites", exact: true })).toHaveAttribute("aria-current", "page");
});

test("section navigation never covers portfolio text", async ({ page }) => {
  await page.emulateMedia({ reducedMotion: "reduce" });
  for (const width of [1024, 1280, 1440, 1600, 1920]) {
    await page.setViewportSize({ width, height: 900 });
    await page.goto("/#about");
    const rail = page.locator("aside");
    if (width < 1600) {
      await expect(rail).toBeHidden();
      await expect(page.locator("#section-menu summary")).toBeVisible();
    } else {
      await expect(rail).toBeVisible();
      const railBounds = await rail.boundingBox();
      for (const section of ["#about", "#work-experience", "#certifications", "#projects"]) {
        for (const element of await page.locator(`${section} p, ${section} h3, ${section} h4`).all()) {
          // Measure actual text, not a full-width box with centered content.
          const textRects = await element.evaluate((element) => {
            const range = document.createRange();
            range.selectNodeContents(element);
            return [...range.getClientRects()].filter((rect) => rect.width > 0).map((rect) => rect.x);
          });
          for (const x of textRects) {
            expect(x, `${width}px ${section}`).toBeGreaterThan(railBounds.x + railBounds.width);
          }
        }
      }
    }
  }
});

test("homepage availability is visible beside the primary actions", async ({ page }) => {
  await page.goto("/");
  await expect(page.locator(".hero").getByText("Based in Luxembourg", { exact: true })).toBeVisible();
  const availability = page.locator("[data-availability]");
  await expect(availability).toContainText("Not available for new missions");
  await expect(availability).toContainText("Paid session");
  const lines = availability.locator("span");
  await expect(lines).toHaveCount(2);
  const consulting = await lines.first().boundingBox();
  const mentoring = await lines.last().boundingBox();
  expect(mentoring.y).toBeGreaterThanOrEqual(consulting.y + consulting.height);
  const actions = page.locator(".hero").getByRole("link", { name: "Book Mentoring", exact: true });
  await actions.scrollIntoViewIfNeeded();
  await expect(availability).toBeInViewport();
});

test("agent guide connects visitors to the calculator and verified skill", async ({ page, request }) => {
  await page.goto("/");
  await page.getByRole("link", { name: "For AI Agents", exact: true }).click();
  await expect(page).toHaveURL(/\/agents$/);
  await expect(page.getByRole("heading", { name: "For AI agents", exact: true })).toBeVisible();
  const index = await (await request.get("/.well-known/agent-skills/index.json")).json();
  const skill = await request.get(new URL(index.skills[0].url).pathname);
  expect(skill.status()).toBe(200);
  const { createHash } = require("node:crypto");
  expect(index.skills[0].digest).toBe("sha256:" + createHash("sha256").update(await skill.body()).digest("hex"));
  await page.getByRole("link", { name: "calculator's URL parameters" }).click();
  await expect(page).toHaveURL(/\/sites\/llm-self-hosting\/$/);
});

test("article readers can identify the author and reach his services", async ({ page }) => {
  await page.goto("/articles/the-affordable-ai-agents/");
  const author = page.locator("article > header").getByRole("link", { name: "Médéric Hurier (Fmind)", exact: true });
  await expect(author).toBeVisible();
  await expect(author).toHaveAttribute("rel", "author");
  await author.click();
  await expect(page).toHaveURL(/\/$/);
  await expect(page.locator(".hero").getByRole("link", { name: "Send Email", exact: true })).toBeVisible();
});

test("mobile reading keeps all section navigation out of the content", async ({ page }) => {
  await page.emulateMedia({ reducedMotion: "reduce" });
  for (const width of [320, 390, 480, 768, 1023]) {
    await page.setViewportSize({ width, height: 740 });
    await page.goto("/");
    await expect(page.locator("#section-toolbar")).toBeHidden();
    await expect(page.locator("aside")).toBeHidden();
    const header = await page.locator("body > header").boundingBox();
    expect((await page.locator("main").boundingBox()).y).toBe(header.y + header.height);
    await page.getByRole("link", { name: "Scroll to About section" }).click();
    await expect(page).toHaveURL(/#about$/);
    await expect.poll(async () => (await page.locator("#about").boundingBox()).y)
      .toBeGreaterThanOrEqual(header.y + header.height);
    await expect(page.locator("#section-toolbar")).toBeHidden();
  }
});

test("article heading links copy the full section URL", async ({ page, context }) => {
  await context.grantPermissions(["clipboard-read", "clipboard-write"]);
  await page.goto("/articles/cag-vs-rag-choosing-the-right-strategy-for-your-ai-application/");
  const link = page.locator(".heading-anchor").first();
  await expect(link).toHaveText("");
  await expect(link.locator("svg")).toBeVisible();
  const heading = link.locator("..");
  expect(await heading.textContent()).not.toContain("🔗");
  await expect(link).toHaveAccessibleName(/^Copy link to section:/);
  const destination = await link.evaluate((element) => element.href);
  await link.focus();
  await page.keyboard.press("Enter");
  await expect(page.getByRole("status")).toHaveText("Link copied");
  expect(await page.evaluate(() => navigator.clipboard.readText())).toBe(destination);
  await expect(page).toHaveURL(destination);
});

test("article headings are named by their text, not by their section links", async ({ page }) => {
  await page.goto("/articles/cag-vs-rag-choosing-the-right-strategy-for-your-ai-application/");
  const links = page.locator(".article-page .prose .heading-anchor");
  const count = await links.count();
  expect(count).toBeGreaterThan(1);
  for (let index = 0; index < count; index += 1) {
    const link = links.nth(index);
    const label = (await link.getAttribute("aria-label")).replace(/^Copy link to section: /, "");
    // The link stays inside its heading, which takes its name from the text span alone.
    const heading = link.locator("..");
    expect(await heading.evaluate((element) => /^H[2-6]$/.test(element.tagName))).toBe(true);
    await expect(heading).toHaveAccessibleName(label);
    await expect(page.getByRole("heading", { name: label, exact: true })).toHaveCount(1);
  }
});

test("article anchors remain useful when clipboard access is denied", async ({ page }) => {
  await page.addInitScript(() =>
    Object.defineProperty(navigator, "clipboard", {
      value: { writeText: () => Promise.reject(new DOMException("Denied", "NotAllowedError")) },
    })
  );
  await page.goto("/articles/cag-vs-rag-choosing-the-right-strategy-for-your-ai-application/");
  const link = page.locator(".heading-anchor").first();
  const destination = await link.evaluate((element) => element.href);
  await link.click();
  await expect(page).toHaveURL(destination);
  await expect(page.getByRole("status")).toContainText("Could not copy.");
});

test("article permalinks work without JavaScript", async ({ browser }, testInfo) => {
  const context = await browser.newContext({ ...testInfo.project.use, javaScriptEnabled: false });
  try {
    const page = await context.newPage();
    await page.goto("/articles/cag-vs-rag-choosing-the-right-strategy-for-your-ai-application/");
    const link = page.locator(".heading-anchor").first();
    await expect(link).toHaveAccessibleName(/^Link to section:/);
    const destination = await link.evaluate((element) => element.href);
    await link.click();
    await expect(page).toHaveURL(destination);
    await expect(page.locator(await link.getAttribute("href"))).toBeInViewport();
  } finally {
    await context.close();
  }
});

test("article section navigation stays clear of content and tracks H2 sections", async ({ page }, testInfo) => {
  await page.emulateMedia({ reducedMotion: "reduce" });
  await page.setViewportSize({ width: 1920, height: 900 });
  await page.goto("/articles/agent-evolutions-stop-guessing-the-design-evolve-it/");
  const navigation = page.getByRole("navigation", { name: "On this page", exact: true });
  const headings = page.locator(".article-page .prose h2[id]");
  const expected = await headings.evaluateAll((items) =>
    items.map((item) => ({
      href: "#" + item.id,
      label: item.textContent.replace(/\s+/g, " ").trim(),
    }))
  );
  await expect(navigation).toBeVisible();
  expect(
    await navigation.locator("a").evaluateAll((items) =>
      items.map((item) => ({
        href: item.getAttribute("href"),
        label: item.textContent.replace(/\s+/g, " ").trim(),
      }))
    ),
  ).toEqual(expected);
  await expect(navigation.locator("[aria-current]")).toHaveCount(0);
  const target = navigation.locator("a").nth(2);
  await target.focus();
  await target.press("Enter");
  await expect(page).toHaveURL(new RegExp(expected[2].href + "$"));
  await expect(target).toHaveAttribute("aria-current", "location");
  expect((await headings.nth(2).boundingBox()).y).toBeGreaterThanOrEqual(80);
  await headings.nth(4).evaluate((heading) => heading.scrollIntoView());
  await expect(navigation.locator("a").nth(4)).toHaveAttribute("aria-current", "location");
  await page.goto("/articles/");
  await page.goto("/articles/agent-evolutions-stop-guessing-the-design-evolve-it/" + expected[2].href);
  await expect(target).toHaveAttribute("aria-current", "location");
  for (const width of [1920, 2048, 2560]) {
    await page.setViewportSize({ width, height: 900 });
    const rail = await navigation.boundingBox();
    expect(rail.width).toBe(256);
    for (const link of await navigation.locator("a").all()) {
      const label = link.locator("span").last();
      const size = await label.evaluate((element) => ({
        width: element.getBoundingClientRect().width,
        height: element.getBoundingClientRect().height,
        lineHeight: parseFloat(getComputedStyle(element).lineHeight),
      }));
      expect(size.width).toBeGreaterThanOrEqual(200);
      expect(size.height).toBeLessThanOrEqual(size.lineHeight * 2 + 1);
      await expect(link).toHaveAttribute("title", (await label.textContent()).trim());
    }
    const contentLeft = await page.locator(".article-page .prose, .article-page figure, .article-page video")
      .evaluateAll((items) => Math.min(...items.map((item) => item.getBoundingClientRect().left)));
    expect(rail.x + rail.width + 16).toBeLessThanOrEqual(contentLeft);
    expect(await navigation.evaluate((element) => element.scrollWidth <= element.clientWidth)).toBe(true);
  }
  await page.setViewportSize({ width: 1920, height: 500 });
  // Dynamic viewport units can settle after the resize command completes.
  await expect.poll(() => navigation.evaluate((element) => element.scrollHeight > element.clientHeight)).toBe(true);
  await navigation.locator("a").last().focus();
  await expect(navigation.locator("a").last()).toBeInViewport();
  await page.setViewportSize({ width: 1920, height: 900 });
  await page.screenshot({ path: testInfo.outputPath("article-sections.png") });
  for (const width of [1919, 1600, 1440, 1280, 768, 390, 320]) {
    await page.setViewportSize({ width, height: 900 });
    await expect(navigation).toBeHidden();
    await expect.poll(() => page.evaluate(() => document.documentElement.scrollWidth <= innerWidth)).toBe(true);
  }
});

test("article section links work without JavaScript", async ({ browser }) => {
  const context = await browser.newContext({ javaScriptEnabled: false, viewport: { width: 1920, height: 900 } });
  try {
    const page = await context.newPage();
    await page.goto("/articles/agentgateway-vs-litellm/");
    const link = page.getByRole("navigation", { name: "On this page", exact: true }).getByRole("link").nth(2);
    const href = await link.getAttribute("href");
    await link.click();
    await expect(page).toHaveURL(new RegExp(href + "$"));
    expect((await page.locator(href).boundingBox()).y).toBeGreaterThanOrEqual(80);
  } finally {
    await context.close();
  }
});

test("MCP context calculator toggles servers with the keyboard", async ({ page }) => {
  await page.goto(contextCalculator);
  await expect(page.locator("#context-results")).toHaveText("17,536 tokens of tool definitions on every request");
  // Tab from the breadcrumb immediately preceding the form into the server checkboxes.
  await page.getByLabel("Breadcrumb").getByRole("link").focus();
  await page.keyboard.press("Tab");
  await expect(page.locator("#server-github")).toBeFocused();
  await page.keyboard.press("Space");
  await expect(page.locator("#server-github")).not.toBeChecked();
  await page.keyboard.press("Tab");
  await expect(page.locator("#server-filesystem")).toBeFocused();
  for (
    let i = 0;
    i < 10 && !(await page.locator("#update-context").evaluate((el) => el === document.activeElement));
    i++
  ) {
    await page.keyboard.press("Tab");
  }
  await expect(page.locator("#update-context")).toBeFocused();
  await page.keyboard.press("Enter");
  await expect(page.locator("[data-update-status]")).toHaveText("Comparison updated.");
  await expect(page.locator("#update-context")).toBeFocused();
  await expect(page).toHaveURL(/server=filesystem/);
  expect(new URL(page.url()).searchParams.getAll("server")).toEqual(["filesystem", "memory", "playwright"]);
  await expect(page.locator("#server-github")).not.toBeChecked();
  await expect(page.locator("#context-results")).toHaveText("6,379 tokens of tool definitions on every request");
  await expect(page.getByRole("alert")).toHaveCount(0);
  await expect(page.locator("details")).toHaveCount(0);
  const models = page.getByRole("region", { name: /Cost by model/ });
  expect(await models.locator("tbody th a").allTextContents())
    .toEqual([
      "Claude Haiku 5.5",
      "GPT-6 Luna",
      "Gemini 3.5 Flash-Lite",
      "Gemini 3.8 Flash",
      "Amazon Ergo 1.0",
      "GPT-6.1 Terra",
      "Gemini 4 Hydrogen",
      "Claude Sonnet 5.5",
      "GPT-6.2 Sol",
      "Gemini 4 Neon",
      "Gemini 4 Carbon",
      "Claude Opus 5.5",
      "Claude Fable 5.2",
      "GPT-6.2 Astra",
    ]);
  await page.locator("#reset-context").click();
  await expect(page.locator("#server-github")).toBeChecked();
  await expect(page.locator("#context-results")).toHaveText("17,536 tokens of tool definitions on every request");
  // Browser Back after Reset restores the previous pushed calculator state.
  await page.goBack();
  await expect(page).toHaveURL(/server=filesystem/);
  await expect(page.locator("#server-github")).not.toBeChecked();
  await expect(page.locator("#context-results")).toHaveText("6,379 tokens of tool definitions on every request");
});

test("reduced motion keeps autoplay article videos paused and reverse tab stays clear of sticky header", async ({
  browser,
}, testInfo) => {
  const context = await browser.newContext({ ...testInfo.project.use, reducedMotion: "reduce" });
  try {
    const page = await context.newPage();
    await page.goto("/articles/how-to-configure-vs-code-for-ai-ml-and-mlops-development-in-python/");
    const video = page.locator("video[data-autoplay]").first();
    await expect(video).toBeVisible();
    expect(await video.evaluate((el) => el.paused)).toBe(true);
    expect(await video.getAttribute("width")).not.toBeNull();
    expect(await video.getAttribute("height")).not.toBeNull();
    // Focusing an element scrolled off-screen above the viewport must clear the sticky header (WCAG 2.4.11).
    await page.evaluate(() => window.scrollTo(0, document.documentElement.scrollHeight));
    const headerHeight = await page.locator("header").first().evaluate((el) => el.getBoundingClientRect().height);
    const upperLink = page.locator("article a[href]").first();
    await upperLink.focus();
    const top = await upperLink.evaluate((el) => el.getBoundingClientRect().top);
    expect(top).toBeGreaterThanOrEqual(headerHeight - 1);
  } finally {
    await context.close();
  }
});

test("MCP context calculator works without JavaScript and stays light", async ({ browser }, testInfo) => {
  const context = await browser.newContext({ ...testInfo.project.use, javaScriptEnabled: false, colorScheme: "dark" });
  try {
    const page = await context.newPage();
    await page.goto(contextCalculator);
    await expect(page.locator("html")).toHaveAttribute("data-theme", "light");
    expect(await page.locator("html").evaluate((el) => getComputedStyle(el).colorScheme)).toBe("light");
    await page.locator("#server-github").uncheck();
    await page.locator("#server-playwright").uncheck();
    await page.locator("#requests").fill("200");
    await page.getByRole("button", { name: "Update estimate", exact: true }).click();
    await expect(page).toHaveURL(/requests=200/);
    await expect(page.locator("#context-results")).toHaveText("2,634 tokens of tool definitions on every request");
    await expect(page.locator("main")).toContainText("15.80M definition tokens a month");
    await expect(page.getByRole("alert")).toHaveCount(0);
    expect(await page.evaluate(() => document.documentElement.scrollWidth <= innerWidth)).toBe(true);
    await page.screenshot({ path: testInfo.outputPath("mcp-context-no-js-dark.png"), fullPage: true });
    await page.goto(contextCalculator + "?requests=NaN");
    await expect(page.getByText("Some inputs need attention.", { exact: true })).toBeVisible();
    await expect(page.getByText(/Select at least one MCP server/)).toBeVisible();
  } finally {
    await context.close();
  }
});
