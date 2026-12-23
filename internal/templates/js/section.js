var sectionMenu = document.getElementById("section-menu");
var sectionLinks = Array.from(document.querySelectorAll("[data-section-link]"));
var sections = Array.from(document.querySelectorAll(".portfolio-content section[id]"));
var sectionToolbar = document.getElementById("section-toolbar");
var header = document.querySelector("header");
var updateSection = function() {
  // Both section navigation controls are hidden below this breakpoint.
  if (!window.matchMedia("(min-width: 1024px)").matches) return;
  // Match the anchor offset; a section remains current until the next reaches it.
  var offset = Math.max(header.getBoundingClientRect().bottom, sectionToolbar.getBoundingClientRect().bottom) + 24;
  var current = null;
  sections.forEach(function(section) {
    if (section.getBoundingClientRect().top <= offset) current = section.id;
  });
  sectionLinks.forEach(function(link) {
    if (link.hash === "#" + current) link.setAttribute("aria-current", "location");
    else link.removeAttribute("aria-current");
  });
};
var pendingSectionUpdate = false;
var scheduleSectionUpdate = function() {
  if (pendingSectionUpdate) return;
  pendingSectionUpdate = true;
  requestAnimationFrame(function() {
    pendingSectionUpdate = false;
    updateSection();
  });
};
window.addEventListener("scroll", scheduleSectionUpdate, { passive: true });
window.addEventListener("resize", function() {
  if (window.matchMedia("not all and (min-width: 1024px), (min-width: 1600px)").matches) sectionMenu.open = false;
  scheduleSectionUpdate();
});
window.addEventListener("hashchange", scheduleSectionUpdate);
// Deferred sections and images can change the position of the current section.
new ResizeObserver(scheduleSectionUpdate).observe(document.querySelector(".portfolio-content"));
sectionLinks.forEach(function(link) {
  link.addEventListener("click", function() {
    if (sectionMenu.open) {
      sectionMenu.open = false;
      document.getElementById(link.hash.slice(1)).focus({ preventScroll: true });
    }
  });
});
document.addEventListener("keydown", function(event) {
  if (event.key === "Escape" && sectionMenu.open) {
    sectionMenu.open = false;
    sectionMenu.querySelector("summary").focus();
  }
});
document.addEventListener("click", function(event) {
  if (!sectionMenu.contains(event.target)) sectionMenu.open = false;
});
updateSection();
