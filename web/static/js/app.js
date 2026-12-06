// SkillPilot: minimal progressive-enhancement helpers (CSP-safe, no inline handlers).
(function () {
  "use strict";

  function showToast(msg, level) {
    var box = document.getElementById("toasts");
    if (!box || !msg) return;
    var el = document.createElement("div");
    el.className = "toast" + (level === "error" ? " error" : "");
    el.setAttribute("role", level === "error" ? "alert" : "status");
    el.textContent = msg;
    box.appendChild(el);
    setTimeout(function () { el.classList.add("hide"); }, 3800);
    setTimeout(function () { el.remove(); }, 4300);
  }

  document.addEventListener("toast", function (e) {
    var d = e.detail || {};
    showToast(d.msg, d.level);
  });

  function scrollChat() {
    var log = document.getElementById("chat-log");
    if (log) log.scrollTop = log.scrollHeight;
  }

  document.addEventListener("chatSent", function () {
    var form = document.getElementById("chat-form");
    if (form) form.reset();
    var empty = document.querySelector(".chat-empty");
    if (empty) empty.remove();
    setTimeout(scrollChat, 30);
  });

  document.addEventListener("htmx:responseError", function (e) {
    var xhr = e.detail.xhr;
    if (xhr && !xhr.getResponseHeader("HX-Trigger")) showToast("Request failed (" + xhr.status + ")", "error");
  });
  document.addEventListener("htmx:sendError", function () { showToast("Network error. Check your connection and try again.", "error"); });

  // Loading state for full-page form posts (sign-in redirects, demo creation).
  document.addEventListener("submit", function (e) {
    var form = e.target;
    var label = form.getAttribute && form.getAttribute("data-loading");
    if (!label) return;
    var btn = form.querySelector("button[type=submit]");
    if (!btn) return;
    if (btn.getAttribute("aria-busy") === "true") { e.preventDefault(); return; }
    btn.setAttribute("aria-busy", "true");
    btn.textContent = label;
  });
  // Restore buttons when the page is shown again from the back/forward cache.
  window.addEventListener("pageshow", function (e) {
    if (!e.persisted) return;
    document.querySelectorAll("button[aria-busy=true]").forEach(function (b) { location.reload(); b.removeAttribute("aria-busy"); });
  });

  document.addEventListener("htmx:afterSettle", scrollChat);

  // Fade server-rendered flash toasts.
  document.addEventListener("DOMContentLoaded", function () {
    scrollChat();
    document.querySelectorAll("#toasts .toast").forEach(function (el) {
      setTimeout(function () { el.classList.add("hide"); }, 3800);
    });
  });
})();
