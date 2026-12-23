// 只增强服务端已脱敏的快照。浏览器只向本域首页取数，不用本地时钟伪造采样时间。
(() => {
  "use strict";
  const $ = (selector, parent = document) => parent.querySelector(selector);
  const list = (selector, parent = document) => Array.from(parent.querySelectorAll(selector));
  const root = document.documentElement;
  const app = $("#app");
  const pop = $("#popover");
  const storageKey = "komari.dashboard.v3";
  const slots = list("article[data-node]").map(el => el.dataset.node);
  const choices = {
    lang: ["en", "zh"], filter: ["all", ...slots], range: ["1h", "15m", "6h", "24h"],
    metric: ["auto", "ping", "compute"], table: ["metrics", "routes", "events"]
  };
  const ranges = { "15m": 900, "1h": 3600, "6h": 21600, "24h": 86400 };
  const units = ["B/s", "KiB/s", "MiB/s", "GiB/s", "TiB/s", "PiB/s", "EiB/s"];
  const reduced = matchMedia("(prefers-reduced-motion: reduce)");
  const state = { dark: false, paused: false, muted: [] };
  const t = (en, zh) => state.lang === "zh" ? zh : en;
  const selected = code => state.filter === "all" || state.filter === code;
  let pending, drag, stalled = false;
  let updated = performance.now();

  // 隐私模式可能禁止持久化，仍保留本次会话内的选择。
  function restore() {
    let saved;
    try { saved = JSON.parse(localStorage.getItem(storageKey)); } catch { /* 存储不可用 */ }
    for (const [key, options] of Object.entries(choices)) {
      state[key] = options.includes(saved?.[key]) ? saved[key] : options[0];
    }
    state.dark = saved?.dark === true;
    state.paused = saved?.paused === true;
    if (Array.isArray(saved?.muted)) {
      state.muted = list("[data-series]").map(el => el.dataset.series).filter(id => saved.muted.includes(id));
    }
  }

  function save() {
    try { localStorage.setItem(storageKey, JSON.stringify(state)); } catch { /* 存储不可用 */ }
  }

  function snapshot(doc) {
    const main = $("main#overview", doc);
    const clock = $("time", doc);
    const stamp = Date.parse(clock?.dateTime);
    if (!main || !Number.isFinite(stamp) || list("article[data-node]", main).length !== 2) throw new Error();
    const series = JSON.parse(main.dataset.telemetry);
    const totals = JSON.parse(main.dataset.summary);
    for (const key of choices.filter) {
      if (totals[key]?.Count !== (key === "all" ? 2 : 1)) throw new Error();
    }
    for (const key of choices.range) {
      if (!list("[data-series]", main).every(b => Array.isArray(series[key]?.[b.dataset.series]))) throw new Error();
    }
    return { main, clock, stamp, series, totals };
  }

  restore();
  let frame = snapshot(document);

  // 保留 SSR 英文，语言切换时只替换叶子文本，避免销毁按钮和焦点。
  function translate() {
    root.lang = t("en", "zh-CN");
    document.title = t("Komari · Node Telemetry", "Komari · 节点遥测");
    for (const el of list("[data-zh]")) {
      el.dataset.en ??= el.textContent;
      el.textContent = t(el.dataset.en, el.dataset.zh);
    }
    for (const el of list("[data-aria]")) {
      el.dataset.originalLabel ??= el.getAttribute("aria-label");
      el.setAttribute("aria-label", t(el.dataset.originalLabel, el.dataset.aria));
    }
  }

  function updateMode() {
    const s = frame.totals[state.filter];
    root.classList.toggle("dark", state.dark);
    root.classList.toggle("is-paused", state.paused);
    $('meta[name="theme-color"]').content = state.dark ? "#0b1324" : "#f5f4ef";
    $(".live-dot").classList.toggle("caution", state.paused || s.Online !== s.Count);
    $(".live-dot").classList.toggle("alert", stalled && !state.paused);
    $("#status-txt").textContent = state.paused ? t("Paused", "已暂停")
      : stalled ? t("Last snapshot", "更新中断 · 上次快照")
      : s.Online + " / " + s.Count + t(" Online", " 在线");
    $("#lbl-pause").textContent = state.paused ? t("Live", "恢复") : "5s";
    const pause = $("#btn-pause"), theme = $("#btn-theme");
    pause.title = state.paused ? t("Resume refresh", "恢复更新") : t("Pause refresh", "暂停更新");
    theme.title = state.dark ? t("Light theme", "浅色主题") : t("Dark theme", "深色主题");
    pause.setAttribute("aria-label", pause.title);
    theme.setAttribute("aria-label", theme.title);
  }

  // 临界阻尼弹簧的解析解。改变目标时保留位置和速度，低帧率或快速切换时不会发散。
  const springs = new WeakMap();
  function syncThumb(group, instant = false) {
    const active = $("button.active", group);
    if (!active) return;
    let s = springs.get(group);
    if (!s) {
      const thumb = document.createElement("span");
      thumb.className = "spring-thumb";
      thumb.setAttribute("aria-hidden", "true");
      group.prepend(thumb);
      s = { thumb, x: 0, w: 0, vx: 0, vw: 0, raf: 0 };
      springs.set(group, s);
      instant = true;
    }
    s.tx = active.offsetLeft;
    s.tw = active.offsetWidth;
    const paint = () => {
      s.thumb.style.transform = "translateX(" + s.x + "px)";
      s.thumb.style.width = s.w + "px";
    };
    const finish = () => {
      s.x = s.tx; s.w = s.tw;
      s.vx = s.vw = s.raf = 0;
      paint();
    };
    if (instant || reduced.matches) {
      cancelAnimationFrame(s.raf);
      finish();
      return;
    }
    if (s.raf || (s.x === s.tx && s.w === s.tw)) return;
    let last = performance.now();
    const step = now => {
      if (!group.isConnected) return;
      const dt = Math.max(0, now - last) / 1000;
      last = now;
      const k = 2 * Math.PI / 0.26, decay = Math.exp(-k * dt);
      for (const key of ["x", "w"]) {
        const target = s["t" + key], v = "v" + key, d = s[key] - target;
        const offset = (s[v] + k * d) * dt;
        s[key] = target + (d + offset) * decay;
        s[v] = (s[v] - k * offset) * decay;
      }
      if (Math.abs(s.x - s.tx) + Math.abs(s.w - s.tw) < 0.1 && Math.abs(s.vx) + Math.abs(s.vw) < 1) {
        finish();
      } else {
        paint();
        s.raf = requestAnimationFrame(step);
      }
    };
    s.raf = requestAnimationFrame(step);
  }

  function syncControls(metric) {
    for (const group of list(".spring-seg")) {
      const key = group.dataset.setting;
      for (const btn of list("button", group)) {
        const chosen = btn.dataset[key] === (key === "metric" ? metric : state[key]);
        btn.classList.toggle("active", chosen);
        btn.setAttribute("aria-pressed", String(chosen));
      }
      syncThumb(group);
    }
  }

  // 浮层仅用文本节点，不解析来自快照或偏好存储的 HTML。
  function part(parent, tag, className, text) {
    const child = document.createElement(tag);
    child.className = className;
    if (text != null) child.textContent = text;
    parent.append(child);
    return child;
  }

  function showPop(x, y, title, subtitle, rows) {
    pop.replaceChildren();
    const head = part(pop, "div", "pop-head");
    part(head, "span", "", title);
    part(head, "span", "", subtitle);
    for (const [name, value, tone] of rows) {
      const row = part(pop, "div", "pop-row");
      const label = part(row, "span", "pop-k");
      if (tone) part(label, "span", "swatch " + tone);
      label.append(name);
      part(row, "strong", "pop-v", value);
    }
    pop.hidden = false;
    const w = pop.offsetWidth, h = pop.offsetHeight;
    let left = x + 14;
    if (left + w > innerWidth - 8) left = x - w - 14;
    pop.style.left = Math.max(8, Math.min(innerWidth - w - 8, left)) + "px";
    pop.style.top = Math.max(8, Math.min(innerHeight - h - 8, y - h / 2)) + "px";
  }

  function hidePop() {
    pop.hidden = true;
    for (const el of list(".marker, .crosshair")) el.removeAttribute("d");
    for (const band of list(".scrub-band")) band.setAttribute("width", "0");
  }

  function bindCoverage(track) {
    const bars = list(".u-bar", track);
    const name = $(".node-code", track.closest("article")).textContent;
    function inspect(bar, x, y) {
      showPop(x, y, name, bar.dataset.rangeLabel, [
        [t("Coverage", "覆盖率"), bar.dataset.ratio],
        [t("Minutes", "分钟数"), bar.dataset.count + " / 60"]
      ]);
    }
    for (const [i, bar] of bars.entries()) {
      bar.tabIndex = i === bars.length - 1 ? 0 : -1;
      bar.setAttribute("aria-label", bar.title);
      bar.removeAttribute("title");
      bar.onpointermove = bar.onpointerdown = e => inspect(bar, e.clientX, e.clientY);
      bar.onpointerleave = bar.onblur = hidePop;
      bar.onfocus = () => {
        const r = bar.getBoundingClientRect();
        inspect(bar, r.left + r.width / 2, r.top);
      };
      bar.onkeydown = e => {
        if (e.key === "Escape") { hidePop(); return; }
        if (!["ArrowLeft", "ArrowRight"].includes(e.key)) return;
        e.preventDefault();
        const next = bars[i + (e.key === "ArrowLeft" ? -1 : 1)];
        if (next) {
          bar.tabIndex = -1;
          next.tabIndex = 0;
          next.focus();
        }
      };
    }
  }

  const fixed = n => n.toFixed(1);
  function position(pts, i, top) {
    return [600 * i / (pts.length - 1), 160 * (1 - pts[i] / top)];
  }

  // 只在连续的有效样本间画曲线。控制点不越过相邻读数，空段也不填充面积。
  function paths(values, top) {
    let line = "", area = "", segment = "", first = 0, prev;
    function close() {
      if (segment) area += segment + "L" + fixed(prev[0]) + " 160H" + fixed(first) + "Z";
      line += segment;
      segment = "";
    }
    values.forEach((v, i) => {
      if (v === null) { close(); return; }
      const [x, y] = position(values, i, top);
      if (!segment) {
        segment = "M" + fixed(x) + " " + fixed(y) + "h0";
        first = x;
      } else {
        const dx = (x - prev[0]) / 3;
        segment += "C" + [prev[0] + dx, prev[1], x - dx, y, x, y].map(fixed).join(" ");
      }
      prev = [x, y];
    });
    close();
    return { line, area };
  }

  // 使用页面快照的 UTC+8 时钟。拖选差值按时间正序算，端点缺测时不计算差值。
  function bindPlot(svg, series, top, divisor, unit) {
    const band = $(".scrub-band", svg), hair = $(".crosshair", svg);
    const duration = ranges[state.range];
    const last = Math.max(...series.map(s => s.values.length)) - 1;
    const localTime = i => new Date(frame.stamp + 8 * 3600000 - (last - i) * duration * 1000 / last)
      .toISOString().slice(11, state.range === "15m" ? 19 : 16);
    let cursor = last;
    function inspect(x, clientX, clientY) {
      cursor = Math.round(x * last / 600);
      const from = drag?.svg === svg ? drag.x : x;
      const first = Math.round(Math.min(from, x) * last / 600);
      const end = Math.round(Math.max(from, x) * last / 600);
      const diff = end !== first;
      hair.setAttribute("d", "M" + x + " 0V160");
      band.setAttribute("x", Math.min(from, x));
      band.setAttribute("width", Math.abs(x - from));
      const rows = series.map(s => {
        // 两台可能在不同时间开始采集；按同一时刻映射各自的桶，不能共用数组下标。
        const index = i => Math.round(i * (s.values.length - 1) / last);
        const at = index(cursor);
        const v = s.values[at];
        const marker = $(".marker", s.trace);
        if (v == null) marker.removeAttribute("d");
        else marker.setAttribute("d", "M" + position(s.values, at, top).join(" ") + "h0");
        const a = s.values[index(first)], b = s.values[index(end)];
        let label = "—";
        if (a != null && b != null) {
          const val = diff ? b - a : b;
          const suffix = diff && unit === "%" ? t("pp", "个百分点") : unit;
          label = (diff && val > 0 ? "+" : "") + fixed(val / divisor) + " " + suffix;
        }
        return [s.label, label, s.tone];
      });
      const when = diff ? localTime(first) + "–" + localTime(end) : localTime(cursor) + " UTC+8";
      showPop(clientX, clientY, diff ? t("Δ CHANGE", "Δ 变化") : state.range, when, rows);
    }
    function coordinate(e) {
      const r = svg.getBoundingClientRect();
      return Math.min(600, Math.max(0, (e.clientX - r.left) * 600 / r.width));
    }
    svg.onpointerdown = e => {
      if (e.button !== 0 || drag) return;
      const x = coordinate(e);
      svg.setPointerCapture(e.pointerId);
      drag = { svg, x, pointer: e.pointerId };
      inspect(x, e.clientX, e.clientY);
    };
    svg.onpointermove = e => {
      if (!drag || drag.pointer === e.pointerId) inspect(coordinate(e), e.clientX, e.clientY);
    };
    svg.onpointerup = svg.onpointercancel = svg.onlostpointercapture = e => {
      if (drag?.pointer === e.pointerId) {
        drag = undefined;
        hidePop();
      }
    };
    svg.onpointerleave = svg.onblur = () => { if (!drag) hidePop(); };
    svg.onkeydown = e => {
      if (e.key === "Escape") { hidePop(); return; }
      if (!["ArrowLeft", "ArrowRight", "Home", "End"].includes(e.key)) return;
      e.preventDefault();
      const r = svg.getBoundingClientRect();
      const i = e.key === "Home" ? 0 : e.key === "End" ? last :
        Math.min(last, Math.max(0, cursor + (e.key === "ArrowLeft" ? -1 : 1)));
      inspect(i * 600 / last, r.left + i * r.width / last, r.top + r.height / 2);
    };
  }

  function renderChart(chart) {
    const kind = chart.dataset.chart;
    const data = frame.series[state.range];
    const buttons = list("[data-series]", chart);
    const visible = buttons.filter(b => selected(b.dataset.owner));
    const hasValues = b => data[b.dataset.series].some(v => v != null);
    const enabled = b => !state.muted.includes(b.dataset.series);
    const usable = visible.filter(hasValues);
    // 跨节点切换后不能只剩关闭的曲线；保留被过滤节点的图例偏好。
    if (usable.length && !usable.some(enabled)) {
      state.muted = state.muted.filter(id => id !== usable[0].dataset.series);
    }
    const active = [];
    for (const btn of buttons) {
      const id = btn.dataset.series;
      const trace = $('[data-line="' + id + '"]', chart);
      btn.hidden = !visible.includes(btn);
      btn.disabled = !hasValues(btn);
      btn.setAttribute("aria-pressed", String(enabled(btn)));
      btn.classList.toggle("off", !enabled(btn));
      const show = !btn.hidden && !btn.disabled && enabled(btn);
      trace.toggleAttribute("hidden", !show);
      if (show) active.push({
        trace, label: btn.textContent.trim(), tone: trace.classList[1], values: data[id]
      });
    }
    const peak = Math.max(0, ...active.flatMap(s => s.values).filter(v => v != null));
    let divisor = 1, unit = kind === "compute" ? "%" : "ms";
    if (kind === "net") {
      let i = 0;
      while (i < units.length - 1 && Math.round(peak / divisor * 10) >= 10240) { divisor *= 1024; i++; }
      unit = units[i];
    }
    const ceiling = kind === "compute" ? 100 : 4 * Math.ceil(Math.max(1, peak / divisor * 1.05) / 4);
    const top = ceiling * divisor;
    $(".chart-name .pill", chart).textContent = state.range + " · " + unit;
    list(".y-axis span", chart).forEach((el, i) => { el.textContent = ceiling * (4 - i) / 4; });
    list(".x-axis span", chart).forEach((el, i) => {
      const minutes = ranges[state.range] / 60 * (3 - i) / 3;
      el.textContent = i === 3 ? t("Now", "现在") : "−" + (minutes > 60 ? minutes / 60 + "h" : minutes + "m");
    });
    const empty = $(".chart-empty", chart);
    empty.hidden = active.length > 0;
    empty.textContent = kind === "ping" ? t("No ping samples", "暂无延迟采样") : t("No samples in this range", "该时段暂无采样");
    const stats = $(".chart-stats", chart), svg = $(".chart-svg", chart);
    stats.replaceChildren();
    svg.setAttribute("tabindex", active.length ? "0" : "-1");
    if (!active.length) {
      stats.textContent = "—";
      svg.onpointerdown = svg.onpointermove = svg.onkeydown = null;
      return;
    }
    for (const s of active) {
      const { line, area } = paths(s.values, top);
      $(".curve", s.trace).setAttribute("d", line);
      $(".area", s.trace).setAttribute("d", area);
    }
    const lead = active[0];
    const values = lead.values.filter(v => v != null);
    const avg = values.reduce((a, b) => a + b, 0) / values.length;
    stats.append(lead.label + " · " + t("AVG ", "均值 "));
    part(stats, "strong", "", fixed(avg / divisor));
    stats.append(" · " + t("PEAK ", "峰值 "));
    part(stats, "strong", "", fixed(Math.max(...values) / divisor) + " " + unit);
    bindPlot(svg, active, top, divisor, unit);
  }

  function render() {
    hidePop();
    translate();
    updateMode();
    const s = frame.totals[state.filter];
    for (const el of list("[data-bind]")) el.textContent = s[el.dataset.bind];
    for (const el of list("[data-row]")) el.hidden = !selected(el.dataset.row);
    for (const el of list("[data-node]")) {
      el.hidden = !selected(el.dataset.node);
      el.classList.toggle("solo", state.filter !== "all");
    }
    $("#p50-unit").hidden = !s.First;
    $("#kpi-ping").hidden = s.RouteCount === 0;
    $("#kpi-resources").hidden = s.RouteCount > 0;
    const note = $("#history-note");
    note.hidden = s.History === "ready";
    note.textContent = s.History === "cached" ? t("Cached history", "历史缓存") : t("Awaiting history", "正在获取历史");
    for (const el of list(".t-panel")) el.hidden = el.id !== "tp-" + state.table;
    $("#tp-routes .empty-row").hidden = s.RouteCount !== 0;
    $("#tp-events .empty-row").hidden = s.EventCount !== 0;
    const hasPing = slots.some(code => selected(code) &&
      frame.series[state.range][code + "-rtt"].some(v => v != null));
    const metric = state.metric === "auto" ? (hasPing ? "ping" : "compute") : state.metric;
    syncControls(metric);
    for (const el of list("[data-chart]")) {
      el.hidden = !["net", metric].includes(el.dataset.chart);
      if (!el.hidden) renderChart(el);
    }
  }

  // 保留页头、键盘焦点和表格横向位置；正在拖选时不替换指针所在的 SVG。
  function mount(next) {
    const left = list(".table-scroll").map(el => el.scrollLeft);
    const focusable = "button, .chart-svg, .u-bar, .table-scroll";
    const index = list(focusable, frame.main).indexOf(document.activeElement);
    frame.clock.replaceWith(next.clock);
    frame.main.replaceWith(next.main);
    frame = next;
    for (const track of list(".uptime-track")) bindCoverage(track);
    render();
    list(".table-scroll").forEach((el, i) => { el.scrollLeft = left[i]; });
    if (index !== -1) list(focusable, frame.main)[index]?.focus({ preventScroll: true });
  }

  function abort() {
    pending?.abort();
    pending = undefined;
  }

  async function refresh() {
    if (state.paused || document.hidden || drag || pending) return;
    const controller = new AbortController();
    pending = controller;
    const timeout = setTimeout(() => controller.abort(), 4500);
    try {
      const response = await fetch("/", {
        credentials: "omit", cache: "no-store", redirect: "error", signal: controller.signal
      });
      if (!response.ok) throw new Error();
      const next = snapshot(new DOMParser().parseFromString(await response.text(), "text/html"));
      if (state.paused || drag || pending !== controller) return;
      if (next.stamp < frame.stamp || (next.stamp === frame.stamp && performance.now() - updated > 15000)) {
        throw new Error();
      }
      stalled = false;
      if (next.stamp > frame.stamp) {
        updated = performance.now();
        mount(next);
      } else {
        updateMode();
      }
    } catch {
      if (pending === controller) {
        stalled = true;
        updateMode();
      }
    } finally {
      clearTimeout(timeout);
      if (pending === controller) pending = undefined;
    }
  }

  app.addEventListener("click", e => {
    const btn = e.target.closest("button");
    if (!btn || btn.disabled) return;
    const group = btn.closest(".spring-seg");
    if (group) {
      const key = group.dataset.setting;
      state[key] = btn.dataset[key];
      render();
    } else if (btn.dataset.series) {
      const id = btn.dataset.series;
      if (state.muted.includes(id)) {
        state.muted = state.muted.filter(s => s !== id);
      } else {
        const pendingLines = list('button:not([hidden]):enabled[aria-pressed="true"]', btn.parentElement);
        if (pendingLines.length <= 1) return;
        state.muted.push(id);
      }
      hidePop();
      renderChart(btn.closest(".chart-plate"));
    } else if (btn.id === "btn-pause") {
      state.paused = !state.paused;
      abort();
      updateMode();
      if (!state.paused) refresh();
    } else if (btn.id === "btn-theme") {
      state.dark = !state.dark;
      updateMode();
    }
    save();
  });

  document.addEventListener("visibilitychange", () => {
    if (document.hidden) {
      abort();
      drag = undefined;
      hidePop();
    } else {
      refresh();
    }
  });
  window.addEventListener("pageshow", event => { if (event.persisted) refresh(); });
  window.addEventListener("resize", () => {
    if (!drag) hidePop();
    list(".spring-seg").forEach(group => syncThumb(group, true));
  });
  window.addEventListener("scroll", () => { if (!drag) hidePop(); }, { passive: true });
  root.classList.add("enhanced");
  for (const track of list(".uptime-track")) bindCoverage(track);
  render();
  setInterval(refresh, 5000);
})();
