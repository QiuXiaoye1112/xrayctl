(function () {
  "use strict";

  var SCENES = {
    dawn: {
      caption: "一湖静水，收下群山的晨雾与第一道侧光。",
      elev: "2,840 m",
      temp: "9 °C",
      wind: "2.4 m/s",
      vis: "18 km"
    },
    dusk: {
      caption: "日落前的二十分钟，西坡的冷杉与云底同时泛红。",
      elev: "2,840 m",
      temp: "4 °C",
      wind: "4.1 m/s",
      vis: "12 km"
    },
    night: {
      caption: "山谷熄灯以后，水面倒映着猎户座与更远的银灰脊线。",
      elev: "2,840 m",
      temp: "-2 °C",
      wind: "1.6 m/s",
      vis: "24 km"
    }
  };

  function initMobileNav() {
    var btn = document.querySelector(".nav-toggle");
    var nav = document.getElementById("primary-nav");
    if (!btn || !nav) return;
    btn.addEventListener("click", function () {
      var open = nav.classList.toggle("open");
      btn.setAttribute("aria-expanded", String(open));
      btn.textContent = open ? "收起" : "菜单";
    });
  }

  function initSceneSwitcher() {
    var frame = document.querySelector(".landscape-frame[data-scene]");
    var buttons = document.querySelectorAll(".scene-btn[data-set-scene]");
    if (!frame || !buttons.length) return;

    var caption = document.getElementById("scene-caption");
    var elev = document.getElementById("metric-elev");
    var temp = document.getElementById("metric-temp");
    var wind = document.getElementById("metric-wind");
    var vis = document.getElementById("metric-vis");

    function apply(name) {
      var data = SCENES[name] || SCENES.dawn;
      frame.setAttribute("data-scene", name);
      if (caption) caption.textContent = data.caption;
      if (elev) elev.textContent = data.elev;
      if (temp) temp.textContent = data.temp;
      if (wind) wind.textContent = data.wind;
      if (vis) vis.textContent = data.vis;
      buttons.forEach(function (b) {
        b.setAttribute("aria-pressed", String(b.getAttribute("data-set-scene") === name));
      });
    }

    var saved = "dawn";
    try {
      var raw = window.localStorage.getItem("mountain-scene");
      if (raw && SCENES[raw]) saved = raw;
    } catch (_) {}
    apply(saved);

    buttons.forEach(function (btn) {
      btn.addEventListener("click", function () {
        var next = btn.getAttribute("data-set-scene");
        if (!SCENES[next]) return;
        apply(next);
        try {
          window.localStorage.setItem("mountain-scene", next);
        } catch (_) {}
      });
    });
  }

  function initJournalFilter() {
    var buttons = document.querySelectorAll(".filter-btn[data-filter]");
    var items = document.querySelectorAll(".journal-row[data-category]");
    if (!buttons.length || !items.length) return;

    buttons.forEach(function (btn) {
      btn.addEventListener("click", function () {
        var filter = btn.getAttribute("data-filter");
        buttons.forEach(function (b) {
          b.setAttribute("aria-pressed", String(b === btn));
        });
        items.forEach(function (item) {
          var show = filter === "all" || item.getAttribute("data-category") === filter;
          item.hidden = !show;
        });
      });
    });
  }

  function initReadingProgress() {
    var bar = document.querySelector(".reading-progress");
    var prose = document.querySelector(".prose");
    if (!bar || !prose) return;

    function update() {
      var rect = prose.getBoundingClientRect();
      var total = Math.max(1, rect.height - window.innerHeight * 0.65);
      var passed = Math.min(total, Math.max(0, -rect.top + window.innerHeight * 0.15));
      bar.style.width = ((passed / total) * 100).toFixed(1) + "%";
    }

    update();
    window.addEventListener("scroll", update, { passive: true });
    window.addEventListener("resize", update, { passive: true });
  }

  function initLightbox() {
    var modal = document.getElementById("plate-lightbox");
    var triggers = document.querySelectorAll(".plate-trigger[data-plate-src]");
    if (!modal || !triggers.length) return;

    var img = modal.querySelector(".lightbox-body img");
    var title = modal.querySelector(".lightbox-title");
    var caption = modal.querySelector(".lightbox-caption");
    var closeBtn = modal.querySelector(".lightbox-close");
    var lastTrigger = null;

    function close() {
      modal.hidden = true;
      document.body.style.overflow = "";
      if (lastTrigger) {
        lastTrigger.focus();
        lastTrigger = null;
      }
    }

    triggers.forEach(function (btn) {
      btn.addEventListener("click", function () {
        lastTrigger = btn;
        img.src = btn.getAttribute("data-plate-src");
        img.alt = btn.getAttribute("data-plate-title") || "";
        title.textContent = btn.getAttribute("data-plate-title") || "";
        caption.textContent = btn.getAttribute("data-plate-caption") || "";
        modal.hidden = false;
        document.body.style.overflow = "hidden";
        closeBtn.focus();
      });
    });

    closeBtn.addEventListener("click", close);
    modal.addEventListener("click", function (e) {
      if (e.target === modal) close();
    });
    document.addEventListener("keydown", function (e) {
      if (e.key === "Escape" && !modal.hidden) close();
    });
  }

  document.addEventListener("DOMContentLoaded", function () {
    initMobileNav();
    initSceneSwitcher();
    initJournalFilter();
    initReadingProgress();
    initLightbox();
  });
})();
