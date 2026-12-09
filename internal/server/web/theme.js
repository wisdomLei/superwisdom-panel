"use strict";

(() => {
  const STORAGE_KEY = "superwisdom.theme";
  const modes = ["system", "light", "dark"];
  const options = [
    { mode: "system", label: "自动", icon: "system", title: "跟随系统主题" },
    { mode: "light", label: "浅色", icon: "sun", title: "浅色主题" },
    { mode: "dark", label: "深色", icon: "moon", title: "深色主题" },
  ];
  const root = document.documentElement;
  const systemTheme = window.matchMedia("(prefers-color-scheme: dark)");

  function readMode() {
    try {
      const saved = window.localStorage.getItem(STORAGE_KEY);
      return modes.includes(saved) ? saved : "system";
    } catch {
      return "system";
    }
  }

  let mode = readMode();

  function resolvedTheme(nextMode) {
    if (nextMode === "system") {
      return systemTheme.matches ? "dark" : "light";
    }
    return nextMode;
  }

  function makeIcon(name) {
    const svg = document.createElementNS("http://www.w3.org/2000/svg", "svg");
    svg.setAttribute("class", "theme-icon");
    svg.setAttribute("aria-hidden", "true");
    const use = document.createElementNS("http://www.w3.org/2000/svg", "use");
    use.setAttribute("href", `#icon-${name}`);
    svg.append(use);
    return svg;
  }

  function syncControls() {
    for (const button of document.querySelectorAll("[data-theme-choice]")) {
      const active = button.dataset.themeChoice === mode;
      const option = options.find((item) => item.mode === button.dataset.themeChoice);
      button.setAttribute("aria-pressed", active ? "true" : "false");
      if (option) {
        button.title = active ? `${option.title}（当前）` : option.title;
      }
    }
  }

  function apply(nextMode, persist) {
    mode = modes.includes(nextMode) ? nextMode : "system";
    const theme = resolvedTheme(mode);
    root.dataset.theme = theme;
    root.dataset.themeMode = mode;

    const themeColor = document.querySelector('meta[name="theme-color"]');
    if (themeColor) {
      themeColor.setAttribute("content", theme === "light" ? "#f1f5f3" : "#0b1014");
    }

    if (persist) {
      try {
        window.localStorage.setItem(STORAGE_KEY, mode);
      } catch {
        // Local storage can be unavailable in hardened browser profiles.
      }
    }
    syncControls();
  }

  function buildControls() {
    for (const group of document.querySelectorAll("[data-theme-switch]")) {
      if (group.dataset.ready === "true") continue;
      group.replaceChildren();
      for (const option of options) {
        const button = document.createElement("button");
        button.type = "button";
        button.className = "theme-choice";
        button.dataset.themeChoice = option.mode;
        button.setAttribute("aria-label", option.title);
        button.title = option.title;
        button.append(makeIcon(option.icon));
        button.addEventListener("click", () => apply(option.mode, true));
        group.append(button);
      }
      group.dataset.ready = "true";
    }
    syncControls();
  }

  function onSystemChange() {
    if (mode === "system") {
      apply("system", false);
    }
  }

  apply(mode, false);
  if (typeof systemTheme.addEventListener === "function") {
    systemTheme.addEventListener("change", onSystemChange);
  } else if (typeof systemTheme.addListener === "function") {
    systemTheme.addListener(onSystemChange);
  }
  window.addEventListener("storage", (event) => {
    if (event.key === STORAGE_KEY) {
      apply(event.newValue || "system", false);
    }
  });

  if (document.readyState === "loading") {
    document.addEventListener("DOMContentLoaded", buildControls, { once: true });
  } else {
    buildControls();
  }

  window.SuperWisdomTheme = {
    get mode() {
      return mode;
    },
    get theme() {
      return root.dataset.theme;
    },
    set(nextMode) {
      apply(nextMode, true);
    },
  };
})();
