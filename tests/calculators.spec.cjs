const { test, expect } = require("playwright/test");
const { apiModelNames, calculator, contextCalculator, failOnPageErrors, registerPageErrorGuard } = require(
  "./helpers.cjs",
);

registerPageErrorGuard(test);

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
    .toEqual(apiModelNames);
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
    .toEqual(apiModelNames);
  await page.locator("#reset-context").click();
  await expect(page.locator("#server-github")).toBeChecked();
  await expect(page.locator("#context-results")).toHaveText("17,536 tokens of tool definitions on every request");
  // Browser Back after Reset restores the previous pushed calculator state.
  await page.goBack();
  await expect(page).toHaveURL(/server=filesystem/);
  await expect(page.locator("#server-github")).not.toBeChecked();
  await expect(page.locator("#context-results")).toHaveText("6,379 tokens of tool definitions on every request");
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
