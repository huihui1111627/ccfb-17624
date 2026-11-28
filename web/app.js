// 处理器电源状态仿真前端：原生 JS + Canvas，无外部依赖，可离线打开。
const D = {}; // 数据缓存
const CSTATE_COLORS = ['#3fb950', '#2f81f7', '#a371f7', '#db61a2', '#f85149'];
const CSTATE_NAMES = ['C0 运行', 'C1 浅睡', 'C3', 'C6', 'C10 深睡'];

async function load(name) {
  const r = await fetch('data/' + name + '.json');
  if (!r.ok) throw new Error(name + ' 加载失败');
  return r.json();
}
async function loadAll() {
  const names = ['catalog', 'sweep-matching-eco', 'sweep-matching-spin', 'sweep-matching-balanced',
    'focus-matching', 'daily-curve-eco', 'daily-curve-spin', 'policy-comparison',
    'colo-comparison', 'fleet-gate', 'daily-curve-clearing'];
  await Promise.all(names.map(async n => { try { D[n] = await load(n); } catch (e) { console.warn(e.message); } }));
}

// ---------- Canvas 通用工具 ----------
function setup(cv) {
  const dpr = window.devicePixelRatio || 1;
  // clientWidth 在隐藏 tab 或布局未完成时可能为 0，回退到父容器或属性宽度
  let w = cv.clientWidth;
  if (!w || w < 10) w = cv.parentElement ? cv.parentElement.clientWidth - 40 : 0;
  if (!w || w < 10) w = 1100;
  const h = parseInt(cv.getAttribute('height')) || 300;
  cv.width = w * dpr; cv.height = h * dpr;
  const ctx = cv.getContext('2d');
  ctx.setTransform(1, 0, 0, 1, 0, 0);
  ctx.scale(dpr, dpr);
  return { ctx, w, h };
}
function fmtUS(us) {
  if (us >= 1e6) return (us / 1e6).toFixed(2) + 's';
  if (us >= 1e3) return (us / 1e3).toFixed(us >= 1e4 ? 0 : 1) + 'ms';
  return Math.round(us) + 'us';
}
function log10(x) { return Math.log(x) / Math.LN10; }

// 双轴折线/散点框架
function axes(ctx, box, xCfg, yCfg) {
  const { x, y, w, h } = box;
  ctx.strokeStyle = '#2a3340'; ctx.fillStyle = '#8b98a9'; ctx.lineWidth = 1;
  ctx.font = '11px sans-serif';
  // 网格 + y 刻度
  const yn = 5;
  for (let i = 0; i <= yn; i++) {
    const yy = y + h - (h * i) / yn;
    ctx.beginPath(); ctx.moveTo(x, yy); ctx.lineTo(x + w, yy); ctx.stroke();
    const val = yCfg.log ? yCfg.min * Math.pow(yCfg.max / yCfg.min, i / yn) : yCfg.min + (yCfg.max - yCfg.min) * i / yn;
    ctx.fillText(yCfg.fmt ? yCfg.fmt(val) : val.toFixed(0), 4, yy + 3);
  }
  // x 刻度：优先用显式刻度值（如对数轴的真实数据点），否则按区间插值
  const xn = Math.min(8, xCfg.ticks || 6);
  const drawX = (val, xx) => {
    const txt = xCfg.fmt ? xCfg.fmt(val) : String(Math.round(val));
    ctx.textAlign = 'center';
    ctx.fillText(txt, xx, y + h + 16);
    ctx.textAlign = 'left';
  };
  if (xCfg.tickVals && xCfg.tickVals.length) {
    xCfg.tickVals.forEach(val => drawX(val, mapX(val, xCfg, { x, y, w, h })));
  } else {
    for (let i = 0; i <= xn; i++) {
      const xx = x + (w * i) / xn;
      const val = xCfg.log ? xCfg.min * Math.pow(xCfg.max / xCfg.min, i / xn) : xCfg.min + (xCfg.max - xCfg.min) * i / xn;
      drawX(val, xx);
    }
  }
  ctx.fillStyle = '#e6edf3';
  if (xCfg.label) ctx.fillText(xCfg.label, x + w / 2 - 40, y + h + 34);
  if (yCfg.label) { ctx.save(); ctx.translate(12, y + h / 2); ctx.rotate(-Math.PI / 2); ctx.fillText(yCfg.label, -30, 0); ctx.restore(); }
}
function mapX(v, cfg, box) {
  const t = cfg.log ? (log10(v) - log10(cfg.min)) / (log10(cfg.max) - log10(cfg.min)) : (v - cfg.min) / (cfg.max - cfg.min);
  return box.x + t * box.w;
}
function mapY(v, cfg, box) {
  const t = cfg.log ? (log10(v) - log10(cfg.min)) / (log10(cfg.max) - log10(cfg.min)) : (v - cfg.min) / (cfg.max - cfg.min);
  return box.y + box.h - t * box.h;
}
function line(ctx, pts, color, width, dash) {
  ctx.strokeStyle = color; ctx.lineWidth = width || 2; ctx.setLineDash(dash || []);
  ctx.beginPath();
  pts.forEach((p, i) => i ? ctx.lineTo(p[0], p[1]) : ctx.moveTo(p[0], p[1]));
  ctx.stroke(); ctx.setLineDash([]);
}
function legendRow(ctx, items, x, y) {
  ctx.font = '12px sans-serif';
  let cx = x;
  items.forEach(([c, t, dash]) => {
    ctx.strokeStyle = c; ctx.lineWidth = 2.5; ctx.setLineDash(dash || []);
    ctx.beginPath(); ctx.moveTo(cx, y); ctx.lineTo(cx + 22, y); ctx.stroke(); ctx.setLineDash([]);
    ctx.fillStyle = '#e6edf3'; ctx.fillText(t, cx + 27, y + 4);
    cx += ctx.measureText(t).width + 60;
  });
}

// ---------- Tab 切换 ----------
document.querySelectorAll('.tab').forEach(b => b.addEventListener('click', () => {
  document.querySelectorAll('.tab').forEach(x => x.classList.remove('active'));
  document.querySelectorAll('.panel').forEach(x => x.classList.remove('active'));
  b.classList.add('active');
  document.getElementById(b.dataset.tab).classList.add('active');
  renderTab(b.dataset.tab);
}));
const rendered = {};
function renderTab(id) { if (!rendered[id] && RENDER[id]) { rendered[id] = true; RENDER[id](); } }

const RENDER = {};
let resizeTimer;
window.addEventListener('resize', () => {
  Object.keys(rendered).forEach(k => rendered[k] = false);
  clearTimeout(resizeTimer);
  resizeTimer = setTimeout(() => {
    const active = document.querySelector('.tab.active')?.dataset.tab;
    if (active && RENDER[active]) RENDER[active]();
  }, 150);
});

// ========== 任务 1：负载扫描 ==========
RENDER.t1 = function () {
  const sweeps = [
    [D['sweep-matching-eco'], '#f85149', 'eco 深睡'],
    [D['sweep-matching-balanced'], '#d29922', 'balanced 限C3'],
    [D['sweep-matching-spin'], '#3fb950', 'spin 忙等'],
  ].filter(s => s[0]);
  const rates = D['sweep-matching-eco'].points.map(p => p.ratePerSec);
  // 对数轴取约 6 个等距（按序）真实速率点作刻度，避免插值出长小数
  const tickVals = rates.filter((_, i) => i % 2 === 0);
  const xCfg = { min: rates[0], max: rates[rates.length - 1], log: true, tickVals, fmt: v => v >= 1000 ? (v / 1000) + 'k' : v, label: '到达率 req/s' };

  // 延迟图
  (function () {
    const { ctx, w, h } = setup(document.getElementById('sweepLat'));
    const box = { x: 64, y: 18, w: w - 90, h: h - 56 };
    let ymin = Infinity, ymax = 0;
    sweeps.forEach(([s]) => s.points.forEach(p => { ymin = Math.min(ymin, p.p50us); ymax = Math.max(ymax, p.p999us); }));
    const yCfg = { min: ymin * 0.8, max: ymax * 1.2, log: true, fmt: fmtUS, label: '延迟' };
    axes(ctx, box, xCfg, yCfg);
    sweeps.forEach(([s, color, name], si) => {
      [['p50us', 1.5, []], ['p99us', 2.5, [6, 4]], ['p999us', 1.5, [2, 3]]].forEach(([key, lw, dash]) => {
        const pts = s.points.map(p => [mapX(p.ratePerSec, xCfg, box), mapY(p[key], yCfg, box)]);
        line(ctx, pts, color, lw, dash);
      });
    });
    legendRow(ctx, sweeps.map(s => [s[1], s[2]]).concat([['#8b98a9', '实线p50 虚线p99 点线p999']]), box.x, 12);
  })();

  // 功耗图
  (function () {
    const { ctx, w, h } = setup(document.getElementById('sweepPow'));
    const box = { x: 64, y: 18, w: w - 90, h: h - 56 };
    let ymax = 0;
    sweeps.forEach(([s]) => s.points.forEach(p => ymax = Math.max(ymax, p.powerW)));
    const yCfg = { min: 0, max: ymax * 1.1, log: false, fmt: v => v.toFixed(0) + 'W', label: '整机功耗' };
    axes(ctx, box, xCfg, yCfg);
    sweeps.forEach(([s, color]) => {
      const pts = s.points.map(p => [mapX(p.ratePerSec, xCfg, box), mapY(p.powerW, yCfg, box)]);
      line(ctx, pts, color, 2.5);
    });
    legendRow(ctx, sweeps.map(s => [s[1], s[2]]), box.x, 12);
  })();

  // 解析对照
  (function () {
    const rows = D['sweep-matching-eco'].points;
    let html = '<tr><th>到达率</th><th>ρ 利用率</th><th>仿真均值</th><th>解析均值</th><th>均值偏差</th><th>仿真p99</th><th>解析p99</th><th>仿真功耗</th><th>解析功耗</th><th>功耗偏差</th></tr>';
    rows.forEach(p => {
      const v = p.validation;
      // 偏差按绝对值着色：解析仅作数量级对照，均值偏差本就较大
      const mc = Math.abs(v.meanRelErr) > 0.5 ? 'fail' : (Math.abs(v.meanRelErr) > 0.2 ? 'warn' : 'pass');
      const pc = Math.abs(v.powerRelErr) > 0.15 ? 'warn' : 'pass';
      const sign = x => (x > 0 ? '+' : '') + (x * 100).toFixed(1) + '%';
      html += `<tr><td>${p.ratePerSec}/s</td><td>${(p.utilization * 100).toFixed(1)}%</td>
      <td>${fmtUS(v.simMeanUs)}</td><td>${fmtUS(v.anlyMeanUs)}</td><td class="${mc}">${sign(v.meanRelErr)}</td>
      <td>${fmtUS(v.simP99Us)}</td><td>${fmtUS(v.anlyP99Us)}</td>
      <td>${v.simPowerW.toFixed(1)}W</td><td>${v.anlyPowerW.toFixed(1)}W</td><td class="${pc}">${sign(v.powerRelErr)}</td></tr>`;
    });
    document.getElementById('validateTable').innerHTML = html;
  })();
};

// ========== 任务 2：策略对比与电费 ==========
RENDER.t2 = function () {
  const rows = D['policy-comparison'];
  if (!rows) return;
  document.getElementById('t2hint').textContent =
    `场景：撮合服务午休低负载（13:00 速率），aurora-8 八核。年电费按 ${D.catalog.pricePerKWh} 元/度、每服务 ${10} 台同型机推算。负值=比 eco 省钱。`;
  let html = '<tr><th>策略</th><th>说明</th><th>p50</th><th>p99</th><th>p99变化</th><th>平均功耗</th><th>唤醒次数</th><th>年电费/台</th><th>10台年增量</th></tr>';
  rows.forEach(r => {
    const dp = r.deltaP99Pct.toFixed(1);
    const dc = r.deltaCostY;
    html += `<tr><td><b>${r.policyName}</b></td><td style="text-align:left;color:var(--muted)">${r.desc}</td>
    <td>${fmtUS(r.p50us)}</td><td>${fmtUS(r.p99us)}</td>
    <td class="${r.deltaP99Pct <= 0 ? 'neg' : 'pos'}">${r.deltaP99Pct > 0 ? '+' : ''}${dp}%</td>
    <td>${r.avgPowerW.toFixed(1)}W</td><td>${r.wakeups}</td>
    <td>¥${r.annualCostY.toFixed(0)}</td>
    <td class="${dc <= 0 ? 'neg' : 'pos'}">${dc > 0 ? '+' : ''}¥${dc.toFixed(0)}</td></tr>`;
  });
  document.getElementById('policyTable').innerHTML = html;

  const colors = ['#f85149', '#db61a2', '#2f81f7', '#d29922', '#a371f7', '#3fb950'];
  // p99 柱状
  (function () {
    const { ctx, w, h } = setup(document.getElementById('polLat'));
    const box = { x: 60, y: 16, w: w - 80, h: h - 44 };
    const max = Math.max(...rows.map(r => r.p99us)) * 1.1;
    ctx.strokeStyle = '#2a3340'; ctx.beginPath(); ctx.moveTo(box.x, box.y + box.h); ctx.lineTo(box.x + box.w, box.y + box.h); ctx.stroke();
    const bw = box.w / rows.length * 0.6;
    rows.forEach((r, i) => {
      const cx = box.x + box.w * (i + 0.5) / rows.length;
      const bh = (r.p99us / max) * box.h;
      ctx.fillStyle = colors[i]; ctx.fillRect(cx - bw / 2, box.y + box.h - bh, bw, bh);
      ctx.fillStyle = '#e6edf3'; ctx.font = '11px sans-serif'; ctx.textAlign = 'center';
      ctx.fillText(fmtUS(r.p99us), cx, box.y + box.h - bh - 5);
      ctx.fillStyle = '#8b98a9'; ctx.fillText(r.policyName, cx, box.y + box.h + 15); ctx.textAlign = 'left';
    });
  })();
  // 电费柱状
  (function () {
    const { ctx, w, h } = setup(document.getElementById('polCost'));
    const box = { x: 60, y: 16, w: w - 80, h: h - 44 };
    const max = Math.max(...rows.map(r => r.annualCostY)) * 1.1;
    rows.forEach((r, i) => {
      const cx = box.x + box.w * (i + 0.5) / rows.length;
      const bh = (r.annualCostY / max) * box.h;
      ctx.fillStyle = colors[i]; ctx.fillRect(cx - bw() / 2, box.y + box.h - bh, bw(), bh);
      ctx.fillStyle = '#e6edf3'; ctx.font = '11px sans-serif'; ctx.textAlign = 'center';
      ctx.fillText('¥' + r.annualCostY.toFixed(0), cx, box.y + box.h - bh - 5);
      ctx.fillStyle = '#8b98a9'; ctx.fillText(r.policyName, cx, box.y + box.h + 15); ctx.textAlign = 'left';
    });
  });
  function bw() { return 30; }
};

// ========== 任务 3：混部 ==========
RENDER.t3 = function () {
  const rows = D['colo-comparison'];
  if (!rows) return;
  let html = '<tr><th>方案</th><th>说明</th><th>撮合p99</th><th>清算p99</th><th>撮合均值</th><th>整机功耗</th><th>年电费</th><th>撮合SLO</th></tr>';
  rows.forEach(r => {
    html += `<tr><td><b>${r.planName}</b></td><td style="text-align:left;color:var(--muted)">${r.desc}</td>
    <td>${fmtUS(r.matchP99us)}</td><td>${fmtUS(r.clearP99us)}</td><td>${fmtUS(r.matchMeanus)}</td>
    <td>${r.avgPowerW.toFixed(1)}W</td><td>¥${r.annualCostY.toFixed(0)}</td>
    <td><span class="pill ${r.passSlo ? 'good' : 'bad'}">${r.passSlo ? '达标' : '超标'}</span></td></tr>`;
  });
  document.getElementById('coloTable').innerHTML = html;

  // 散点：x=年电费 y=撮合p99
  (function () {
    const { ctx, w, h } = setup(document.getElementById('coloScatter'));
    const box = { x: 70, y: 20, w: w - 100, h: h - 50 };
    const xs = rows.map(r => r.annualCostY), ys = rows.map(r => r.matchP99us);
    const xmin = Math.min(...xs) * 0.98, xmax = Math.max(...xs) * 1.02;
    const ymax = Math.max(...ys) * 1.15;
    axes(ctx, box, { min: xmin, max: xmax, fmt: v => '¥' + v.toFixed(0), label: '年电费' },
      { min: 0, max: ymax, fmt: fmtUS, label: '撮合p99' });
    // SLO 线
    const sloY = mapY(1200, { min: 0, max: ymax }, box);
    ctx.strokeStyle = '#f85149'; ctx.setLineDash([6, 4]); ctx.beginPath();
    ctx.moveTo(box.x, sloY); ctx.lineTo(box.x + box.w, sloY); ctx.stroke(); ctx.setLineDash([]);
    ctx.fillStyle = '#f85149'; ctx.font = '11px sans-serif'; ctx.fillText('SLO 1200us', box.x + 6, sloY - 4);
    rows.forEach((r, i) => {
      const px = mapX(r.annualCostY, { min: xmin, max: xmax }, box);
      const py = mapY(r.matchP99us, { min: 0, max: ymax }, box);
      ctx.fillStyle = r.passSlo ? '#3fb950' : '#f85149';
      ctx.beginPath(); ctx.arc(px, py, 7, 0, 7); ctx.fill();
      ctx.fillStyle = '#e6edf3'; ctx.font = '11px sans-serif'; ctx.fillText(r.planName, px + 10, py + 4);
    });
  })();
  // 电费柱
  (function () {
    const { ctx, w, h } = setup(document.getElementById('coloCost'));
    const box = { x: 60, y: 16, w: w - 80, h: h - 60 };
    const max = Math.max(...rows.map(r => r.annualCostY)) * 1.1;
    rows.forEach((r, i) => {
      const cx = box.x + box.w * (i + 0.5) / rows.length;
      const bh = (r.annualCostY / max) * box.h;
      ctx.fillStyle = r.passSlo ? '#2f81f7' : '#6e7681';
      ctx.fillRect(cx - 26, box.y + box.h - bh, 52, bh);
      ctx.fillStyle = '#e6edf3'; ctx.font = '11px sans-serif'; ctx.textAlign = 'center';
      ctx.fillText('¥' + r.annualCostY.toFixed(0), cx, box.y + box.h - bh - 5);
      ctx.save(); ctx.translate(cx, box.y + box.h + 8); ctx.rotate(-Math.PI / 9);
      ctx.fillStyle = '#8b98a9'; ctx.fillText(r.planName, 0, 0); ctx.restore(); ctx.textAlign = 'left';
    });
  })();
};

// ========== 任务 4：批量过闸 ==========
RENDER.t4 = function () {
  const g = D['fleet-gate'];
  if (!g) { document.getElementById('gateHint').textContent = 'fleet-gate 数据尚未生成'; return; }
  document.getElementById('gateHint').innerHTML =
    `共 ${g.reports.length} 台机器，全部过闸：<span class="${g.passedAll ? 'pass' : 'fail'}">${g.passedAll ? '是' : '否'}</span>，最多升级轮次 ${g.maxRounds}，机房年电费合计 <b>¥${g.totalCostY.toFixed(0)}</b>。规则：敏感服务初始 balanced，p99 超标逐轮升级 cap-c1 → fixed-top → spin；不敏感服务保持 eco。`;
  let html = '<tr><th>机器</th><th>机型</th><th>服务/核分配</th><th>逐核策略</th><th>升级轮次</th><th>峰值功耗</th><th>年电费</th><th>p99 达标</th><th>结论</th></tr>';
  g.reports.forEach(r => {
    const alloc = Object.entries(r.spec.dedicated).map(([k, v]) => `${k}×${v}`).join(' ');
    const polCount = {};
    r.policyByCore.forEach(p => polCount[p] = (polCount[p] || 0) + 1);
    const polStr = Object.entries(polCount).map(([k, v]) => `${k}×${v}`).join(' ');
    const p99str = r.result.perService.map((s, i) => `${r.spec.services[i]} ${fmtUS(s.p99us)}`).join('，');
    html += `<tr><td><b>${r.spec.id}</b></td><td>${r.spec.machine}</td><td style="text-align:left">${alloc}</td>
    <td style="text-align:left;color:var(--muted)">${polStr}</td><td>${r.rounds}</td>
    <td>${r.result.powerPeakW.toFixed(1)}W</td><td>¥${r.annualCostY.toFixed(0)}</td>
    <td style="text-align:left">${p99str}</td>
    <td><span class="pill ${r.passed ? 'good' : 'bad'}">${r.passed ? '放行' : '拦截'}</span></td></tr>`;
    if (r.violations && r.violations.length) html += `<tr><td colspan="9" style="text-align:left;color:var(--bad)">⚠ ${r.violations.join('；')}</td></tr>`;
  });
  document.getElementById('gateTable').innerHTML = html;
};

// ========== 任务 7：自检 + 直方图 + 逐核 ==========
RENDER.t7 = function () {
  const f = D['focus-matching'];
  if (!f) return;
  const res = f.ecoResult;
  let html = '<tr><th>检查项</th><th>结果</th><th>明细</th></tr>';
  res.checks.forEach(c => {
    html += `<tr><td style="text-align:left">${c.name}</td>
    <td><span class="pill ${c.pass ? 'good' : 'bad'}">${c.pass ? 'PASS' : 'FAIL'}</span></td>
    <td style="text-align:left;color:var(--muted)">${c.detail || '—'}</td></tr>`;
  });
  document.getElementById('checkTable').innerHTML = html;

  // 延迟直方图（对数横轴）
  (function () {
    const { ctx, w, h } = setup(document.getElementById('latHist'));
    const box = { x: 60, y: 16, w: w - 80, h: h - 44 };
    const st = res.latency;
    const max = Math.max(...st.histCounts);
    const bw = box.w / st.histCounts.length;
    st.histCounts.forEach((cnt, i) => {
      const bh = (cnt / max) * box.h;
      const x = box.x + i * bw;
      ctx.fillStyle = '#2f81f7';
      ctx.fillRect(x, box.y + box.h - bh, Math.max(1, bw - 0.5), bh);
    });
    ctx.strokeStyle = '#2a3340'; ctx.strokeRect(box.x, box.y, box.w, box.h);
    // p50/p99 标注
    const edges = st.histEdges;
    [[st.p50us, '#3fb950', 'p50', -2], [st.p99us, '#f85149', 'p99', 12]].forEach(([v, color, lab, dy]) => {
      let idx = Math.floor((Math.log(v) - Math.log(edges[0])) / (Math.log(edges[edges.length - 1]) - Math.log(edges[0])) * st.histCounts.length);
      idx = Math.max(0, Math.min(st.histCounts.length - 1, idx));
      const x = box.x + idx * bw;
      ctx.strokeStyle = color; ctx.setLineDash([4, 3]); ctx.beginPath();
      ctx.moveTo(x, box.y); ctx.lineTo(x, box.y + box.h); ctx.stroke(); ctx.setLineDash([]);
      ctx.fillStyle = color; ctx.font = '11px sans-serif';
      // 标注左右错开避免重叠
      const lx = lab === 'p99' ? Math.min(x + 4, box.x + box.w - 70) : x + 4;
      ctx.fillText(lab + ' ' + fmtUS(v), lx, box.y + (dy < 0 ? 14 : 28));
    });
    ctx.fillStyle = '#8b98a9'; ctx.font = '11px sans-serif';
    ctx.fillText(fmtUS(edges[0]), box.x, box.y + box.h + 15);
    ctx.fillText(fmtUS(edges[edges.length - 1]), box.x + box.w - 40, box.y + box.h + 15);
  })();

  // 逐核唤醒 + 忙等
  (function () {
    const { ctx, w, h } = setup(document.getElementById('coreWake'));
    const box = { x: 56, y: 16, w: w - 76, h: h - 44 };
    const maxW = Math.max(...res.coresOut.map(c => c.wakeups), 1);
    const n = res.coresOut.length;
    const bw = box.w / n * 0.7;
    res.coresOut.forEach((c, i) => {
      const cx = box.x + box.w * (i + 0.5) / n;
      const bh = (c.wakeups / maxW) * box.h;
      ctx.fillStyle = '#db61a2'; ctx.fillRect(cx - bw / 2, box.y + box.h - bh, bw, bh);
      ctx.fillStyle = '#8b98a9'; ctx.font = '10px sans-serif'; ctx.textAlign = 'center';
      ctx.fillText('核' + c.id, cx, box.y + box.h + 14);
      ctx.fillStyle = '#e6edf3'; ctx.fillText(c.wakeups, cx, box.y + box.h - bh - 3); ctx.textAlign = 'left';
    });
    ctx.fillStyle = '#8b98a9'; ctx.font = '11px sans-serif';
    ctx.fillText('粉柱=休眠唤醒次数（spin 策略下为 0）', box.x, box.y + 8);
  })();
};

// ========== 任务 5：逐核时间线 + 请求落点 ==========
let tlMode = 'eco';
function drawTimeline() {
  const f = D['focus-matching'];
  if (!f) return;
  const res = tlMode === 'eco' ? f.ecoResult : f.spinResult;
  const { ctx, w, h } = setup(document.getElementById('timeline'));
  const H = res.horizonUs, n = res.cores;
  const box = { x: 56, y: 34, w: w - 76, h: h - 62 };
  const rowH = box.h / n;
  const xOf = us => box.x + (us / H) * box.w;

  const nFreq = (D.catalog && D.catalog.machines[0].freqs.length) || 6;
  // 频率热力色：低频深蓝 → 高频亮青
  const freqColor = idx => {
    const t = nFreq <= 1 ? 1 : idx / (nFreq - 1);
    const r = Math.round(30 + 60 * t), g = Math.round(80 + 150 * t), b = Math.round(160 + 80 * t);
    return `rgb(${r},${g},${b})`;
  };

  // 每核行：上 60% 为 C-state 甘特，下 40% 为频率条
  for (let ci = 0; ci < n; ci++) {
    const y = box.y + ci * rowH;
    const cH = rowH * 0.58, fH = rowH * 0.34, fY = y + cH + 2;
    ctx.fillStyle = ci % 2 ? 'rgba(255,255,255,0.02)' : 'rgba(255,255,255,0.045)';
    ctx.fillRect(box.x, y, box.w, rowH - 1);
    ctx.fillStyle = '#8b98a9'; ctx.font = '10px sans-serif'; ctx.textAlign = 'right';
    ctx.fillText('核' + ci, box.x - 6, y + rowH / 2 + 3); ctx.textAlign = 'left';
    const segs = res.segments[ci];
    segs.forEach(s => {
      const x = xOf(s.startUs), ww = Math.max(1, xOf(s.endUs) - x);
      // C-state 段
      let color;
      if (s.spin) { color = '#8b6914'; }
      else if (s.busy) { color = '#2ea043'; }
      else { color = CSTATE_COLORS[s.c]; }
      ctx.fillStyle = color;
      ctx.globalAlpha = s.spin ? 0.55 : 0.9;
      ctx.fillRect(x, y + 1, ww, cH - 2);
      ctx.globalAlpha = 1;
      // 频率段：睡核灰色，醒核按频率热力
      ctx.fillStyle = s.c > 0 ? '#3a414c' : freqColor(s.freqIdx);
      ctx.fillRect(x, fY, ww, fH);
    });
  }
  // 频率色阶图例（画在统计行下方、绘图区顶部之上，避免压数据）
  const legW = 150, legX = box.x, legY = box.y - 12;
  for (let i = 0; i < nFreq; i++) {
    ctx.fillStyle = freqColor(i);
    ctx.fillRect(legX + i * (legW / nFreq), legY, legW / nFreq, 5);
  }
  ctx.fillStyle = '#8b98a9'; ctx.font = '9px sans-serif';
  const f0 = D.catalog.machines[0].freqs[0].FreqMHz, fTop = D.catalog.machines[0].freqs[nFreq - 1].FreqMHz;
  ctx.fillText(f0 + 'MHz 低频', legX, legY - 2);
  ctx.textAlign = 'right';
  ctx.fillText('高频 ' + fTop + 'MHz（灰=睡核）', legX + legW, legY - 2);
  ctx.textAlign = 'left';

  // 时间刻度
  ctx.strokeStyle = '#2a3340';
  for (let i = 0; i <= 6; i++) {
    const us = (H * i) / 6, x = xOf(us);
    ctx.beginPath(); ctx.moveTo(x, box.y); ctx.lineTo(x, box.y + box.h); ctx.stroke();
    ctx.fillStyle = '#8b98a9'; ctx.font = '10px sans-serif';
    ctx.fillText((us / 1000).toFixed(0) + 'ms', x - 10, box.y + box.h + 14);
  }
  // 统计
  let busy = 0, spin = 0, deep = 0;
  res.coresOut.forEach(c => { busy += Number(c.busyUs); spin += Number(c.spinUs); deep += c.cstateTimeUs[4] || 0; });
  document.getElementById('tlStat').textContent =
    `${tlMode.toUpperCase()} · 请求 ${res.reqTotal} · p50 ${fmtUS(res.latency.p50us)} / p99 ${fmtUS(res.latency.p99us)} · 平均功耗 ${res.powerAvgW.toFixed(1)}W · 深睡C10占比 ${(deep / (H * n) * 100).toFixed(1)}% · 忙等占比 ${(spin / (H * n) * 100).toFixed(1)}%`;

  // 请求散点
  const rc = setup(document.getElementById('reqScatter'));
  const rctx = rc.ctx;
  const rbox = { x: 56, y: 12, w: rc.w - 76, h: rc.h - 36 };
  const rxOf = us => rbox.x + (us / H) * rbox.w;
  const maxWait = Math.max(...res.requests.map(r => r.queueUs), 1);
  for (let ci = 0; ci < n; ci++) {
    const y = rbox.y + ci * (rbox.h / n);
    rctx.fillStyle = ci % 2 ? 'rgba(255,255,255,0.02)' : 'rgba(255,255,255,0.045)';
    rctx.fillRect(rbox.x, y, rbox.w, rbox.h / n - 1);
    rctx.fillStyle = '#8b98a9'; rctx.font = '10px sans-serif'; rctx.textAlign = 'right';
    rctx.fillText('核' + ci, rbox.x - 6, y + rbox.h / n / 2 + 3); rctx.textAlign = 'left';
  }
  res.requests.forEach(r => {
    const x = rxOf(r.arrivalUs);
    const y = rbox.y + (r.core + 0.5) * (rbox.h / n);
    const t = Math.min(1, r.queueUs / maxWait);
    // 等待越久越红，越短越绿
    rctx.fillStyle = waitColor(t);
    rctx.fillRect(x - 1, y - 2, 2.5, 4);
  });
  rctx.fillStyle = '#8b98a9'; rctx.font = '11px sans-serif';
  rctx.fillText('点颜色：绿=几乎零等待 → 红=等待最长（' + fmtUS(maxWait) + '，含深睡唤醒）', rbox.x, rbox.y + 2);
}
function waitColor(t) {
  // 绿(63,185,80) -> 黄 -> 红(248,81,73)
  let r, g, b;
  if (t < 0.5) { const k = t * 2; r = Math.round(63 + (210 - 63) * k); g = Math.round(185 - (185 - 153) * k); b = Math.round(80 - (80 - 34) * k); }
  else { const k = (t - 0.5) * 2; r = Math.round(210 + (248 - 210) * k); g = Math.round(153 - (153 - 81) * k); b = Math.round(34 + (73 - 34) * k); }
  return `rgb(${r},${g},${b})`;
}
RENDER.t5 = function () {
  document.getElementById('tlEco').onclick = () => setTl('eco');
  document.getElementById('tlSpin').onclick = () => setTl('spin');
  drawTimeline();
};
function setTl(mode) {
  tlMode = mode;
  document.getElementById('tlEco').classList.toggle('active', mode === 'eco');
  document.getElementById('tlSpin').classList.toggle('active', mode === 'spin');
  drawTimeline();
}

// ========== 任务 6：全天曲线 ==========
let dcMode = 'eco';
function drawDaily() {
  const res = dcMode === 'eco' ? D['daily-curve-eco'] : D['daily-curve-spin'];
  if (!res) return;
  const H = res.horizonUs;
  const xOf = (i, n) => 56 + (i / (n - 1)) * (window.innerWidth - 180);
  // 功耗
  (function () {
    const { ctx, w, h } = setup(document.getElementById('dailyPower'));
    const box = { x: 56, y: 14, w: w - 76, h: h - 30 };
    const bk = res.buckets, n = bk.length;
    const pmax = Math.max(...bk.map(b => b.avgPowerW)) * 1.1;
    axes(ctx, box, { min: 0, max: n - 1, ticks: 6, fmt: i => hourLabel(i, n) },
      { min: 0, max: pmax, fmt: v => v.toFixed(0) + 'W' });
    const pts = bk.map((b, i) => [xOf(i, n), box.y + box.h - (b.avgPowerW / pmax) * box.h]);
    line(ctx, pts, '#d29922', 2);
    ctx.fillStyle = '#e6edf3'; ctx.font = '12px sans-serif';
    ctx.fillText('整机平均功耗（' + dcMode + '，均值 ' + res.powerAvgW.toFixed(1) + 'W）', box.x, box.y - 2);
    markLunch(ctx, box, n);
  })();
  // 延迟
  (function () {
    const { ctx, w, h } = setup(document.getElementById('dailyLat'));
    const box = { x: 56, y: 14, w: w - 76, h: h - 30 };
    const bk = res.buckets, n = bk.length;
    const vals = bk.filter(b => b.p99us > 0).map(b => b.p99us);
    const pmax = Math.max(...vals) * 1.15;
    axes(ctx, box, { min: 0, max: n - 1, ticks: 6, fmt: i => hourLabel(i, n) },
      { min: 0, max: pmax, fmt: fmtUS });
    const p99 = bk.map((b, i) => b.p99us > 0 ? [xOf(i, n), box.y + box.h - (b.p99us / pmax) * box.h] : null).filter(Boolean);
    const mean = bk.map((b, i) => b.avgLatUs > 0 ? [xOf(i, n), box.y + box.h - (b.avgLatUs / pmax) * box.h] : null).filter(Boolean);
    line(ctx, p99, '#f85149', 2, [6, 4]);
    line(ctx, mean, '#2f81f7', 2);
    legendRow(ctx, [['#f85149', 'p99', [6, 4]], ['#2f81f7', '均值', []]], box.x, box.y - 2);
    markLunch(ctx, box, n);
  })();
}
function hourLabel(i, n) {
  // 窗口 9:00 起，按桶位置换算
  const hour = 9 + (i / (n - 1)) * 6;
  const hh = Math.floor(hour), mm = Math.round((hour - hh) * 60);
  return hh + ':' + String(mm).padStart(2, '0');
}
function markLunch(ctx, box, n) {
  // 午休 11:30-13:00 对应窗口位置
  const a = (11.5 - 9) / 6, b = (13 - 9) / 6;
  const x1 = box.x + a * box.w, x2 = box.x + b * box.w;
  ctx.fillStyle = 'rgba(139,152,169,0.12)';
  ctx.fillRect(x1, box.y, x2 - x1, box.h);
  ctx.fillStyle = '#8b98a9'; ctx.font = '10px sans-serif';
  ctx.fillText('午休 11:30–13:00', x1 + 4, box.y + 12);
}
RENDER.t6 = function () {
  document.getElementById('dcEco').onclick = () => { dcMode = 'eco'; toggleMini('dcEco', 'dcSpin'); drawDaily(); };
  document.getElementById('dcSpin').onclick = () => { dcMode = 'spin'; toggleMini('dcSpin', 'dcEco'); drawDaily(); };
  drawDaily();
};
function toggleMini(on, off) {
  document.getElementById(on).classList.add('active');
  document.getElementById(off).classList.remove('active');
}

// ---------- 图例与启动 ----------
(function initLegend() {
  const el = document.getElementById('cstateLegend');
  CSTATE_NAMES.forEach((n, i) => {
    const s = document.createElement('span');
    s.innerHTML = `<i class="sw" style="background:${CSTATE_COLORS[i]}"></i>${n}`;
    el.appendChild(s);
  });
  el.insertAdjacentHTML('beforeend', '<span><i class="sw" style="background:#2ea043"></i>C0 忙碌</span><span><i class="sw" style="background:#8b6914"></i>忙等保活</span>');
})();

loadAll().then(() => { renderTab('t1'); }).catch(e => {
  document.querySelector('main').insertAdjacentHTML('afterbegin',
    `<div class="card" style="border-color:#f85149">数据加载失败：${e.message}。请先运行 go run ./cmd/powersim 生成 web/data。</div>`);
});
