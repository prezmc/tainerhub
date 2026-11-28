// TainerHub site: mobile menu, copy buttons and the screenshot carousel.
(function () {
  "use strict";

  // Mobile menu
  var toggle = document.querySelector(".nav-toggle");
  var links = document.getElementById("nav-links");
  if (toggle && links) {
    toggle.addEventListener("click", function () {
      var open = links.classList.toggle("open");
      toggle.setAttribute("aria-expanded", String(open));
    });
    links.addEventListener("click", function (e) {
      if (e.target.closest("a")) {
        links.classList.remove("open");
        toggle.setAttribute("aria-expanded", "false");
      }
    });
  }

  // Copy buttons
  document.querySelectorAll("[data-copy]").forEach(function (btn) {
    btn.addEventListener("click", function () {
      var text = btn.getAttribute("data-copy");
      var done = function () {
        btn.textContent = "Copied";
        btn.classList.add("done");
        setTimeout(function () { btn.textContent = "Copy"; btn.classList.remove("done"); }, 1600);
      };
      if (navigator.clipboard && window.isSecureContext) {
        navigator.clipboard.writeText(text).then(done, function () {});
      } else {
        var ta = document.createElement("textarea");
        ta.value = text;
        ta.setAttribute("readonly", "");
        ta.style.position = "absolute";
        ta.style.left = "-9999px";
        document.body.appendChild(ta);
        ta.select();
        try { document.execCommand("copy"); done(); } catch (e) { /* ignore */ }
        document.body.removeChild(ta);
      }
    });
  });

  var reduce = window.matchMedia("(prefers-reduced-motion: reduce)").matches;

  // Reveal sections as they scroll into view
  if ("IntersectionObserver" in window && !reduce) {
    var groups = [".section-head", ".stats li", ".card", ".carousel", ".phone-row", ".arch", ".how", ".sec", ".needs", ".steps li", ".doc", ".final .wrap > *"];
    var ro = new IntersectionObserver(function (entries) {
      entries.forEach(function (en) { if (en.isIntersecting) { en.target.classList.add("in"); ro.unobserve(en.target); } });
    }, { rootMargin: "0px 0px -8% 0px", threshold: 0.08 });
    groups.forEach(function (sel) {
      document.querySelectorAll(sel).forEach(function (el, i) {
        el.classList.add("reveal");
        el.style.setProperty("--d", (Math.min(i, 5) * 0.06) + "s");
        ro.observe(el);
      });
    });
  } else {
    document.documentElement.classList.remove("js");
  }

  // Feature cards: spotlight follows the cursor
  document.querySelectorAll(".card").forEach(function (card) {
    card.addEventListener("pointermove", function (e) {
      var r = card.getBoundingClientRect();
      card.style.setProperty("--mx", (e.clientX - r.left) + "px");
      card.style.setProperty("--my", (e.clientY - r.top) + "px");
    });
  });

  // Nav: mark the section in view
  if ("IntersectionObserver" in window) {
    var navLinks = {};
    document.querySelectorAll('.nav-links a[href^="#"]').forEach(function (a) { navLinks[a.getAttribute("href").slice(1)] = a; });
    var so = new IntersectionObserver(function (entries) {
      entries.forEach(function (en) {
        if (!en.isIntersecting) return;
        Object.keys(navLinks).forEach(function (k) { navLinks[k].classList.remove("active"); });
        var a = navLinks[en.target.id];
        if (a) a.classList.add("active");
      });
    }, { rootMargin: "-45% 0px -50% 0px" });
    document.querySelectorAll("main > section").forEach(function (el) { so.observe(el); });
  }

  // Carousel
  var root = document.querySelector("[data-carousel]");
  if (!root) return;
  var track = root.querySelector(".carousel-track");
  var slides = Array.prototype.slice.call(root.querySelectorAll(".slide"));
  var tabs = root.querySelector(".carousel-tabs");
  var dots = root.querySelector(".carousel-dots");
  var viewport = root.querySelector(".carousel-viewport");
  var frameTitle = root.querySelector(".carousel-frame span");
  var index = 0;
  var timer = null;
  var DELAY = 5500;

  slides.forEach(function (slide, i) {
    slide.setAttribute("role", "tabpanel");
    slide.setAttribute("aria-roledescription", "slide");
    slide.id = "slide-" + i;
    var b = document.createElement("button");
    b.type = "button";
    b.setAttribute("role", "tab");
    b.setAttribute("aria-controls", slide.id);
    b.textContent = slide.getAttribute("data-tab");
    b.addEventListener("click", function () { go(i); stop(); });
    tabs.appendChild(b);
    dots.appendChild(document.createElement("span"));
  });

  function go(i) {
    index = (i + slides.length) % slides.length;
    track.style.transform = "translateX(" + (-100 * index) + "%)";
    slides.forEach(function (s, j) {
      s.setAttribute("aria-hidden", String(j !== index));
      var img = s.querySelector("img");
      if (Math.abs(j - index) <= 1 && img) img.loading = "eager";
    });
    Array.prototype.forEach.call(tabs.children, function (b, j) {
      b.setAttribute("aria-selected", String(j === index));
      b.tabIndex = j === index ? 0 : -1;
      if (j === index && tabs.scrollWidth > tabs.clientWidth) {
        tabs.scrollTo({ left: b.offsetLeft - tabs.clientWidth / 2 + b.offsetWidth / 2, behavior: reduce ? "auto" : "smooth" });
      }
    });
    Array.prototype.forEach.call(dots.children, function (d, j) { d.classList.toggle("on", j === index); });
    if (frameTitle) frameTitle.textContent = "tainerhub · " + slides[index].getAttribute("data-tab");
  }
  function start() { if (!reduce && !timer) timer = setInterval(function () { go(index + 1); }, DELAY); }
  function stop() { clearInterval(timer); timer = null; }

  root.querySelector(".prev").addEventListener("click", function () { go(index - 1); stop(); });
  root.querySelector(".next").addEventListener("click", function () { go(index + 1); stop(); });
  tabs.addEventListener("keydown", function (e) {
    if (e.key === "ArrowRight" || e.key === "ArrowLeft") {
      e.preventDefault();
      go(index + (e.key === "ArrowRight" ? 1 : -1));
      stop();
      tabs.children[index].focus();
    }
  });
  root.addEventListener("mouseenter", stop);
  root.addEventListener("focusin", stop);

  // Swipe
  var x0 = null;
  viewport.addEventListener("touchstart", function (e) { x0 = e.touches[0].clientX; stop(); }, { passive: true });
  viewport.addEventListener("touchend", function (e) {
    if (x0 === null) return;
    var dx = e.changedTouches[0].clientX - x0;
    if (Math.abs(dx) > 40) go(index + (dx < 0 ? 1 : -1));
    x0 = null;
  });

  // Autoplay only while the carousel is on screen.
  if ("IntersectionObserver" in window) {
    new IntersectionObserver(function (entries) {
      entries.forEach(function (en) { if (en.isIntersecting) start(); else stop(); });
    }, { threshold: 0.4 }).observe(root);
  }

  go(0);
})();
