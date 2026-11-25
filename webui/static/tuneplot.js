// 3D surface and curve plots for the tune page. They are drawn on a plain 2D
// canvas with no library: the server's CSP allows only its own files, and the
// laptop is often offline on the WiCAN hotspot.
//
// tunePlot.draw(canvas, data) paints one map plane. data is
//   { mode: '3d' | 'curves', nx, ny, value(r, c), xValue(c), yValue(r),
//     xLabel(c), yLabel(r), zLabel(v), xName, yName, zName,
//     selected(r, c), changed(r, c) }
// or, for several curves of a family on one plot,
//   { mode: 'overlay', groups, series: [{ id, name, group, dashed, active, n,
//     x(c), y(c), changed(c) }], xLabel(v), zLabel(v), xName, zName, selected(c) }
// where each series has its own X breakpoints and only the active one has a
// selection. After a draw, tunePlot.pick(x, y) returns the nearest cell
// {r, c}, with the series id in an overlay.

const tunePlot = (() => {
  const view = { yaw: -0.65, pitch: 0.5, zoom: 1 };
  let points = []; // screen positions of the cells, for picking
  let hover = null;

  const heat = (t, light = 46, alpha = 1) => `hsl(${220 - 220 * t} 78% ${light}% / ${alpha})`;
  const theme = (name) => getComputedStyle(document.documentElement).getPropertyValue(name).trim() || '#888';

  function fit(canvas) {
    const box = canvas.getBoundingClientRect();
    const dpr = window.devicePixelRatio || 1;
    const w = Math.max(1, Math.round(box.width * dpr));
    const h = Math.max(1, Math.round(box.height * dpr));
    if (canvas.width !== w || canvas.height !== h) {
      canvas.width = w;
      canvas.height = h;
    }
    const ctx = canvas.getContext('2d');
    ctx.setTransform(dpr, 0, 0, dpr, 0, 0);
    ctx.clearRect(0, 0, box.width, box.height);
    return [ctx, box.width, box.height];
  }

  function range(d) {
    let lo = Infinity;
    let hi = -Infinity;
    for (let r = 0; r < d.ny; r++) {
      for (let c = 0; c < d.nx; c++) {
        const v = d.value(r, c);
        if (v < lo) lo = v;
        if (v > hi) hi = v;
      }
    }
    return [lo, hi];
  }

  // ticks picks up to n evenly spaced indexes of an axis, always with both ends.
  function ticks(count, n) {
    const out = [];
    const steps = Math.min(n, count) - 1;
    for (let i = 0; i <= steps; i++) out.push(Math.round((i * (count - 1)) / Math.max(1, steps)));
    return [...new Set(out)];
  }

  function markers(ctx, d) {
    const primary = theme('--color-primary');
    const warning = theme('--color-warning');
    for (const p of points) {
      if (p.s ? p.s.changed(p.c) : d.changed(p.r, p.c)) {
        ctx.beginPath();
        ctx.arc(p.x, p.y, 2.5, 0, 2 * Math.PI);
        ctx.fillStyle = warning;
        ctx.fill();
      }
      if (p.s ? p.s.active && d.selected(p.c) : d.selected(p.r, p.c)) {
        ctx.beginPath();
        ctx.arc(p.x, p.y, 4, 0, 2 * Math.PI);
        ctx.fillStyle = '#fff';
        ctx.fill();
        ctx.lineWidth = 2;
        ctx.strokeStyle = primary;
        ctx.stroke();
      }
    }
    if (hover) {
      const p = points.find((q) => q.r === hover.r && q.c === hover.c && q.id === hover.id);
      if (p) {
        ctx.beginPath();
        ctx.arc(p.x, p.y, 6.5, 0, 2 * Math.PI);
        ctx.lineWidth = 1.5;
        ctx.strokeStyle = '#fff';
        ctx.stroke();
      }
    }
  }

  function surface(ctx, W, H, d) {
    const [lo, hi] = range(d);
    const span = hi - lo || 1;
    const height = 0.62; // the surface's height against its 1 x 1 footprint
    const cy = Math.cos(view.yaw);
    const sy = Math.sin(view.yaw);
    const cp = Math.cos(view.pitch);
    const sp = Math.sin(view.pitch);
    const size = Math.min(W, H) * 0.56 * view.zoom; // leaves room for the axis labels
    const distance = 3.2;
    // Model (u across X, v across Y, w up) to the screen: turn about the
    // vertical axis, tilt toward the viewer, then apply perspective.
    const project = (u, v, w) => {
      const x = u * cy - v * sy;
      const y = u * sy + v * cy;
      const depth = y * cp - w * sp;
      const up = y * sp + w * cp;
      const f = distance / (distance + depth);
      return [W / 2 + x * f * size, H * 0.5 - up * f * size, depth];
    };
    const U = (c) => c / (d.nx - 1) - 0.5;
    const V = (r) => r / (d.ny - 1) - 0.5;
    const T = (v) => (v - lo) / span;
    const floor = -height / 2 - 0.06;

    const text = theme('--color-base-content');
    ctx.font = '11px ui-monospace, SFMono-Regular, Menlo, monospace';

    // The floor, drawn first so the surface covers it.
    const corners = [[-0.5, -0.5], [0.5, -0.5], [0.5, 0.5], [-0.5, 0.5]].map(([u, v]) => project(u, v, floor));
    ctx.beginPath();
    corners.forEach(([x, y], i) => (i ? ctx.lineTo(x, y) : ctx.moveTo(x, y)));
    ctx.closePath();
    ctx.globalAlpha = 0.07;
    ctx.fillStyle = text;
    ctx.fill();
    ctx.globalAlpha = 0.35;
    ctx.strokeStyle = text;
    ctx.lineWidth = 1;
    ctx.stroke();

    // Project every cell once.
    const P = [];
    points = [];
    for (let r = 0; r < d.ny; r++) {
      P.push([]);
      for (let c = 0; c < d.nx; c++) {
        const t = hi === lo ? 0.5 : T(d.value(r, c));
        const p = project(U(c), V(r), (t - 0.5) * height);
        P[r].push({ x: p[0], y: p[1], depth: p[2], t });
        points.push({ r, c, x: p[0], y: p[1] });
      }
    }

    // One quad per four neighbouring cells, painted far to near. A height
    // field viewed from above its floor sorts correctly this way.
    const light = [-0.42, -0.5, 0.76];
    const quads = [];
    for (let r = 0; r < d.ny - 1; r++) {
      for (let c = 0; c < d.nx - 1; c++) {
        const a = P[r][c];
        const b = P[r][c + 1];
        const e = P[r + 1][c + 1];
        const f = P[r + 1][c];
        const du = 1 / (d.nx - 1);
        const dv = 1 / (d.ny - 1);
        const dw1 = (b.t - a.t) * height;
        const dw2 = (f.t - a.t) * height;
        const n = [-dw1 * dv, -du * dw2, du * dv]; // normal of the quad's first corner
        const len = Math.hypot(n[0], n[1], n[2]) || 1;
        const lit = Math.max(0, (n[0] * light[0] + n[1] * light[1] + n[2] * light[2]) / len);
        quads.push({ a, b, e, f, depth: (a.depth + b.depth + e.depth + f.depth) / 4, t: (a.t + b.t + e.t + f.t) / 4, lit });
      }
    }
    quads.sort((p, q) => q.depth - p.depth);
    ctx.globalAlpha = 1;
    ctx.lineWidth = 0.75;
    ctx.lineJoin = 'round';
    for (const q of quads) {
      ctx.beginPath();
      ctx.moveTo(q.a.x, q.a.y);
      ctx.lineTo(q.b.x, q.b.y);
      ctx.lineTo(q.e.x, q.e.y);
      ctx.lineTo(q.f.x, q.f.y);
      ctx.closePath();
      ctx.fillStyle = heat(q.t, 26 + 30 * q.lit);
      ctx.fill();
      ctx.strokeStyle = 'rgb(0 0 0 / 0.45)';
      ctx.stroke();
    }

    // Axis labels on the floor edges nearest the viewer, and a height scale
    // on the corner that sits furthest left on screen.
    ctx.fillStyle = text;
    ctx.globalAlpha = 0.7;
    ctx.textBaseline = 'middle';
    const label = (str, u, v, w, align) => {
      const [x, y] = project(u, v, w);
      ctx.textAlign = align || 'center';
      ctx.fillText(str, x, y);
    };
    const nearV = project(0, -0.5, floor)[2] < project(0, 0.5, floor)[2] ? -0.5 : 0.5;
    const nearU = project(-0.5, 0, floor)[2] < project(0.5, 0, floor)[2] ? -0.5 : 0.5;
    const many = Math.max(2, Math.min(6, Math.floor(size / 50))); // fewer ticks on a small plot
    for (const c of ticks(d.nx, many)) label(d.xLabel(c), U(c), nearV * 1.16, floor);
    for (const r of ticks(d.ny, many)) label(d.yLabel(r), nearU * 1.2, V(r), floor);
    ctx.globalAlpha = 0.95;
    label(d.xName, 0, nearV * 1.4, floor);
    label(d.yName, nearU * 1.5, 0, floor);
    const post = [[-0.5, -0.5], [0.5, -0.5], [0.5, 0.5], [-0.5, 0.5]]
      .map(([u, v]) => ({ u, v, x: project(u, v, floor)[0] }))
      .sort((p, q) => p.x - q.x)[0];
    const foot = project(post.u, post.v, -height / 2);
    const top = project(post.u, post.v, height / 2);
    ctx.globalAlpha = 0.35;
    ctx.beginPath();
    ctx.moveTo(foot[0], foot[1]);
    ctx.lineTo(top[0], top[1]);
    ctx.stroke();
    ctx.globalAlpha = 0.7;
    ctx.textAlign = 'right';
    // Right-aligned beside the post, but never off the canvas's left edge.
    const beside = (str, x, y) => ctx.fillText(str, Math.max(x - 6, ctx.measureText(str).width + 4), y);
    beside(d.zLabel(lo), foot[0], foot[1]);
    beside(d.zLabel(hi), top[0], top[1]);
    ctx.globalAlpha = 0.95;
    beside(d.zName, top[0], top[1] - 15);
    ctx.globalAlpha = 1;

    markers(ctx, d);
  }

  // nice returns a round step that divides span into about n parts.
  function nice(span, n) {
    const raw = span / n || 1;
    const mag = 10 ** Math.floor(Math.log10(raw));
    const lead = raw / mag;
    return (lead >= 5 ? 5 : lead >= 2 ? 2 : 1) * mag;
  }

  function curves(ctx, W, H, d) {
    const [lo, hi] = range(d);
    const pad = (hi - lo) * 0.06 || 1;
    const y0 = lo - pad;
    const y1 = hi + pad;
    const x0 = d.xValue(0);
    const x1 = d.xValue(d.nx - 1);
    const left = 60;
    const right = 16;
    const top = 14;
    const bottom = 44;
    const X = (v) => left + ((v - x0) / (x1 - x0 || 1)) * (W - left - right);
    const Y = (v) => H - bottom - ((v - y0) / (y1 - y0)) * (H - top - bottom);
    const text = theme('--color-base-content');
    ctx.font = '11px ui-monospace, SFMono-Regular, Menlo, monospace';
    ctx.lineWidth = 1;
    ctx.strokeStyle = text;
    ctx.fillStyle = text;

    const stepY = nice(y1 - y0, 6);
    ctx.textAlign = 'right';
    ctx.textBaseline = 'middle';
    for (let v = Math.ceil(y0 / stepY) * stepY; v <= y1; v += stepY) {
      ctx.globalAlpha = 0.12;
      ctx.beginPath();
      ctx.moveTo(left, Y(v));
      ctx.lineTo(W - right, Y(v));
      ctx.stroke();
      ctx.globalAlpha = 0.7;
      ctx.fillText(d.zLabel(v), left - 8, Y(v));
    }
    ctx.textAlign = 'center';
    ctx.textBaseline = 'top';
    for (const c of ticks(d.nx, Math.max(2, Math.floor((W - left - right) / 70)))) {
      ctx.globalAlpha = 0.12;
      ctx.beginPath();
      ctx.moveTo(X(d.xValue(c)), top);
      ctx.lineTo(X(d.xValue(c)), H - bottom);
      ctx.stroke();
      ctx.globalAlpha = 0.7;
      ctx.fillText(d.xLabel(c), X(d.xValue(c)), H - bottom + 8);
    }
    ctx.globalAlpha = 0.95;
    ctx.fillText(d.xName, (left + W - right) / 2, H - 16);
    ctx.textAlign = 'left';
    ctx.fillText(d.zName, 8, 0);

    // One line per row. A few rows get distinct colours and a legend; many
    // rows shade from the first to the last.
    const few = d.ny <= 8;
    const colour = (r) => (few ? `hsl(${(r * 360) / d.ny + 200} 80% 62%)` : heat(r / Math.max(1, d.ny - 1), 58));
    points = [];
    ctx.globalAlpha = 1;
    ctx.lineJoin = 'round';
    for (let r = 0; r < d.ny; r++) {
      ctx.beginPath();
      for (let c = 0; c < d.nx; c++) {
        const x = X(d.xValue(c));
        const y = Y(d.value(r, c));
        if (c) ctx.lineTo(x, y); else ctx.moveTo(x, y);
        points.push({ r, c, x, y });
      }
      ctx.strokeStyle = colour(r);
      ctx.lineWidth = few ? 2 : 1.25;
      ctx.stroke();
      if (few) {
        ctx.fillStyle = colour(r);
        for (let c = 0; c < d.nx; c++) {
          ctx.beginPath();
          ctx.arc(X(d.xValue(c)), Y(d.value(r, c)), 2.5, 0, 2 * Math.PI);
          ctx.fill();
        }
      }
    }
    if (few) {
      ctx.textAlign = 'right';
      ctx.textBaseline = 'middle';
      for (let r = 0; r < d.ny; r++) {
        ctx.fillStyle = colour(r);
        ctx.fillText(`${d.yName} ${d.yLabel(r)}`, W - right - 4, top + 8 + 15 * r);
      }
    }
    markers(ctx, d);
  }

  // overlay draws a family's curves on shared axes: the active one thick with
  // its points, the others thinner, a downshift or OFF line dashed, and a
  // legend in the corner with more room.
  function overlay(ctx, W, H, d) {
    let x0 = Infinity, x1 = -Infinity, lo = Infinity, hi = -Infinity;
    for (const s of d.series) {
      for (let c = 0; c < s.n; c++) {
        const x = s.x(c);
        const y = s.y(c);
        x0 = Math.min(x0, x); x1 = Math.max(x1, x);
        lo = Math.min(lo, y); hi = Math.max(hi, y);
      }
    }
    const pad = (hi - lo) * 0.06 || 1;
    const y0 = lo - pad;
    const y1 = hi + pad;
    const left = 60;
    const right = 16;
    const top = 14;
    const bottom = 44;
    const X = (v) => left + ((v - x0) / (x1 - x0 || 1)) * (W - left - right);
    const Y = (v) => H - bottom - ((v - y0) / (y1 - y0)) * (H - top - bottom);
    const text = theme('--color-base-content');
    ctx.font = '11px ui-monospace, SFMono-Regular, Menlo, monospace';
    ctx.lineWidth = 1;
    ctx.strokeStyle = text;
    ctx.fillStyle = text;

    const grid = (v0, v1, n, line, label) => {
      const step = nice(v1 - v0, n);
      for (let v = Math.ceil(v0 / step) * step; v <= v1 + step * 1e-9; v += step) {
        ctx.globalAlpha = 0.12;
        ctx.beginPath();
        line(v);
        ctx.stroke();
        ctx.globalAlpha = 0.7;
        label(v);
      }
    };
    ctx.textAlign = 'right';
    ctx.textBaseline = 'middle';
    grid(y0, y1, 6, (v) => { ctx.moveTo(left, Y(v)); ctx.lineTo(W - right, Y(v)); }, (v) => ctx.fillText(d.zLabel(v), left - 8, Y(v)));
    ctx.textAlign = 'center';
    ctx.textBaseline = 'top';
    grid(x0, x1, Math.max(2, Math.floor((W - left - right) / 70)), (v) => { ctx.moveTo(X(v), top); ctx.lineTo(X(v), H - bottom); },
      (v) => ctx.fillText(d.xLabel(v), X(v), H - bottom + 8));
    ctx.globalAlpha = 0.95;
    ctx.fillText(d.xName, (left + W - right) / 2, H - 16);
    ctx.textAlign = 'left';
    ctx.fillText(d.zName, 8, 0);

    const color = (s) => `hsl(${(s.group * 360) / Math.max(1, d.groups) + 200} 80% 62%)`;
    points = [];
    ctx.lineJoin = 'round';
    for (const s of [...d.series.filter((s) => !s.active), ...d.series.filter((s) => s.active)]) {
      ctx.beginPath();
      for (let c = 0; c < s.n; c++) {
        const x = X(s.x(c));
        const y = Y(s.y(c));
        if (c) ctx.lineTo(x, y); else ctx.moveTo(x, y);
        points.push({ r: 0, c, x, y, id: s.id, s });
      }
      ctx.setLineDash(s.dashed ? [6, 4] : []);
      ctx.globalAlpha = s.active ? 1 : 0.75;
      ctx.strokeStyle = color(s);
      ctx.lineWidth = s.active ? 2.75 : 1.5;
      ctx.stroke();
      if (s.active) {
        ctx.setLineDash([]);
        ctx.fillStyle = color(s);
        for (let c = 0; c < s.n; c++) {
          ctx.beginPath();
          ctx.arc(X(s.x(c)), Y(s.y(c)), 3, 0, 2 * Math.PI);
          ctx.fill();
        }
      }
    }
    ctx.setLineDash([]);
    ctx.globalAlpha = 1;

    // The legend: one column, in the top corner whose lines leave more room,
    // and none on a plot too short for it.
    const rowH = 14;
    const width = Math.max(...d.series.map((s) => ctx.measureText(s.name).width)) + 30;
    const height = d.series.length * rowH + 8;
    if (top + height > H - bottom) {
      markers(ctx, d);
      return;
    }
    const corner = (x) => d.series.reduce((n, s) => n + [...Array(s.n).keys()].filter((c) => Math.abs(X(s.x(c)) - x) < width && Y(s.y(c)) < top + height).length, 0);
    const lx = corner(left + 4 + width / 2) <= corner(W - right - 4 - width / 2) ? left + 4 : W - right - 4 - width;
    ctx.globalAlpha = 0.85;
    ctx.fillStyle = theme('--color-base-100');
    ctx.fillRect(lx, top, width, height);
    ctx.globalAlpha = 1;
    ctx.textAlign = 'left';
    ctx.textBaseline = 'middle';
    d.series.forEach((s, i) => {
      const y = top + 4 + rowH * i + rowH / 2;
      ctx.beginPath();
      ctx.setLineDash(s.dashed ? [4, 3] : []);
      ctx.moveTo(lx + 4, y);
      ctx.lineTo(lx + 22, y);
      ctx.strokeStyle = color(s);
      ctx.lineWidth = s.active ? 2.75 : 1.5;
      ctx.stroke();
      ctx.setLineDash([]);
      ctx.fillStyle = s.active ? text : color(s);
      ctx.font = `${s.active ? 'bold ' : ''}11px ui-monospace, SFMono-Regular, Menlo, monospace`;
      ctx.fillText(s.name, lx + 26, y);
    });
    ctx.font = '11px ui-monospace, SFMono-Regular, Menlo, monospace';
    markers(ctx, d);
  }

  function draw(canvas, d) {
    const [ctx, W, H] = fit(canvas);
    if (!d || W < 40 || H < 40) return;
    if (d.mode === 'overlay') overlay(ctx, W, H, d);
    else if (d.mode === 'curves') curves(ctx, W, H, d);
    else surface(ctx, W, H, d);
  }

  // pick returns the cell drawn nearest to a canvas position, within reach px.
  function pick(x, y, reach = 16) {
    let best = null;
    let bestD = reach * reach;
    for (const p of points) {
      const dd = (p.x - x) ** 2 + (p.y - y) ** 2;
      if (dd <= bestD) {
        best = p;
        bestD = dd;
      }
    }
    return best && { r: best.r, c: best.c, id: best.id };
  }

  return {
    view,
    draw,
    pick,
    setHover(cell) { hover = cell; },
    reset() { Object.assign(view, { yaw: -0.65, pitch: 0.5, zoom: 1 }); },
  };
})();
