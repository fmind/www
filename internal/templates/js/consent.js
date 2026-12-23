(function() {
  var id = __GA_ID__;
  var key = "fmind-consent";
  var banner = document.getElementById("consent");
  if (location.hostname !== "www.fmind.dev" || !banner) return;
  var stored = function() {
    try {
      return localStorage.getItem(key);
    } catch (error) {
      return null;
    }
  };
  var disable = "ga-disable-" + id;
  var opener = null;
  var load = function() {
    window[disable] = false;
    if (window.gtag) {
      window.gtag("consent", "update", { analytics_storage: "granted" });
      return;
    }
    window.dataLayer = window.dataLayer || [];
    window.gtag = function() {
      window.dataLayer.push(arguments);
    };
    window.gtag("consent", "default", {
      analytics_storage: "granted",
      ad_storage: "denied",
      ad_user_data: "denied",
      ad_personalization: "denied",
    });
    window.gtag("js", new Date());
    window.gtag("config", id, {
      allow_google_signals: false,
      allow_ad_personalization_signals: false,
      cookie_flags: "SameSite=Lax;Secure",
    });
    var script = document.createElement("script");
    script.async = true;
    script.src = "https://www.googletagmanager.com/gtag/js?id=" + encodeURIComponent(id);
    document.head.appendChild(script);
  };
  var forget = function() {
    window[disable] = true;
    if (window.gtag) window.gtag("consent", "update", { analytics_storage: "denied" });
    document.cookie.split(";").forEach(function(cookie) {
      var name = cookie.split("=")[0].trim();
      if (name !== "_ga" && name.indexOf("_ga_") !== 0) return;
      ["", "; domain=.fmind.dev", "; domain=www.fmind.dev"].forEach(function(domain) {
        document.cookie = name + "=; Max-Age=0; path=/; Secure; SameSite=Lax" + domain;
      });
    });
  };
  var syncButtons = function(current) {
    banner.querySelectorAll("[data-consent]").forEach(function(button) {
      var pressed = current === button.getAttribute("data-consent");
      button.setAttribute("aria-pressed", pressed ? "true" : "false");
    });
  };
  var dismiss = function() {
    var focused = banner.contains(document.activeElement);
    banner.hidden = true;
    var target = opener || document.getElementById("main-content");
    opener = null;
    if (focused && target) target.focus({ preventScroll: true });
  };
  banner.querySelectorAll("[data-consent]").forEach(function(button) {
    button.addEventListener("click", function() {
      var choice = button.getAttribute("data-consent");
      try {
        localStorage.setItem(key, choice);
      } catch (error) {}
      if (choice === "granted") load();
      else forget();
      syncButtons(choice);
      dismiss();
    });
  });
  banner.addEventListener("keydown", function(event) {
    if (event.key === "Escape" && opener) {
      event.preventDefault();
      dismiss();
    }
  });
  document.querySelectorAll("[data-consent-open]").forEach(function(control) {
    control.hidden = false;
    control.addEventListener("click", function() {
      opener = control;
      syncButtons(stored());
      banner.hidden = false;
      banner.querySelector("button").focus();
    });
  });
  var choice = stored();
  syncButtons(choice);
  if (choice === "granted") load();
  else if (choice !== "denied") banner.hidden = false;
})();
