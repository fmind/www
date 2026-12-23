// The server supplies all prices and scenario URLs; the slider only selects a frame.
function initializeCostCharts(container) {
  container.querySelectorAll("[data-cost-explorer]").forEach(function(chart) {
    var range = chart.querySelector("[data-cost-range]");
    var frames = chart.querySelectorAll("[data-cost-frame]");
    var cursor = chart.querySelector("[data-cost-cursor]");
    var output = chart.querySelector("[data-cost-output]");
    var apply = chart.querySelector("[data-cost-apply]");
    var selectFrame = function() {
      var frame = frames[Number(range.value)];
      if (!frame) return;
      cursor.setAttribute("x1", frame.dataset.x);
      cursor.setAttribute("x2", frame.dataset.x);
      output.textContent = frame.dataset.summary;
      apply.setAttribute("href", frame.dataset.url);
      range.setAttribute("aria-valuetext", frame.dataset.label);
    };
    range.addEventListener("input", selectFrame);
    range.disabled = false;
    selectFrame();
    chart.querySelector("[data-cost-controls]").classList.remove("hidden");
  });
}
initializeCostCharts(document);
// Workload descriptions come from the server; no pricing or sizing runs here.
document.addEventListener("change", function(event) {
  if (event.target.id !== "preset") return;
  var selected = event.target.selectedOptions[0];
  document.getElementById("preset-help").textContent = selected.dataset.description;
  var requests = document.getElementById("requests");
  requests.placeholder = selected.dataset.calls;
  if (!requests.value) document.getElementById("requests-help").textContent = selected.dataset.scale;
  document.querySelector("#window option[value=\"auto\"]").textContent = "Workload default · " + selected.dataset.window
    + " hours";
  var billing = document.getElementById("billing");
  billing.querySelector("option[value=\"auto\"]").textContent = "Workload default · " + selected.dataset.plan;
  var flexOption = billing.querySelector("option[value=\"flex\"]");
  if (selected.dataset.batch === "true") {
    if (!flexOption) {
      flexOption = document.createElement("option");
      flexOption.value = "flex";
      flexOption.textContent = "Flex-start · queued batch jobs only";
      billing.appendChild(flexOption);
    }
  } else {
    if (billing.value === "flex") billing.value = "auto";
    if (flexOption) flexOption.remove();
  }
});
// Back/forward form restoration can change the range after initialization without an input event.
window.addEventListener("pageshow", function() {
  document.querySelectorAll("[data-cost-range]").forEach(function(range) {
    range.dispatchEvent(new Event("input"));
  });
});

if (document.querySelector("[data-hosting-calculator]")) {
  var pendingScenario = null;
  var currentScenario = location.pathname + location.search;
  var updateStatus = document.querySelector("[data-update-status]");
  var announcement;
  var formState = function() {
    return new URLSearchParams(new FormData(document.getElementById("calculator"))).toString();
  };
  var cancelScenario = function() {
    pendingScenario.controller.abort();
    pendingScenario = null;
    document.querySelector("[data-hosting-calculator]").removeAttribute("aria-busy");
  };
  // The persistent status is already observed; a later task makes repeated messages audible.
  var announce = function(message) {
    clearTimeout(announcement);
    updateStatus.textContent = "";
    announcement = setTimeout(function() {
      updateStatus.textContent = message;
    }, 100);
  };
  async function updateScenario(url, source, options) {
    var fromPopstate = Boolean(options && options.fromPopstate);
    // Only this same-origin, server-rendered calculator supplies replacement markup.
    // Elsewhere, such as a non-canonical calculator path, navigate normally instead of dropping the action.
    if (url.origin !== location.origin || url.pathname !== location.pathname) {
      location.assign(url.href);
      return;
    }
    if (pendingScenario) cancelScenario();
    var request = { controller: new AbortController(), state: formState() };
    pendingScenario = request;
    var current = document.querySelector("[data-hosting-calculator]");
    current.querySelectorAll("[data-update-error]").forEach(function(error) {
      error.remove();
    });
    clearTimeout(announcement);
    updateStatus.textContent = "";
    current.setAttribute("aria-busy", "true");
    try {
      var response = await fetch(url, {
        headers: { "X-Requested-With": "fetch" },
        signal: request.controller.signal,
      });
      if (!response.ok) throw new Error("Calculator response: " + response.status);
      var html = await response.text();
      // Never discard edits made while the request was in flight.
      if (pendingScenario !== request || (!fromPopstate && formState() !== request.state)) return;
      var next = new DOMParser().parseFromString(html, "text/html").querySelector("[data-hosting-calculator]");
      if (!next) throw new Error("Calculator markup is missing");
      // Keep the active control in the same viewport position; never pull focus back from outside the calculator.
      var active = document.activeElement;
      var inside = active && current.contains(active);
      var anchor = inside && active.id ? active : source;
      var fallbackSource = inside ? active : source;
      var fallbackEl = fallbackSource && fallbackSource.closest ? fallbackSource.closest("[id][tabindex]") : null;
      var fallbackId = fallbackEl && current.contains(fallbackEl) ? fallbackEl.id : "";
      var fallbackTop = fallbackId ? fallbackEl.getBoundingClientRect().top : null;
      var restoreFocus = inside || !active || active === document.body;
      var top = anchor && anchor.getBoundingClientRect ? anchor.getBoundingClientRect().top : null;
      current.replaceWith(next);
      initializeCostCharts(next);
      var replacement = anchor && anchor.id ? document.getElementById(anchor.id) : null;
      if (!replacement && anchor && (anchor.id === "advanced-mode" || anchor.id === "simple-mode")) {
        replacement = document.getElementById(anchor.id === "advanced-mode" ? "simple-mode" : "advanced-mode");
      }
      if (replacement) {
        if (restoreFocus) replacement.focus(fromPopstate ? undefined : { preventScroll: true });
        if (!fromPopstate && top !== null) {
          window.scrollBy({ top: replacement.getBoundingClientRect().top - top, behavior: "instant" });
        }
      } else {
        var surviving = fallbackId ? document.getElementById(fallbackId) : null;
        if (surviving) {
          if (restoreFocus) surviving.focus(fromPopstate ? undefined : { preventScroll: true });
          if (!fromPopstate && fallbackTop !== null) {
            window.scrollBy({ top: surviving.getBoundingClientRect().top - fallbackTop, behavior: "instant" });
          }
        } else if (restoreFocus) {
          var fallback = document.getElementById("executive-result") || document.getElementById("main-content");
          if (fallback) fallback.focus();
        }
      }
      url.hash = "";
      var nextScenario = url.pathname + url.search;
      if (!fromPopstate && nextScenario !== currentScenario) {
        history.pushState(history.state, "", url);
      }
      currentScenario = nextScenario;
      announce("Comparison updated.");
    } catch (error) {
      if (error.name !== "AbortError" && pendingScenario === request) {
        var alert = document.createElement("div");
        alert.setAttribute("role", "alert");
        alert.setAttribute("data-update-error", "");
        alert.className = "alert alert-error font-semibold";
        alert.textContent = "Could not update the comparison. Please try again.";
        var slot = current.querySelector("[data-update-error-slot]") || document.getElementById("calculator");
        if (slot && slot.hasAttribute("data-update-error-slot")) slot.replaceChildren(alert);
        else if (slot) slot.insertAdjacentElement("afterend", alert);
      }
    } finally {
      if (pendingScenario === request) {
        pendingScenario = null;
        document.querySelector("[data-hosting-calculator]").removeAttribute("aria-busy");
      }
    }
  }
  window.addEventListener("popstate", function() {
    var targetScenario = location.pathname + location.search;
    if (targetScenario === currentScenario) {
      if (pendingScenario) cancelScenario();
      return;
    }
    updateScenario(new URL(location.href), null, { fromPopstate: true });
  });
  var formEdited = function(event) {
    // Editing the scenario supersedes a pending update instead of being overwritten by it.
    var form = event.target.form;
    if (pendingScenario && form && form.id === "calculator" && formState() !== pendingScenario.state) cancelScenario();
  };
  document.addEventListener("input", formEdited);
  document.addEventListener("change", formEdited);
  document.addEventListener("submit", function(event) {
    var form = event.target;
    if (form.id !== "calculator") return;
    event.preventDefault();
    var url = new URL(form.action);
    url.search = new URLSearchParams(new FormData(form, event.submitter || undefined));
    var source = event.submitter && !event.submitter.hidden ? event.submitter : document.activeElement;
    updateScenario(url, source);
  });
  document.addEventListener("click", function(event) {
    if (
      event.defaultPrevented || event.button !== 0 || event.metaKey || event.ctrlKey || event.shiftKey || event.altKey
    ) return;
    var link = event.target.closest("a[data-scenario-link]");
    if (!link) return;
    event.preventDefault();
    updateScenario(new URL(link.href), link);
  });
}
