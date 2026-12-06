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

  // Mentor requests: show the user's message at once, then an animated "thinking" bubble
  // whose label walks through what the agent is doing until the reply arrives.
  var stepTimer = null;
  function startThinking(text) {
    var log = document.getElementById("chat-log");
    var empty = document.querySelector(".chat-empty");
    if (empty) empty.remove();
    if (log && text) {
      var el = document.createElement("div");
      el.className = "msg user pending";
      el.setAttribute("data-pending", "true");
      var meta = document.createElement("div");
      meta.className = "msg-meta";
      meta.textContent = "You";
      var body = document.createElement("div");
      body.className = "msg-body";
      body.textContent = text;
      el.appendChild(meta);
      el.appendChild(body);
      log.appendChild(el);
    }
    var step = document.querySelector("#thinking .thinking-step");
    if (step) {
      var steps = (step.getAttribute("data-steps") || "").split("|");
      var i = 0;
      step.textContent = steps[0] || "Thinking…";
      clearInterval(stepTimer);
      stepTimer = setInterval(function () {
        i = Math.min(i + 1, steps.length - 1);
        step.classList.add("swap");
        setTimeout(function () { step.textContent = steps[i]; step.classList.remove("swap"); }, 220);
      }, 2600);
    }
    setTimeout(scrollChat, 20);
  }
  function stopThinking() {
    clearInterval(stepTimer);
    document.querySelectorAll("#chat-log [data-pending]").forEach(function (el) { el.remove(); });
  }
  document.addEventListener("htmx:beforeRequest", function (e) {
    var form = e.detail.elt;
    if (!form || !form.getAttribute || form.getAttribute("data-chat") !== "true") return;
    var field = form.querySelector("[name=message]");
    startThinking(field ? field.value.trim() : "");
  });
  document.addEventListener("htmx:afterRequest", function (e) {
    var form = e.detail.elt;
    if (form && form.getAttribute && form.getAttribute("data-chat") === "true") stopThinking();
  });
  document.addEventListener("htmx:afterSwap", function (e) {
    if (e.detail.target && e.detail.target.id === "chat-log") {
      e.detail.target.querySelectorAll(".msg:not(.arrive)").forEach(function (m) { m.classList.add("arrive"); });
    }
  });
  // Enter sends, Shift+Enter adds a new line.
  document.addEventListener("keydown", function (e) {
    if (e.key !== "Enter" || e.shiftKey || e.isComposing) return;
    var t = e.target;
    if (!t || t.name !== "message" || !t.form || t.form.id !== "chat-form") return;
    e.preventDefault();
    if (t.value.trim() && typeof t.form.requestSubmit === "function") t.form.requestSubmit();
  });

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

  // Theme: apply the choice immediately (the form still posts and the server persists it).
  document.addEventListener("click", function (e) {
    var btn = e.target.closest && e.target.closest(".theme-opt");
    if (!btn) return;
    document.documentElement.setAttribute("data-theme", btn.value);
    document.querySelectorAll(".theme-opt").forEach(function (b) {
      var on = b.value === btn.value;
      b.classList.toggle("on", on);
      b.setAttribute("aria-pressed", on ? "true" : "false");
    });
  });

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

  // Swaps replace only #main, so keep the sidebar's active link in sync with the URL
  // and close the mobile menu after navigating.
  function syncNav() {
    var path = location.pathname;
    document.querySelectorAll(".nav-link").forEach(function (a) {
      var on = a.getAttribute("href") === path;
      a.classList.toggle("active", on);
      a.setAttribute("aria-current", on ? "page" : "false");
    });
  }
  document.addEventListener("htmx:afterSettle", function () {
    var t = document.getElementById("nav-toggle");
    if (t) t.checked = false;
    syncNav();
    scrollChat();
  });
  window.addEventListener("popstate", syncNav);

  // Fade server-rendered flash toasts.
  document.addEventListener("DOMContentLoaded", function () {
    scrollChat();
    document.querySelectorAll("#toasts .toast").forEach(function (el) {
      setTimeout(function () { el.classList.add("hide"); }, 3800);
    });
  });
})();
