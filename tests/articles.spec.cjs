const { test, expect } = require("playwright/test");
const { setTimeout: delay } = require("node:timers/promises");
const { assertPagesRender, calculator, contextCalculator, failOnPageErrors, registerPageErrorGuard } = require(
  "./helpers.cjs",
);

registerPageErrorGuard(test);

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
