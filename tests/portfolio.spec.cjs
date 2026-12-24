const { test, expect } = require("playwright/test");
const { assertPagesRender, calculator, contextCalculator, failOnPageErrors, registerPageErrorGuard } = require(
  "./helpers.cjs",
);

registerPageErrorGuard(test);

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
