/* 市场：发现 / 产品套件。已安装只是卡片上的标记，清单在管理页。 */

const MARKET_TAB_HINT = {
  discover: '目录里的微服务。已安装的回到管理页启停。',
  product:  '产品套件一次装多个服务，装好后不会自动启动。',
};

/* ── 进入区块（switchSection 钩子） ── */
async function marketEnter() {
  if (state.market.stale || (!state.market.catalog && !state.market.catalogError)) {
    state.market.stale = false;
    await loadMarket();
  }
  renderMarketTabs();
  renderMarketTagChips();
  renderMarketGrid();
}
function marketLeave() { /* 无轮询，无需清理 */ }

/* 右上角刷新：重新拉取 hub 目录与产品，并更新本机安装状态。 */
async function refreshMarket(btnEl) {
  if (btnEl) btnBusy(btnEl, '刷新中…');
  try {
    await Promise.all([loadMarket(), loadServices(true)]);
    renderMarketTabs();
    renderMarketTagChips();
    renderMarketGrid();
    if (state.market.catalogError) showToast('danger', '市场刷新失败：' + state.market.catalogError);
  } catch (e) {
    showToast('danger', '市场刷新失败：' + e.message);
  } finally {
    if (btnEl) btnIdle(btnEl);
  }
}

function setMarketTab(key) {
  state.market.tab = key;
  state.market.activeTags = []; /* 切 tab 清空标签筛选 */
  renderMarketTabs();
  renderMarketTagChips();
  renderMarketGrid();
}
function toggleMarketTag(tag) {
  const t = state.market.activeTags;
  const i = t.indexOf(tag);
  if (i >= 0) t.splice(i, 1); else t.push(tag);
  renderMarketTagChips();
  renderMarketGrid();
}

/* ── 目录 join 运行时（name 对齐） ── */
function marketJoined() {
  const cat = state.market.catalog || [];
  const byName = {};
  state.services.forEach(s => { byName[s.name] = s; });
  return cat.map(c => {
    const svc = byName[c.name];
    return Object.assign({}, c, {
      installed: !!svc,
      disabled: !!(svc && !svc.enabled),
      installedVersion: svc ? (svc.version || '') : '',
      svcId: svc ? svc.id : null,
    });
  });
}

/* ── 当前 tab 数据集（数组） ── */
function marketItems() {
  const tab = state.market.tab === 'product' ? 'product' : 'discover';
  if (tab === 'product') return state.market.products || [];
  return marketJoined();
}

/* ── tab 栏 ── */
function renderMarketTabs() {
  const wrap = el('market-tabs');
  if (!wrap) return;
  const counts = {
    discover: (state.market.catalog || []).length,
    product: (state.market.products || []).length,
  };
  wrap.innerHTML = MARKET_TABS.map(t =>
    '<button class="market-tab' + (state.market.tab === t.key ? ' market-tab-active' : '') + '" onclick="setMarketTab(\'' + t.key + '\')">' +
    '<i class="bi ' + t.icon + ' me-1"></i>' + t.label +
    '<span class="market-tab-count">' + (counts[t.key] ?? 0) + '</span></button>'
  ).join('') +
  '<span class="market-tab-hint ms-auto">' + escapeHtml(MARKET_TAB_HINT[state.market.tab] || '') + '</span>';
}

/* ── 标签筛选（交集 AND） ── */
function marketTagPool() {
  const pool = {};
  marketItems().forEach(it => (it.tags || []).forEach(t => { pool[t] = (pool[t] || 0) + 1; }));
  return Object.keys(pool).sort((a, b) => pool[b] - pool[a] || a.localeCompare(b, 'zh')).map(t => ({ tag: t, count: pool[t] }));
}
function renderMarketTagChips() {
  const wrap = el('market-tag-chips');
  if (!wrap) return;
  const pool = marketTagPool();
  const active = state.market.activeTags;
  let html = '<button class="chip' + (!active.length ? ' chip-active' : '') + '" onclick="clearMarketTags()">全部</button>';
  html += pool.map(t =>
    '<button class="chip' + (active.includes(t.tag) ? ' chip-active' : '') + '" onclick="toggleMarketTag(\'' + escapeHtml(t.tag) + '\')">' +
    escapeHtml(t.tag) + '<span class="chip-count">' + t.count + '</span></button>'
  ).join('');
  if (active.length) html += '<button class="chip chip-clear" onclick="clearMarketTags()" title="清除标签筛选"><i class="bi bi-x-lg"></i></button>';
  wrap.innerHTML = html;
}
function clearMarketTags() {
  state.market.activeTags = [];
  renderMarketTagChips();
  renderMarketGrid();
}

/* ── 时间格式 ── */
function fmtAgo(ts) {
  if (!ts) return '—';
  const diff = Date.now() - ts;
  const d = Math.floor(diff / 86400000);
  if (d <= 0) return '今天';
  if (d < 30) return d + ' 天前';
  if (d < 365) return Math.floor(d / 30) + ' 个月前';
  return Math.floor(d / 365) + ' 年前';
}

/* ── 瀑布流渲染 ── */
function renderMarketGrid() {
  const grid = el('market-grid');
  const st = el('market-state');
  if (!grid) return;

  if (state.market.catalogError && !state.market.catalog) {
    grid.innerHTML = '';
    if (/尚未配置/.test(state.market.catalogError)) {
      st.innerHTML = emptyState('bi-hdd-network', 'Hub 未配置。到设置里填写远程升级服务器后再打开市场。',
        '<button class="btn btn-primary btn-sm mt-2" onclick="switchSection(\'settings\')">去设置</button>');
    } else {
      st.innerHTML = errorState('连不上 Hub：' + state.market.catalogError, 'marketRetry()');
    }
    return;
  }
  if (state.market.loading && !state.market.catalog) {
    grid.innerHTML = '';
    st.innerHTML = loadingState('市场目录加载中…');
    return;
  }

  const tab = state.market.tab;
  const active = state.market.activeTags;
  let items = marketItems().filter(it => active.every(t => (it.tags || []).includes(t)));

  if (!items.length) {
    grid.innerHTML = '';
    const tagged = active.length > 0;
    let text = '目录里还没有可安装的软件。';
    let extra = '';
    if (tagged) text = '该标签组合下暂无内容';
    else if (hubLinkState() === 'empty') text = tab === 'product' ? '目录是空的，Hub 上还没有产品套件。' : '目录是空的。Hub 已连通，还没有可安装的软件。';
    else if (tab === 'product') text = '还没有产品套件。';
    st.innerHTML = emptyState('bi-shop', text, extra);
    return;
  }
  st.innerHTML = '';
  grid.innerHTML = items.map(it => tab === 'product' ? productCardHtml(it) : marketCardHtml(it)).join('');
}
function marketRetry() { loadMarket().then(() => marketEnter()); }

/* ── 微服务卡片（瀑布流单元） ── */
function marketCardHtml(c) {
  const stMeta = c.installed
    ? (c.disabled ? '<span class="badge badge-muted">已禁用</span>' : '<span class="badge badge-ok">已安装</span>')
    : '<span class="badge badge-plain">未安装</span>';
  const depTags = (c.deps || []).length
    ? '<div class="market-card-deps"><i class="bi bi-arrow-repeat me-1"></i>' +
      c.deps.map(d => '<span class="mc-tag mc-tag-dep">' + escapeHtml(d) + '</span>').join('') + '</div>'
    : '';
  let actions;
  if (!c.installed) {
    actions = '<button class="btn btn-primary btn-sm" onclick="openInstallModal(\'' + escapeHtml(c.name) + '\')"><i class="bi bi-download me-1"></i>安装</button>';
  } else {
    actions = '<button class="btn btn-outline-primary btn-sm" onclick="switchSection(\'service\')"><i class="bi bi-sliders me-1"></i>去管理</button>';
  }
  return '<div class="market-card">' +
    '<div class="market-card-head">' +
      '<div class="model-card-icon"><i class="bi ' + (c.serviceType === 'opensource' ? 'bi-box-seam' : 'bi-app-window') + '"></i></div>' +
      '<div class="min-w-0">' +
        '<div class="market-card-name" title="' + escapeHtml(c.display || c.name) + '">' + escapeHtml(c.display || c.name) + '</div>' +
        '<div class="market-card-meta"><i class="bi bi-person me-1"></i>' + escapeHtml(c.author || '—') + '</div>' +
      '</div>' +
      stMeta +
    '</div>' +
    '<div class="market-card-version"><code>' + escapeHtml(c.installed ? (c.installedVersion || c.version) : c.version) + '</code>' +
      (c.installed && c.installedVersion !== c.version ? ' <span class="badge badge-r">目录 ' + escapeHtml(c.version) + '</span>' : '') +
      '<span class="ms-auto small" style="color:var(--muted-color)"><i class="bi bi-clock me-1"></i>' + fmtAgo(c.publishedAt) + '发布</span></div>' +
    '<div class="market-card-desc">' + escapeHtml(c.description || '') + '</div>' +
    '<div class="market-card-tags">' + (c.tags || []).map(t => '<span class="mc-tag">' + escapeHtml(t) + '</span>').join('') + '</div>' +
    depTags +
    '<div class="market-card-actions">' + actions + '</div>' +
    '</div>';
}

/* ── 产品套件卡（组合形态） ── */
function productCardHtml(p) {
  const joined = marketJoined();
  const byName = {};
  joined.forEach(c => { byName[c.name] = c; });
  const svcRows = (p.services || []).map(sv => {
    const j = byName[sv.name];
    const stateBadge = !j ? '<span class="badge badge-plain">未装</span>'
      : (j.disabled ? '<span class="badge badge-muted">已禁用</span>' : '<span class="badge badge-ok">' + escapeHtml(j.installedVersion || '已装') + '</span>');
    return '<li><span class="fw-semibold">' + escapeHtml(sv.name) + '</span><code class="ms-2">' + escapeHtml(sv.version) + '</code>' +
      '<span class="ms-auto">' + stateBadge + '</span></li>';
  }).join('');
  return '<div class="market-card market-card-product">' +
    '<div class="market-card-head">' +
      '<div class="model-card-icon"><i class="bi bi-box-seam"></i></div>' +
      '<div class="min-w-0">' +
        '<div class="market-card-name">' + escapeHtml(p.name) + '</div>' +
        '<div class="market-card-meta"><i class="bi bi-person me-1"></i>' + escapeHtml(p.author || '—') + ' · <code>' + escapeHtml(p.version) + '</code></div>' +
      '</div>' +
    '</div>' +
    '<div class="market-card-version"><span class="small" style="color:var(--muted-color)"><i class="bi bi-clock me-1"></i>' + fmtAgo(p.publishedAt) + '发布</span></div>' +
    '<div class="market-card-desc">' + escapeHtml(p.description || '') + '</div>' +
    '<div class="market-card-tags">' + (p.tags || []).map(t => '<span class="mc-tag">' + escapeHtml(t) + '</span>').join('') + '</div>' +
    '<ul class="market-card-svc-list">' + svcRows + '</ul>' +
    '<div class="market-card-actions">' +
      '<button class="btn btn-primary btn-sm" onclick="openInstallModal(\'' + escapeHtml(p.name) + '\', true)"><i class="bi bi-box-seam me-1"></i>安装套件</button>' +
    '</div>' +
    '</div>';
}

/* ══════════════ 市场安装流（包驱动：OTA 下载 → 部署管线；P0 修复） ══════════════ */
let installCtx = null; /* { manifest, suite:bool } */

function openInstallModal(name, isProduct) {
  const entry = isProduct
    ? (state.market.products || []).find(p => p.name === name)
    : (state.market.catalog || []).find(c => c.name === name);
  if (!entry) { showToast('warning', '未找到该条目的说明文档'); return; }
  if (isProduct) { openSuiteInstall(entry); return; }
  /* 目录条目即 manifest（同一 schema 两处消费） */
  const manifest = deepCopy(entry);
  installCtx = { manifest, suite: false };
  setText('im-name', manifest.displayName || manifest.name);
  setText('im-version', manifest.version || '—');
  setText('im-desc', manifest.description || '—');
  setText('im-author', manifest.author || '—');
  setText('im-tags', (manifest.tags || []).join(' · ') || '—');
  /* 依赖说明 */
  const depBanner = el('im-dep-banner');
  const deps = manifest.deps || [];
  const missing = deps.filter(d => !state.services.some(s => s.name === d));
  if (!deps.length) depBanner.innerHTML = '<i class="bi bi-check-circle me-2" style="color:var(--success)"></i>无前置依赖，可直接安装';
  else if (missing.length) depBanner.innerHTML = '<i class="bi bi-exclamation-triangle-fill me-2" style="color:var(--warning)"></i>依赖 <b>' + missing.map(escapeHtml).join('、') + '</b> 尚未安装，请先安装依赖（安装将被阻止）';
  else depBanner.innerHTML = '<i class="bi bi-check-circle me-2" style="color:var(--success)"></i>依赖已就绪：' + deps.map(escapeHtml).join('、');
  btnIdle(el('im-confirm'));
  installModal.show();
}

/* doInstall 包驱动安装（P0 修复）：依赖就绪检查 → POST /upgrade/apply
 *（服务不存在时后端自动走 install 模式）→ 复用升级任务弹窗展示
 * 下载 → 校验 → 预检 → 落盘 → 建档全程。
 *
 * 修复前的问题：POST /services/install 只传目录元数据、不带安装产物，
 * 后端必然因「缺少安装产物」拒绝——市场「安装」按钮从未真正可用。 */
async function doInstall() {
  if (!installCtx) return;
  const m = installCtx.manifest;
  const missing = (m.deps || []).filter(d => !state.services.some(s => s.name === d));
  if (missing.length) {
    showToast('warning', '请先安装依赖：' + missing.map(escapeHtml).join('、'));
    return;
  }
  if (upgradeLocked()) { showToast('warning', '已有部署任务进行中，请稍候'); return; }
  const btn = el('im-confirm');
  btnBusy(btn, '提交安装…');
  try {
    const r = await apiPost('/upgrade/apply', { name: m.name, channel: 'market' });
    installModal.hide();
    /* 复用升级任务的弹窗/横幅/轮询；mode=install 时管线走安装分支
     * （无停服阶段，swapping 阶段映射到「安装」）。 */
    state.update.taskId = r.taskId;
    state.update.taskActive = true;
    openUpgradeModal();
    startTaskPolling();
    renderTaskBanner();
    showToast('info', '已受理（安装 ' + (m.displayName || m.name) + ' ' + (m.version || '') + '），任务执行中');
  } catch (e) {
    showToast('danger', '安装受理失败：' + e.message);
  } finally {
    btnIdle(btn);
  }
}

/* ── 产品套件安装：按清单锁定的版本逐个安装（依赖顺序由套件定义保证） ── */
function openSuiteInstall(suite) {
  const catalog = state.market.catalog || [];
  const items = (suite.services || []).map(sv => {
    const cat = catalog.find(c => c.name === sv.name);
    return {
      name: sv.name,
      version: sv.version,
      displayName: (cat && (cat.displayName || cat.display)) || sv.name,
    };
  });
  if (!items.length) { showToast('warning', '套件清单为空'); return; }
  const rows = items.map(m => {
    const svc = state.services.find(s => s.name === m.name);
    const st = svc ? (svc.enabled ? '<span class="badge badge-ok">已装 ' + escapeHtml(svc.version || '') + '</span>' : '<span class="badge badge-muted">已禁用</span>') : '<span class="badge badge-plain">未装</span>';
    return '<li class="mt-1 d-flex align-items-center"><span class="fw-semibold">' + escapeHtml(m.displayName || m.name) + '</span><code class="ms-2">' + escapeHtml(m.version || '未指定') + '</code><span class="ms-auto">' + st + '</span></li>';
  }).join('');
  confirmDialog({
    title: '安装产品套件 · ' + suite.name,
    html: '将按依赖顺序安装以下 <b>' + items.length + '</b> 个微服务，版本以套件清单为准：<ul class="mt-2 mb-0 ps-3" style="font-size:13px;">' + rows + '</ul>' +
      '<div class="mt-2 text-muted" style="font-size:12.5px;">已是该版本的会跳过。任一失败会停住，后面的不会装。装好的服务不会自动启动。</div>',
    level: 'L1', confirmText: '开始安装',
  }).then(ok => { if (ok) installSuite(items); });
}

/* installSuite 按套件锁定版本逐个提交安装并等待终态。 */
async function installSuite(items) {
  /* 与单服务安装一样占用「任务进行中」：安装期间其他升级入口会被后端拒绝，
     先在这里锁住并说明原因，而不是让用户点了才看到「受理失败」。 */
  state.update.taskActive = true;
  renderTaskBanner();
  try {
    return await runSuiteInstall(items);
  } finally {
    state.update.taskActive = false;
    renderTaskBanner();
  }
}

async function runSuiteInstall(items) {
  const results = items.map(() => 'wait');
  let cursor = 0;
  let failed = null;
  renderSuiteRun(items, cursor, results, '');
  for (let i = 0; i < items.length; i++) {
    const m = items[i];
    cursor = i;
    renderSuiteRun(items, cursor, results, '');
    if (!m.version) { results[i] = 'fail'; failed = { name: m.name, msg: '套件未指定版本' }; break; }
    const installed = state.services.find(s => s.name === m.name);
    if (installed && installed.version === m.version) { results[i] = 'skip'; continue; }
    try {
      const r = await apiPost('/upgrade/apply', { name: m.name, version: m.version, channel: 'market' });
      if (r.skipped) { results[i] = 'skip'; continue; }
      const ok = await waitUpgradeTaskDone(r.taskId);
      if (!ok) { results[i] = 'fail'; failed = { name: m.name, msg: '部署任务失败' }; break; }
      results[i] = 'ok';
      await loadServices(true);
    } catch (e) { results[i] = 'fail'; failed = { name: m.name, msg: e.message }; break; }
  }
  if (failed) {
    for (let i = 0; i < results.length; i++) if (results[i] === 'wait') results[i] = 'left';
  }
  const landed = results.map((r, i) => (r === 'ok' || r === 'skip') ? (items[i].displayName || items[i].name) : null).filter(Boolean);
  const fresh = results.filter(r => r === 'ok').length;
  const skipped = results.filter(r => r === 'skip').length;
  const note = failed
    ? '停在「' + failed.name + '」：' + failed.msg + '。已经落地的有：' + (landed.join('、') || '无') + '。新装上的不会自动启动。'
    : '新装 ' + fresh + ' 个，跳过 ' + skipped + ' 个。新装上的不会自动启动。';
  renderSuiteRun(items, -1, results, note);
  renderMarketGrid();
}

function renderSuiteRun(items, cursor, results, note) {
  const box = el('suite-run');
  if (!box) return;
  const label = { wait: '等待', ok: '已安装，未运行', skip: '已是该版本，跳过', fail: '失败', left: '未安装' };
  box.classList.remove('d-none');
  box.innerHTML = '<div class="panel-title"><i class="bi bi-box-seam" style="color:var(--primary)"></i>套件安装</div>' +
    '<ul class="mb-2">' + items.map((m, i) => {
      const st = results[i] === 'wait' && i === cursor ? '进行中' : (label[results[i]] || '等待');
      return '<li>' + escapeHtml(m.displayName || m.name) + ' <code>' + escapeHtml(m.version || '') + '</code> · ' + st + '</li>';
    }).join('') + '</ul>' +
    (note ? '<p class="small mb-2">' + escapeHtml(note) + '</p>' : '') +
    '<button class="btn btn-outline-primary btn-sm" type="button" onclick="switchSection(\'service\')">去管理页启动</button>';
}

/* waitUpgradeTaskDone 轮询部署任务至终态（success → true / failed → false）。
 * 内联等待：不占 update.js 的全局任务弹窗态（套件逐个装时弹窗不弹）。
 * 任务查询连续失败 10 次按失败处理（平台重启/网络异常时防死等）。 */
function waitUpgradeTaskDone(taskId) {
  return new Promise(resolve => {
    let errs = 0;
    const timer = setInterval(async () => {
      try {
        const t = await apiGet('/upgrade/tasks/' + encodeURIComponent(taskId));
        errs = 0;
        if (t.phase === 'success') { clearInterval(timer); resolve(true); }
        else if (t.phase === 'failed') { clearInterval(timer); resolve(false); }
      } catch (e) {
        if (++errs >= 10) { clearInterval(timer); resolve(false); }
      }
    }, 1000);
  });
}
