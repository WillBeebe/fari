/* Catena 1.0 Ecosystem Shell & Blueprints Controller — Memoria (https://fari.fyi/memoria/) */
(function () {
  "use strict";

  var SITE_THEME_KEY = "catena.siteTheme.v1";
  var BP_THEME_KEY = "catena.bpTheme.v1";

  var BP_THEMES = [
    { id: "cyanotype", label: "Cyanotype", subtitle: "1954 Prussian Blue" },
    { id: "vellum", label: "Vellum", subtitle: "Diazo Whiteprint" },
    { id: "mechanics", label: "Mechanics", subtitle: "1962 Cutaway Plate" },
    { id: "slate-cad", label: "Slate CAD", subtitle: "Midnight Obsidian" }
  ];

  // Canonical Catena 1.0 top nav rail order:
  // Catena · Nectere · Cogitamus · Fari · Comlink · Nexum · Memoria · Eventum
  var RAW_PROJECTS = [
    { id: "catena",    num: "00", name: "Catena",    version: "Architecture",  home: "https://catena.fyi/",               engineering: "https://catena.fyi/engineering.html",         domain: "catena.fyi" },
    { id: "nectere",   num: "04", name: "Nectere",   version: "Runtime",       home: "https://nectere.fyi/",              engineering: "https://nectere.fyi/engineering.html",        domain: "nectere.fyi" },
    { id: "cogitamus", num: "05", name: "Cogitamus", version: "Cognition",     home: "https://cogitamus.fyi/",            engineering: "https://cogitamus.fyi/engineering.html",      domain: "cogitamus.fyi" },
    { id: "fari",      num: "03", name: "Fari",      version: "Grammar",       home: "https://fari.fyi/",                 engineering: "https://fari.fyi/engineering.html",           domain: "fari.fyi" },
    { id: "comlink",   num: "01", name: "Comlink",   version: "Transport",     home: "https://comlink.fyi/",              engineering: "https://comlink.fyi/engineering.html",        domain: "comlink.fyi" },
    { id: "nexum",     num: "02", name: "Nexum",     version: "Agreements",    home: "https://nexum.fyi/",                engineering: "https://nexum.fyi/engineering.html",          domain: "nexum.fyi" },
    { id: "memoria",   num: "06", name: "Memoria",   version: "Memory",        home: "https://fari.fyi/memoria/",         engineering: "https://fari.fyi/memoria/engineering.html",   domain: "fari.fyi/memoria", logo: "./memoria.svg" },
    { id: "eventum",   num: "07", name: "Eventum",   version: "Orchestration", home: "https://eventum.fyi/",              engineering: "https://eventum.fyi/engineering.html",        domain: "eventum.fyi" }
  ];

  var LINEUP_GROUPS = [
    {
      heading: "Core Rails (00–07)",
      items: [
        { num: "00", id: "catena",    name: "Catena",     href: "https://catena.fyi/" },
        { num: "04", id: "nectere",   name: "Nectere",    href: "https://nectere.fyi/" },
        { num: "05", id: "cogitamus", name: "Cogitamus",  href: "https://cogitamus.fyi/" },
        { num: "03", id: "fari",      name: "Fari",       href: "https://fari.fyi/" },
        { num: "01", id: "comlink",   name: "Comlink",    href: "https://comlink.fyi/" },
        { num: "02", id: "nexum",     name: "Nexum",      href: "https://nexum.fyi/" },
        { num: "06", id: "memoria",   name: "Memoria",    href: "https://fari.fyi/memoria/" },
        { num: "07", id: "eventum",   name: "Eventum",    href: "https://eventum.fyi/" }
      ]
    },
    {
      heading: "Verification & Trust",
      items: [
        { num: "08", id: "speculum",   name: "Speculum",   href: "https://speculum.fyi/" },
        { num: "09", id: "vestigium",  name: "Vestigium",  href: "https://vestigium.fyi/" },
        { num: "14", id: "concordia",  name: "Concordia",  href: "https://catena.fyi/concordia/" },
        { num: "11", id: "instantia",  name: "Instantia",  href: "https://catena.fyi/instantia/" },
        { num: "18", id: "fides",      name: "Fides",      href: "https://fides.fyi/" }
      ]
    },
    {
      heading: "Agreements & Compute",
      items: [
        { num: "10", id: "legatus",    name: "Legatus",    href: "https://catena.fyi/legatus/" },
        { num: "12", id: "fabrica",    name: "Fabrica",    href: "https://fabrica.fyi/" },
        { num: "13", id: "pactum",     name: "Pactum",     href: "https://pactum.fyi/" }
      ]
    },
    {
      heading: "Workspace & Discovery",
      items: [
        { num: "15", id: "forum",      name: "Forum",      href: "https://catena.fyi/forum/" },
        { num: "16", id: "conspectus", name: "Conspectus", href: "https://conspectus.fyi/" },
        { num: "17", id: "extensions", name: "Extensions", href: "https://catena.fyi/extensions/" }
      ]
    }
  ];

  var bodyDataset = (document.body && document.body.dataset) || {};
  var PROJECT_ID = bodyDataset.project || "memoria";

  var PROJECTS = RAW_PROJECTS.map(function (p) {
    var isSelf = p.id === PROJECT_ID;
    var home = isSelf ? "./index.html" : p.home;
    var eng = p.engineering ? (isSelf ? "./engineering.html" : p.engineering) : "";
    return {
      id: p.id,
      num: p.num,
      name: p.name,
      dot: "eco-dot-" + p.id,
      home: home,
      engineering: eng,
      domain: p.domain,
      version: p.version,
      logo: isSelf && p.logo ? p.logo : ""
    };
  });

  function safeGet(key, fallback) {
    try {
      var val = window.localStorage.getItem(key);
      return val !== null ? val : fallback;
    } catch (_err) {
      return fallback;
    }
  }

  function safeSet(key, value) {
    try {
      window.localStorage.setItem(key, value);
    } catch (_err) {
      /* file:// or private browsing may block localStorage; fail open */
    }
  }

  function escapeHtml(str) {
    return String(str || "")
      .replace(/&/g, "&amp;")
      .replace(/</g, "&lt;")
      .replace(/>/g, "&gt;")
      .replace(/"/g, "&quot;");
  }

  function findProject(id) {
    for (var i = 0; i < PROJECTS.length; i++) {
      if (PROJECTS[i].id === id) return PROJECTS[i];
    }
    return PROJECTS[6]; /* memoria */
  }

  function setSiteTheme(theme) {
    var next = theme === "light" ? "light" : "dark";
    document.documentElement.setAttribute("data-theme", next);
    if (document.body) {
      var sig = document.body.dataset.signatureTheme || "dark";
      document.body.dataset.worldMode = next === sig ? "native" : "alt";
    }
    var metaTheme = document.querySelector('meta[name="theme-color"]');
    if (metaTheme) metaTheme.setAttribute("content", next === "light" ? "#eef5f1" : "#071423");
    safeSet(SITE_THEME_KEY + "." + PROJECT_ID, next);
    safeSet(SITE_THEME_KEY, next);

    var toggles = document.querySelectorAll("[data-eco-theme-toggle]");
    for (var i = 0; i < toggles.length; i++) {
      toggles[i].setAttribute("aria-pressed", String(next === "light"));
      toggles[i].textContent = next === "light" ? "Dark mode" : "Light mode";
    }
    document.dispatchEvent(new CustomEvent("catena:theme-change", { detail: { theme: next } }));
  }

  function validBpTheme(theme) {
    for (var i = 0; i < BP_THEMES.length; i++) {
      if (BP_THEMES[i].id === theme) return theme;
    }
    return "cyanotype";
  }

  function syncSheetToolbarButtons(sheet, theme) {
    var btns = sheet.querySelectorAll("[data-bp-theme-btn]");
    for (var i = 0; i < btns.length; i++) {
      var active = btns[i].getAttribute("data-bp-theme-btn") === theme;
      btns[i].setAttribute("aria-pressed", String(active));
      btns[i].classList.toggle("is-active", active);
    }
  }

  function setBlueprintTheme(theme, options) {
    var opts = options || {};
    var next = validBpTheme(theme);

    if (opts.sheet) {
      opts.sheet.setAttribute("data-bp-theme", next);
      syncSheetToolbarButtons(opts.sheet, next);
      return next;
    }

    document.documentElement.setAttribute("data-bp-theme", next);
    safeSet(BP_THEME_KEY, next);

    var selects = document.querySelectorAll("[data-eco-bp-select]");
    for (var s = 0; s < selects.length; s++) selects[s].value = next;

    var sheets = document.querySelectorAll(".bp-sheet:not([data-bp-locked='true'])");
    for (var i = 0; i < sheets.length; i++) {
      sheets[i].setAttribute("data-bp-theme", next);
      syncSheetToolbarButtons(sheets[i], next);
    }

    document.dispatchEvent(new CustomEvent("catena:bp-theme-change", { detail: { theme: next } }));
    return next;
  }

  function renderLineupHtml(projectId) {
    return (
      '<div class="cid-lm-grid">' +
        LINEUP_GROUPS.map(function (group) {
          var links = group.items.map(function (item) {
            var isCur = item.id === projectId;
            return (
              '<a class="cid-lm-a' + (isCur ? " cur" : "") + '"' +
              (isCur ? ' aria-current="page"' : "") +
              ' href="' + escapeHtml(item.href) + '">' +
                '<span class="cid-lm-no">' + escapeHtml(item.num) + '</span>' +
                '<span class="cid-lm-n">' + escapeHtml(item.name) + '</span>' +
              '</a>'
            );
          }).join("");
          return '<div><h2 class="cid-lm-h">' + escapeHtml(group.heading) + '</h2>' + links + '</div>';
        }).join("") +
      '</div>'
    );
  }

  function ensureLineupDrawer(headerContainer, projectId) {
    var lineupMenu = document.getElementById("cid-memoria-lineup");
    if (!lineupMenu) {
      lineupMenu = document.createElement("div");
      lineupMenu.className = "cid-lineup";
      lineupMenu.id = "cid-memoria-lineup";
      lineupMenu.hidden = true;
      lineupMenu.setAttribute("role", "region");
      lineupMenu.setAttribute("aria-label", "Catena 1.0 full 19-product lineup");
      lineupMenu.innerHTML = renderLineupHtml(projectId);
      headerContainer.insertAdjacentElement("afterend", lineupMenu);
    } else if (!lineupMenu.children.length) {
      lineupMenu.innerHTML = renderLineupHtml(projectId);
    }

    var lineupBtn = document.getElementById("cid-memoria-lineup-btn");
    if (lineupBtn && !lineupBtn.dataset.lineupInit) {
      lineupBtn.dataset.lineupInit = "true";
      lineupBtn.addEventListener("click", function (ev) {
        ev.stopPropagation();
        var nextHidden = !lineupMenu.hidden;
        lineupMenu.hidden = nextHidden;
        lineupBtn.setAttribute("aria-expanded", String(!nextHidden));
      });
      document.addEventListener("click", function (ev) {
        if (lineupMenu.hidden) return;
        if (lineupMenu.contains(ev.target) || lineupBtn.contains(ev.target)) return;
        lineupMenu.hidden = true;
        lineupBtn.setAttribute("aria-expanded", "false");
      });
      document.addEventListener("keydown", function (ev) {
        if (ev.key === "Escape" && !lineupMenu.hidden) {
          lineupMenu.hidden = true;
          lineupBtn.setAttribute("aria-expanded", "false");
          lineupBtn.focus();
        }
      });
    }
  }

  function buildHeader(container) {
    PROJECT_ID = (document.body && document.body.dataset.project) || PROJECT_ID || "memoria";
    var pageId = (document.body && document.body.dataset.page) || "home";
    var project = findProject(PROJECT_ID);

    var customSubnav = container.querySelector("[data-page-nav]");
    var customSubnavHtml = customSubnav ? customSubnav.innerHTML : "";

    var railHtml = PROJECTS.map(function (p) {
      var isCurrent = p.id === PROJECT_ID;
      return (
        '<a class="eco-rail-link' + (isCurrent ? " is-active" : "") + '"' +
        (isCurrent ? ' aria-current="page"' : "") +
        ' href="' + escapeHtml(p.home) + '">' +
        '<span class="eco-dot ' + p.dot + '" aria-hidden="true"></span>' +
        '<span>' + escapeHtml(p.name) + '</span>' +
        '</a>'
      );
    }).join("");

    var bpOptionsHtml = BP_THEMES.map(function (t) {
      return '<option value="' + t.id + '">' + escapeHtml(t.label) + '</option>';
    }).join("");

    var defaultSubLinks = [];
    if (project.home && project.engineering) {
      defaultSubLinks.push(
        '<a href="./index.html"' + (pageId === "home" ? ' aria-current="page" class="is-active"' : "") + '>Overview</a>'
      );
      defaultSubLinks.push(
        '<a href="./engineering.html"' + (pageId === "engineering" ? ' aria-current="page" class="is-active"' : "") + '>Engineering Blueprints</a>'
      );
      defaultSubLinks.push(
        '<a href="./replay.html">Replay</a>'
      );
    }

    var subbarHtml =
      '<div class="eco-subbar"><div class="eco-subbar-in">' +
        '<nav class="eco-subnav" aria-label="Page sections">' +
        defaultSubLinks.join("") +
        customSubnavHtml +
        '</nav>' +
        '<span class="mono hide-sm" style="font-size:11px;color:var(--fg-mute);white-space:nowrap;flex-shrink:0;">' +
        escapeHtml(project.domain) +
        '</span>' +
      '</div></div>';

    var brandIcon = project.logo
      ? '<img src="' + escapeHtml(project.logo) + '" width="24" height="24" alt="" style="border-radius:6px;display:block;">'
      : '<span class="eco-layer-num">' + escapeHtml(project.num) + '</span>';

    container.classList.add("eco-header");
    container.innerHTML =
      '<div class="eco-hd-top">' +
        '<a class="eco-brand" href="' + escapeHtml(project.home) + '">' +
          brandIcon +
          '<span>' + escapeHtml(project.name) + '</span>' +
          '<span class="eco-brand-ver hide-sm">' + escapeHtml(project.version) + '</span>' +
        '</a>' +
        '<nav class="eco-rail" aria-label="Catena distributed cognitive architecture">' + railHtml + '</nav>' +
        '<div class="eco-actions">' +
          '<button type="button" class="eco-ctrl-btn" id="cid-memoria-lineup-btn" aria-expanded="false" aria-controls="cid-memoria-lineup">Lineup (19) &#x25BE;</button>' +
          '<label class="sr-only" for="eco-bp-global-select">Blueprint theme</label>' +
          '<select id="eco-bp-global-select" class="eco-bp-select" data-eco-bp-select title="Drawing style">' +
            bpOptionsHtml +
          '</select>' +
          '<button type="button" class="eco-ctrl-btn" data-eco-theme-toggle aria-pressed="false">Light mode</button>' +
          '<a class="eco-ctrl-btn is-primary hide-sm" href="https://github.com/WillBeebe/' + escapeHtml(project.id) + '">GitHub</a>' +
        '</div>' +
      '</div>' +
      subbarHtml;

    ensureLineupDrawer(container, PROJECT_ID);

    var themeBtn = container.querySelector("[data-eco-theme-toggle]");
    if (themeBtn) {
      themeBtn.addEventListener("click", function () {
        var cur = document.documentElement.getAttribute("data-theme") || "dark";
        setSiteTheme(cur === "light" ? "dark" : "light");
      });
    }

    var bpSel = container.querySelector("[data-eco-bp-select]");
    if (bpSel) {
      bpSel.addEventListener("change", function () {
        setBlueprintTheme(bpSel.value);
      });
    }
  }

  function buildFooter(container) {
    var project = findProject(PROJECT_ID);
    var engLinks = PROJECTS.filter(function (p) { return Boolean(p.engineering); }).map(function (p) {
      return '<a href="' + escapeHtml(p.engineering) + '">' + escapeHtml(p.name) + '</a>';
    });
    container.classList.add("eco-footer");
    container.innerHTML =
      '<div class="eco-ft-in"><div class="eco-ft-row">' +
      '<nav class="eco-ft-links" aria-label="Engineering pages"><strong>Engineering</strong>' + engLinks.join("") + '</nav>' +
      '<div class="eco-ft-links">' +
        '<a href="https://cogitamus.fyi/">Cogitamus</a>' +
        '<a href="https://fari.fyi/">Fari</a>' +
        '<a href="https://catena.fyi/#collection">Collection</a>' +
        '<a href="https://github.com/WillBeebe/memoria/blob/main/AGENTS.md">Agent guide</a>' +
        '<a href="https://github.com/WillBeebe/' + escapeHtml(project.id) + '">Source on GitHub</a>' +
      '</div></div>' +
      '<p class="eco-ft-disclaimer">Catena distributed cognitive architecture · Experimental software. The cryptography has not been independently audited.</p></div>';
  }

  function copyText(text, btn) {
    var orig = btn ? btn.textContent : "";
    function done() {
      if (!btn) return;
      btn.textContent = "Copied";
      window.setTimeout(function () {
        btn.textContent = orig;
      }, 1500);
    }
    if (navigator.clipboard && navigator.clipboard.writeText) {
      navigator.clipboard.writeText(text).then(done, function () {
        fallbackCopy(text);
        done();
      });
    } else {
      fallbackCopy(text);
      done();
    }
  }

  function fallbackCopy(text) {
    var ta = document.createElement("textarea");
    ta.value = text;
    ta.style.position = "fixed";
    ta.style.opacity = "0";
    document.body.appendChild(ta);
    ta.select();
    try {
      document.execCommand("copy");
    } catch (_err) {
      /* ignore */
    }
    document.body.removeChild(ta);
  }

  function initBlueprintSheets(scope) {
    var rootEl = scope || document;
    var sheets = rootEl.querySelectorAll(".bp-sheet");
    var savedTheme = validBpTheme(document.documentElement.dataset.bpTheme);
    for (var i = 0; i < sheets.length; i++) initSingleBlueprint(sheets[i], savedTheme);
  }

  function initSingleBlueprint(sheet, defaultTheme) {
    if (sheet.dataset.bpInit === "true") return;
    sheet.dataset.bpInit = "true";

    sheet.querySelectorAll(".bp-callout-pin text").forEach(function (label) {
      label.setAttribute("dominant-baseline", "central");
      label.setAttribute("text-anchor", "middle");
    });

    var locked = sheet.dataset.bpLocked === "true";
    var initialTheme = locked
      ? validBpTheme(sheet.getAttribute("data-bp-theme") || "cyanotype")
      : validBpTheme(defaultTheme || sheet.getAttribute("data-bp-theme") || "cyanotype");
    sheet.setAttribute("data-bp-theme", initialTheme);

    var themeSlot = sheet.querySelector("[data-bp-theme-controls]");
    if (themeSlot && !themeSlot.children.length) {
      themeSlot.innerHTML = BP_THEMES.map(function (t) {
        return (
          '<button type="button" class="bp-btn" data-bp-theme-btn="' + t.id + '"' +
          ' aria-pressed="' + String(t.id === initialTheme) + '" title="' + escapeHtml(t.subtitle) + '">' +
          '<span class="bp-swatch bp-swatch-' + t.id + '" aria-hidden="true"></span>' +
          '<span>' + escapeHtml(t.label) + '</span>' +
          '</button>'
        );
      }).join("");
    }
    syncSheetToolbarButtons(sheet, initialTheme);

    var themeBtns = sheet.querySelectorAll("[data-bp-theme-btn]");
    for (var b = 0; b < themeBtns.length; b++) {
      themeBtns[b].addEventListener("click", function (ev) {
        var chosen = ev.currentTarget.getAttribute("data-bp-theme-btn");
        if (locked) setBlueprintTheme(chosen, { sheet: sheet });
        else setBlueprintTheme(chosen);
      });
    }

    var stage = sheet.querySelector(".bp-stage");
    var zoomReadout = sheet.querySelector("[data-bp-zoom-readout]");
    var zoom = 1;
    function applyZoom(nextZoom) {
      zoom = Math.max(0.75, Math.min(2.25, Math.round(nextZoom * 100) / 100));
      if (stage) {
        stage.style.width = (zoom * 100) + "%";
        stage.style.minWidth = (zoom * 840) + "px";
      }
      if (zoomReadout) zoomReadout.textContent = Math.round(zoom * 100) + "%";
    }

    var zoomIn = sheet.querySelector("[data-bp-zoom='in']");
    var zoomOut = sheet.querySelector("[data-bp-zoom='out']");
    var zoomReset = sheet.querySelector("[data-bp-zoom='reset']");
    if (zoomIn) zoomIn.addEventListener("click", function () { applyZoom(zoom + 0.25); });
    if (zoomOut) zoomOut.addEventListener("click", function () { applyZoom(zoom - 0.25); });
    if (zoomReset) zoomReset.addEventListener("click", function () { applyZoom(1); });

    var gridBtn = sheet.querySelector("[data-bp-grid-toggle]");
    if (gridBtn) {
      gridBtn.addEventListener("click", function () {
        var off = sheet.classList.toggle("bp-grid-off");
        gridBtn.setAttribute("aria-pressed", String(!off));
      });
    }

    var expandBtn = sheet.querySelector("[data-bp-expand]");
    if (expandBtn) {
      expandBtn.addEventListener("click", function () {
        var expanded = sheet.classList.toggle("is-expanded");
        expandBtn.setAttribute("aria-pressed", String(expanded));
        expandBtn.textContent = expanded ? "Close" : "Expand";
      });
    }

    if (sheet.querySelector(".bp-flow") && gridBtn) {
      var motion = document.createElement("button");
      motion.type = "button";
      motion.className = "bp-btn";
      function toggleMotion(paused) {
        sheet.classList.toggle("bp-paused", paused);
        sheet.classList.toggle("bp-playing", !paused);
        motion.textContent = paused ? "Play flow" : "Pause flow";
      }
      toggleMotion(window.matchMedia("(prefers-reduced-motion: reduce)").matches);
      motion.addEventListener("click", function () {
        toggleMotion(!sheet.classList.contains("bp-paused"));
      });
      gridBtn.after(motion);
    }

    var filterBtns = sheet.querySelectorAll("[data-bp-filter]");
    for (var f = 0; f < filterBtns.length; f++) {
      filterBtns[f].addEventListener("click", function (ev) {
        var layer = ev.currentTarget.getAttribute("data-bp-filter");
        if (layer === "all") sheet.removeAttribute("data-bp-active-layer");
        else sheet.setAttribute("data-bp-active-layer", layer);
        for (var k = 0; k < filterBtns.length; k++) {
          var isOn = filterBtns[k].getAttribute("data-bp-filter") === layer;
          filterBtns[k].setAttribute("aria-pressed", String(isOn));
          filterBtns[k].classList.toggle("is-active", isOn);
        }
      });
    }

    var callouts = sheet.querySelectorAll("[data-callout]");
    var panel = sheet.querySelector(".bp-callout-panel");
    function activateCallout(el) {
      for (var c = 0; c < callouts.length; c++) {
        callouts[c].classList.toggle("is-active", callouts[c] === el);
        callouts[c].setAttribute("aria-pressed", String(callouts[c] === el));
      }
      if (!panel || !el) return;
      var idxEl = panel.querySelector("[data-callout-out='index']");
      var titleEl = panel.querySelector("[data-callout-out='title']");
      var bodyEl = panel.querySelector("[data-callout-out='body']");
      var citeEl = panel.querySelector("[data-callout-out='cite']");
      var badgeEl = panel.querySelector("[data-callout-out='badge']");

      if (idxEl) idxEl.textContent = el.getAttribute("data-callout") || "01";
      if (titleEl) titleEl.textContent = el.getAttribute("data-callout-title") || "Component";
      if (bodyEl) bodyEl.textContent = el.getAttribute("data-callout-body") || "";
      if (citeEl) {
        var cite = el.getAttribute("data-callout-cite") || "";
        citeEl.textContent = cite;
        citeEl.hidden = !cite;
      }
      if (badgeEl) {
        var badge = el.getAttribute("data-callout-badge") || "";
        badgeEl.textContent = badge;
        badgeEl.hidden = !badge;
      }
    }

    for (var c = 0; c < callouts.length; c++) {
      (function (el) {
        if (el.dataset.calloutTitle) el.setAttribute("aria-label", el.dataset.calloutTitle);
        if (!el.hasAttribute("tabindex")) el.setAttribute("tabindex", "0");
        if (!el.hasAttribute("role")) el.setAttribute("role", "button");
        el.addEventListener("click", function () { activateCallout(el); });
        el.addEventListener("keydown", function (ev) {
          if (ev.key === "Enter" || ev.key === " ") {
            ev.preventDefault();
            activateCallout(el);
          }
        });
      })(callouts[c]);
    }
    if (callouts.length) activateCallout(callouts[0]);
  }

  function initTabsAndCopy() {
    var groups = document.querySelectorAll("[data-tab-group]");
    for (var g = 0; g < groups.length; g++) {
      (function (group) {
        var btns = group.querySelectorAll("[data-tab]");
        var panels = group.querySelectorAll("[data-tab-panel]");
        function select(id) {
          for (var i = 0; i < btns.length; i++) {
            var active = btns[i].getAttribute("data-tab") === id;
            btns[i].setAttribute("aria-selected", String(active));
            btns[i].classList.toggle("is-active", active);
          }
          for (var j = 0; j < panels.length; j++) {
            panels[j].hidden = panels[j].getAttribute("data-tab-panel") !== id;
          }
        }
        for (var b = 0; b < btns.length; b++) {
          btns[b].addEventListener("click", function (ev) {
            select(ev.currentTarget.getAttribute("data-tab"));
          });
        }
      })(groups[g]);
    }

    var copyBtns = document.querySelectorAll("[data-copy-target], .code-copy");
    for (var c = 0; c < copyBtns.length; c++) {
      copyBtns[c].addEventListener("click", function (ev) {
        var btn = ev.currentTarget;
        var targetId = btn.getAttribute("data-copy-target");
        var el = targetId ? document.getElementById(targetId) : btn.closest(".code-block").querySelector("pre");
        if (el) copyText(el.textContent, btn);
      });
    }
  }

  document.addEventListener("keydown", function (ev) {
    if (ev.key !== "Escape") return;
    var expanded = document.querySelectorAll(".bp-sheet.is-expanded");
    for (var i = 0; i < expanded.length; i++) {
      expanded[i].classList.remove("is-expanded");
      var btn = expanded[i].querySelector("[data-bp-expand]");
      if (btn) {
        btn.setAttribute("aria-pressed", "false");
        btn.textContent = "Expand";
        btn.focus();
      }
    }
  });

  function boot() {
    var header = document.querySelector("[data-catena-shell='header']");
    if (header) buildHeader(header);

    var footer = document.querySelector("[data-catena-shell='footer']");
    if (footer) buildFooter(footer);

    var defaultSig = (document.body && document.body.dataset.signatureTheme) || "dark";
    var initialSite = safeGet(SITE_THEME_KEY + "." + PROJECT_ID, safeGet(SITE_THEME_KEY, document.documentElement.getAttribute("data-theme") || defaultSig));
    setSiteTheme(initialSite);

    if (header && window.ResizeObserver) {
      new ResizeObserver(function () {
        document.documentElement.style.scrollPaddingTop = (header.offsetHeight + 12) + "px";
      }).observe(header);
    }

    var urlBp = "";
    try { urlBp = new URLSearchParams(window.location.search || "").get("bp") || ""; } catch (_e) {}
    var initialBp = validBpTheme(urlBp || safeGet(BP_THEME_KEY, document.documentElement.getAttribute("data-bp-theme") || "cyanotype"));
    setBlueprintTheme(initialBp);

    initBlueprintSheets(document);
    initTabsAndCopy();
  }

  window.CatenaEcosystem = {
    BP_THEMES: BP_THEMES,
    PROJECTS: PROJECTS,
    setSiteTheme: setSiteTheme,
    setBlueprintTheme: setBlueprintTheme,
    initBlueprintSheets: initBlueprintSheets
  };

  if (document.readyState === "loading") document.addEventListener("DOMContentLoaded", boot);
  else boot();
})();
