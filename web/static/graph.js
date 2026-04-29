// Hookcast — live flow graph renderer.
// Draws a canvas-based node graph: source nodes on the left, target URL nodes
// on the right, bezier edges connecting them.  Animated pulses travel along
// edges when new webhook activity is detected between polling cycles.
(function () {
  'use strict';

  var canvas = document.getElementById('graph-canvas');
  if (!canvas) return;
  var ctx = canvas.getContext('2d');

  // ── State ────────────────────────────────────────────────────────────────────
  var gdata    = { nodes: [], edges: [] };
  var prevRcv  = {};   // sourceId → last polled received count
  var pulses   = [];   // { from, to, t, speed, color }
  var hoverId  = null;
  var layout   = null; // recomputed each frame
  var lastTs   = 0;
  var dpr      = window.devicePixelRatio || 1;

  // ── Layout constants (CSS-pixel units) ───────────────────────────────────────
  var NW   = 224;  // node width
  var NH   = 68;   // node height
  var NR   = 8;    // node corner radius
  var HPAD = 32;   // left/right canvas padding
  var VPAD = 32;   // top/bottom canvas padding
  var NGAP = 12;   // vertical gap between nodes
  var PGAP = 20;   // extra gap between project groups (source side)
  var LBH  = 22;   // project label row height

  // ── Theme (reads CSS vars from :root) ────────────────────────────────────────
  function T() {
    var dark = document.documentElement.getAttribute('data-theme') !== 'light';
    return {
      bg:    dark ? '#0a0b0d'                   : '#f8fafc',
      card:  dark ? '#131518'                   : '#ffffff',
      cardH: dark ? '#1c2028'                   : '#f1f5f9',
      bdr:   dark ? '#22262d'                   : '#e2e8f0',
      bdrA:  '#3b82f6',
      txt:   dark ? '#e6e8eb'                   : '#0f172a',
      mut:   dark ? '#8a9099'                   : '#64748b',
      fnt:   dark ? '#3e4450'                   : '#cbd5e1',
      ok:    '#4ade80',
      fail:  '#f87171',
      eOk:   dark ? 'rgba(74,222,128,0.28)'     : 'rgba(74,222,128,0.45)',
      eFail: dark ? 'rgba(248,113,113,0.45)'    : 'rgba(248,113,113,0.55)',
      eNone: dark ? 'rgba(139,144,153,0.13)'    : 'rgba(100,116,139,0.18)',
    };
  }

  // ── Helpers ──────────────────────────────────────────────────────────────────
  function trunc(s, n) {
    return s.length <= n ? s : s.slice(0, n - 1) + '\u2026';
  }

  function shortUrl(u) {
    try {
      var p = new URL(u);
      var path = p.pathname === '/' ? '' : p.pathname;
      return p.host + path;
    } catch (e) { return u; }
  }

  function bezPt(p0, p1, p2, p3, t) {
    var u = 1 - t;
    return {
      x: u*u*u*p0.x + 3*u*u*t*p1.x + 3*u*t*t*p2.x + t*t*t*p3.x,
      y: u*u*u*p0.y + 3*u*u*t*p1.y + 3*u*t*t*p2.y + t*t*t*p3.y,
    };
  }

  function rrect(x, y, w, h, r) {
    ctx.beginPath();
    ctx.moveTo(x + r, y);
    ctx.arcTo(x + w, y,     x + w, y + h, r);
    ctx.arcTo(x + w, y + h, x,     y + h, r);
    ctx.arcTo(x,     y + h, x,     y,     r);
    ctx.arcTo(x,     y,     x + w, y,     r);
    ctx.closePath();
  }

  // ── Layout computation ───────────────────────────────────────────────────────
  function computeLayout() {
    var cw      = canvas.width / dpr;
    var sources = gdata.nodes.filter(function(n) { return n.kind === 'source'; });
    var targets = gdata.nodes.filter(function(n) { return n.kind === 'target'; });

    // Group sources by project, preserving insertion order
    var projs = [];
    var projSeen = {};
    sources.forEach(function(s) {
      if (!projSeen[s.project]) { projSeen[s.project] = true; projs.push(s.project); }
    });
    var multi = projs.length > 1;

    var srcPos = {}, projLabelY = {};
    var ly = VPAD;
    projs.forEach(function(pr) {
      var srcs = sources.filter(function(s) { return s.project === pr; });
      if (multi) { projLabelY[pr] = ly; ly += LBH; }
      srcs.forEach(function(s) {
        srcPos[s.id] = { x: HPAD, y: ly };
        ly += NH + NGAP;
      });
      if (multi) ly += PGAP;
    });

    var tgtPos = {};
    var ry = VPAD;
    targets.forEach(function(tgt) {
      tgtPos[tgt.id] = { x: cw - HPAD - NW, y: ry };
      ry += NH + NGAP;
    });

    var totalH = Math.max(ly, ry) + VPAD;
    return {
      srcPos: srcPos, tgtPos: tgtPos,
      projLabelY: projLabelY, projs: projs, multi: multi,
      totalH: totalH,
    };
  }

  // ── Node drawing ─────────────────────────────────────────────────────────────
  function drawSourceNode(node, x, y, theme) {
    var hov = hoverId === node.id;

    // Card background + border
    rrect(x, y, NW, NH, NR);
    ctx.fillStyle = hov ? theme.cardH : theme.card;
    ctx.fill();
    ctx.strokeStyle = hov ? theme.bdrA : theme.bdr;
    ctx.lineWidth = hov ? 1.5 : 1;
    ctx.stroke();

    // Left accent bar (health indicator)
    var barCol = node.hasFails ? theme.fail : (node.received > 0 ? theme.ok : theme.fnt);
    ctx.fillStyle = barCol;
    rrect(x + 1, y + 14, 3, NH - 28, 2);
    ctx.fill();

    // Source name
    ctx.fillStyle = theme.txt;
    ctx.font = '600 13px system-ui,-apple-system,sans-serif';
    ctx.fillText(trunc(node.name, 23), x + 16, y + 29);

    // Stats row
    ctx.font = '12px system-ui,-apple-system,sans-serif';
    ctx.fillStyle = theme.mut;
    var rcvLabel = node.received > 0
      ? '\u2193 ' + Number(node.received).toLocaleString() + ' received'
      : 'no traffic yet';
    ctx.fillText(rcvLabel, x + 16, y + 50);

    if (node.hasFails) {
      // Right-align failure warning
      ctx.fillStyle = theme.fail;
      ctx.font = '11px system-ui,-apple-system,sans-serif';
      var warn = '\u26a0 failures';
      var tw = ctx.measureText(warn).width;
      ctx.fillText(warn, x + NW - 14 - tw, y + 50);
    }

    // Right connector dot
    if (gdata.edges.some(function(e) { return e.from === node.id; })) {
      ctx.beginPath();
      ctx.arc(x + NW, y + NH / 2, 3.5, 0, Math.PI * 2);
      ctx.fillStyle = theme.bdr;
      ctx.fill();
    }
  }

  function drawTargetNode(node, x, y, theme) {
    var hov = hoverId === node.id;

    rrect(x, y, NW, NH, NR);
    ctx.fillStyle = hov ? theme.cardH : theme.card;
    ctx.fill();
    ctx.strokeStyle = hov ? theme.bdrA : theme.bdr;
    ctx.lineWidth = hov ? 1.5 : 1;
    ctx.stroke();

    // Left connector dot
    ctx.beginPath();
    ctx.arc(x, y + NH / 2, 3.5, 0, Math.PI * 2);
    ctx.fillStyle = theme.bdr;
    ctx.fill();

    // URL (monospace, truncated)
    ctx.fillStyle = theme.txt;
    ctx.font = '500 12px ui-monospace,SFMono-Regular,Menlo,Consolas,monospace';
    ctx.fillText(trunc(shortUrl(node.name), 25), x + 14, y + 29);

    // Delivery stats
    var inEdges = gdata.edges.filter(function(e) { return e.to === node.id; });
    var totalOk  = inEdges.reduce(function(s, e) { return s + (e.success || 0); }, 0);
    var totalBad = inEdges.reduce(function(s, e) { return s + (e.failed  || 0); }, 0);

    ctx.font = '12px system-ui,-apple-system,sans-serif';
    if (totalOk > 0 || totalBad > 0) {
      ctx.fillStyle = theme.ok;
      ctx.fillText('\u2713 ' + Number(totalOk).toLocaleString(), x + 14, y + 50);
      if (totalBad > 0) {
        ctx.fillStyle = theme.fail;
        ctx.fillText('\u2717 ' + Number(totalBad).toLocaleString(), x + 76, y + 50);
      }
    } else {
      ctx.fillStyle = theme.mut;
      ctx.fillText('no deliveries yet', x + 14, y + 50);
    }
  }

  // ── Edge + pulse drawing ──────────────────────────────────────────────────────
  function drawEdge(sp, tp, edge, theme) {
    var x0 = sp.x + NW,    y0 = sp.y + NH / 2;
    var x3 = tp.x,         y3 = tp.y + NH / 2;
    var dx = (x3 - x0) * 0.48;
    var x1 = x0 + dx, y1 = y0;
    var x2 = x3 - dx, y2 = y3;

    var col = edge.failed > 0 ? theme.eFail
            : edge.success > 0 ? theme.eOk
            : theme.eNone;

    ctx.beginPath();
    ctx.moveTo(x0, y0);
    ctx.bezierCurveTo(x1, y1, x2, y2, x3, y3);
    ctx.strokeStyle = col;
    ctx.lineWidth = 1.5;
    ctx.stroke();

    return { x0:x0, y0:y0, x1:x1, y1:y1, x2:x2, y2:y2, x3:x3, y3:y3 };
  }

  function drawPulse(curve, t, color) {
    var pos = bezPt(
      { x: curve.x0, y: curve.y0 }, { x: curve.x1, y: curve.y1 },
      { x: curve.x2, y: curve.y2 }, { x: curve.x3, y: curve.y3 },
      t
    );
    var g = ctx.createRadialGradient(pos.x, pos.y, 0, pos.x, pos.y, 10);
    g.addColorStop(0, color);
    g.addColorStop(1, 'rgba(0,0,0,0)');
    ctx.beginPath();
    ctx.arc(pos.x, pos.y, 10, 0, Math.PI * 2);
    ctx.fillStyle = g;
    ctx.fill();

    ctx.beginPath();
    ctx.arc(pos.x, pos.y, 3, 0, Math.PI * 2);
    ctx.fillStyle = color;
    ctx.fill();
  }

  // ── Main render loop ──────────────────────────────────────────────────────────
  function frame(ts) {
    var dt = lastTs > 0 ? Math.min((ts - lastTs) / 1000, 0.1) : 0;
    lastTs = ts;

    var theme = T();
    var cw = canvas.width / dpr;

    // Recompute layout (cheap for small graphs)
    layout = computeLayout();

    // Sync canvas height to content
    var targetH = Math.max(layout.totalH, 240);
    if (Math.round(canvas.height / dpr) !== targetH) {
      canvas.height = Math.round(targetH * dpr);
      canvas.style.height = targetH + 'px';
    }

    var ch = canvas.height / dpr;

    ctx.save();
    ctx.scale(dpr, dpr);
    ctx.clearRect(0, 0, cw, ch);

    // ── Empty state ───────────────────────────────────────────────────────────
    if (gdata.nodes.length === 0) {
      ctx.fillStyle = theme.mut;
      ctx.font = '14px system-ui,-apple-system,sans-serif';
      ctx.textAlign = 'center';
      ctx.fillText('No sources configured yet.', cw / 2, ch / 2 - 12);
      ctx.fillStyle = theme.fnt;
      ctx.font = '12px system-ui,-apple-system,sans-serif';
      ctx.fillText('Create a source and add forwarding rules to see the flow graph here.', cw / 2, ch / 2 + 12);
      ctx.textAlign = 'left';
      ctx.restore();
      requestAnimationFrame(frame);
      return;
    }

    // ── Project labels ────────────────────────────────────────────────────────
    if (layout.multi) {
      layout.projs.forEach(function(pr) {
        var py = layout.projLabelY[pr];
        ctx.fillStyle = theme.fnt;
        ctx.font = '500 10px system-ui,-apple-system,sans-serif';
        ctx.fillText(pr.toUpperCase(), HPAD, py + 15);
      });
    }

    // ── Edges (drawn behind nodes) ────────────────────────────────────────────
    var curves = {};
    gdata.edges.forEach(function(edge) {
      var sp = layout.srcPos[edge.from];
      var tp = layout.tgtPos[edge.to];
      if (!sp || !tp) return;
      curves[edge.from + ':' + edge.to] = drawEdge(sp, tp, edge, theme);
    });

    // ── Pulses ────────────────────────────────────────────────────────────────
    var alive = [];
    pulses.forEach(function(p) {
      p.t += p.speed * dt;
      if (p.t < 1) {
        var c = curves[p.from + ':' + p.to];
        if (c) drawPulse(c, p.t, p.color);
        alive.push(p);
      }
    });
    pulses = alive;

    // ── Source nodes (left) ───────────────────────────────────────────────────
    gdata.nodes.filter(function(n) { return n.kind === 'source'; }).forEach(function(n) {
      var p = layout.srcPos[n.id];
      if (p) drawSourceNode(n, p.x, p.y, theme);
    });

    // ── Target nodes (right) ──────────────────────────────────────────────────
    gdata.nodes.filter(function(n) { return n.kind === 'target'; }).forEach(function(n) {
      var p = layout.tgtPos[n.id];
      if (p) drawTargetNode(n, p.x, p.y, theme);
    });

    ctx.restore();
    requestAnimationFrame(frame);
  }

  // ── Data polling ──────────────────────────────────────────────────────────────
  function fetchData() {
    fetch('/graph/data')
      .then(function(r) { return r.json(); })
      .then(function(next) {
        // Detect activity → spawn pulses on active edges
        (next.nodes || []).forEach(function(node) {
          if (node.kind !== 'source') return;
          var prev = prevRcv[node.id] || 0;
          if (prev > 0 && node.received > prev) {
            var diff = Math.min(node.received - prev, 4);
            var outEdges = (next.edges || []).filter(function(e) { return e.from === node.id; });
            outEdges.forEach(function(edge) {
              for (var i = 0; i < diff; i++) {
                pulses.push({
                  from:  edge.from,
                  to:    edge.to,
                  t:     i * 0.15,
                  speed: 0.25 + Math.random() * 0.1,
                  color: edge.failed > 0 ? '#f87171' : '#4ade80',
                });
              }
            });
          }
          prevRcv[node.id] = node.received;
        });
        gdata = next;
      })
      .catch(function() {}); // silently ignore transient errors
  }

  // ── Hit testing ───────────────────────────────────────────────────────────────
  function hitTest(x, y) {
    if (!layout) return null;
    for (var i = 0; i < gdata.nodes.length; i++) {
      var n = gdata.nodes[i];
      var p = n.kind === 'source' ? layout.srcPos[n.id] : layout.tgtPos[n.id];
      if (!p) continue;
      if (x >= p.x && x <= p.x + NW && y >= p.y && y <= p.y + NH) return n;
    }
    return null;
  }

  function canvasXY(evt) {
    var r = canvas.getBoundingClientRect();
    // getBoundingClientRect returns CSS-pixel coords; layout is also CSS-pixel
    return { x: evt.clientX - r.left, y: evt.clientY - r.top };
  }

  // ── Events ────────────────────────────────────────────────────────────────────
  canvas.addEventListener('mousemove', function(e) {
    var c = canvasXY(e);
    var n = hitTest(c.x, c.y);
    hoverId = n ? n.id : null;
    canvas.style.cursor = (n && n.kind === 'source') ? 'pointer' : 'default';
  });

  canvas.addEventListener('mouseleave', function() {
    hoverId = null;
  });

  canvas.addEventListener('click', function(e) {
    var c = canvasXY(e);
    var n = hitTest(c.x, c.y);
    if (n && n.kind === 'source' && n.pid && n.sid) {
      window.location.href = '/projects/' + n.pid + '/sources/' + n.sid;
    }
  });

  // ── Resize ────────────────────────────────────────────────────────────────────
  function resize() {
    dpr = window.devicePixelRatio || 1;
    var cssW = canvas.parentElement.clientWidth;
    canvas.style.width  = cssW + 'px';
    canvas.width        = Math.round(cssW * dpr);
    // Height is updated dynamically in frame()
  }

  var ro = new ResizeObserver(resize);
  ro.observe(canvas.parentElement);
  resize();

  // ── Boot ──────────────────────────────────────────────────────────────────────
  fetchData();
  setInterval(fetchData, 3000);
  requestAnimationFrame(frame);
})();
