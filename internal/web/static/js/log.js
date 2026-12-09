/* ══════════════════════════════════════════════
   ④ log 日志中心：SSE 实时流消费、暂停（不断流）、
   关键字与级别过滤、自动跟随、断线重连横幅、导出
   ══════════════════════════════════════════════ */

let logFlushTimer = null;
let logReconnectTimer = null;
let logWatchdog = null;
let logEventTimer = null;
let logStreamSeq = 0; // 代际号：切换服务/离开区块后旧异步回调据此失效
let logEventSeq = 0;
const EVENT_POLL_MS = 5000;
const EVENT_TYPE_LABEL = {
  start: '启动', stop: '停止', restart: '重启', backoff: '退避',
  alert: '告警', upgrade: '升级', publish: '发布', settings: '配置',
};
const EVENT_LEVEL_LABEL = { info: '信息', warn: '警告', error: '错误' };
const logView = { rendered: 0 };
const LOG_BACKOFF = [2000, 4000, 8000, 16000, 30000];

/* 前端日志缓冲上限：以设置为准（logQuota.bufferLines，500–5000），
   设置未加载或越界时回落默认值。此前一律硬编码 2000，导致设置项改了不生效。 */
function logBufferMax() {
  const v = state.settings && state.settings.logQuota && state.settings.logQuota.bufferLines;
  const n = Number(v);
  if (!Number.isFinite(n) || n < 500 || n > 5000) return LOG_BUFFER_MAX_DEFAULT;
  return Math.floor(n);
}

/* ── 生命周期 ── */
function logCenterEnter() {
  fillLogServiceSelect();
  if (state.log.pendingService) {
    const sel = el('log-service');
    const want = state.log.pendingService;
    state.log.pendingService = '';
    if (sel && Array.from(sel.options).some(o => o.value === want)) sel.value = want;
  }
  const source = state.log.pendingSource || state.log.source || 'output';
  state.log.pendingSource = '';
  setLogSource(source);
}
function openServiceLogs(id) {
  state.log.pendingService = String(id);
  state.log.pendingSource = 'output';
  if (currentSection === 'log') logCenterEnter();
  else switchSection('log');
}
function openServiceEvents(id) {
  state.log.pendingService = String(id);
  state.log.pendingSource = 'event';
  if (currentSection === 'log') logCenterEnter();
  else switchSection('log');
}
function logCenterLeave() {
  closeLogStreamConn();
  stopEventPoll();
  state.log.connected = false;
  setLogLed('off');
  setText('log-conn-text', '未连接');
}
function logVisibility(hidden) {
  if (state.log.source !== 'event' || currentSection !== 'log') return;
  if (hidden) stopEventPoll();
  else { loadEvents(); startEventPoll(); }
}

function fillLogServiceSelect() {
  const sel = el('log-service');
  const cur = sel.value;
  // 被管服务日志走 svclog（fork 接管 stdout/stderr，平台侧落盘）；选项值为服务 id。
  // logPolicy.mode=file 的服务同样只有标准输出进日志页（不读服务自写文件）。
  let html = '<option value="">全部服务（含平台）</option><option value="platform">仅平台自身</option>';
  state.services.forEach(s => {
    html += '<option value="' + s.id + '">' + escapeHtml(svcTitle(s)) + '</option>';
  });
  sel.innerHTML = html;
  if (cur && sel.querySelector('option[value="' + cur + '"]')) sel.value = cur;
}
function onLogServiceChange() {
  if (state.log.source === 'event') loadEvents();
  else openLogStream();
}
function onLogLevelChange() {
  if (state.log.source === 'event') {
    state.log.eventLevel = val('log-level');
    loadEvents();
  } else {
    state.log.outputLevel = val('log-level');
    refilterLogs();
  }
}
const onLogKeywordInput = debounce(() => {
  if (state.log.source === 'event') renderEvents();
  else refilterLogs();
}, 200);

/* ── 连接（快照 + SSE 实时流） ── */
function closeLogStreamConn() {
  if (state.log.es) { try { state.log.es.close(); } catch (e) { } state.log.es = null; }
  clearTimeout(logFlushTimer); logFlushTimer = null;
  clearTimeout(logReconnectTimer); logReconnectTimer = null;
  clearInterval(logWatchdog); logWatchdog = null;
}
function openLogStream() {
  closeLogStreamConn();
  const seq = ++logStreamSeq; // 本次打开代际：旧 .then 回调据此失效
  const svc = el('log-service').value;
  state.log.serviceFilter = svc;
  state.log.lines = [];
  state.log.pendingCount = 0;
  state.log.truncated = false;
  state.log.cursor = '';
  logView.rendered = 0;
  setLogLed('off');
  setText('log-conn-text', '连接中…');
  el('log-console').textContent = '连接中…';
  updatePauseBadge();
  updateLogBufferInfo();
  const query = '/logs?service=' + encodeURIComponent(svc) + '&limit=200';
  apiGetWithHeaders(query).then(res => {
    if (seq !== logStreamSeq) return; // 已切换到新流/已离开区块，丢弃过期快照
    handleLogSnapshot(res.data || []);
    /* 续接点由服务端给出（每个日志源最后一行的序号）：实时流从它之后开始补，
       同一毫秒内的后续行不会漏，快照里已有的行也不会重复。 */
    state.log.cursor = (res.headers && res.headers.get('X-Log-Cursor')) || '';
    startLogStream(svc);
  }).catch(() => {
    if (seq !== logStreamSeq) return;
    /* 快照失败也尝试拉起流（重连横幅由流错误路径接管） */
    startLogStream(svc);
    onStreamError();
  });
}
function startLogStream(svc) {
  // svc 为空（"全部服务"）即平台自身日志流：后端对 "" 与 "platform" 一视同仁。
  // cursor=快照续接点（服务端给出）：初始转储只补快照之后的增量；EventSource 原生重连
  // 按同一 URL 重放，同样只补断线期间的增量，不会重复已渲染的行。
  const cursor = state.log.cursor ? '&cursor=' + encodeURIComponent(state.log.cursor) : '';
  const es = new EventSource('/api/logs/stream?service=' + encodeURIComponent(svc) + cursor);
  state.log.es = es;
  state.log.lastEventAt = Date.now();
  es.onopen = () => { setLogConnected(); };
  es.onmessage = ev => {
    state.log.lastEventAt = Date.now();
    if (!ev.data || ev.data === '__heartbeat') return; /* 心跳不渲染 */
    try { ingestLogLines([JSON.parse(ev.data)]); } catch (e) { /* 非 JSON 忽略 */ }
  };
  es.onerror = () => { if (es.readyState === 2) onStreamError(); };
  /* 40s 心跳超时自检（防半开连接） */
  logWatchdog = setInterval(() => {
    if (Date.now() - state.log.lastEventAt > 40000) {
      try { es.close(); } catch (e) { }
      onStreamError();
    }
  }, 5000);
}
function handleLogSnapshot(rows) {
  state.log.lines = rows.slice(-logBufferMax());
  logView.rendered = 0;
  state.log.needRebuild = false;
  if (state.log.reconnectAttempts > 0) {
    setConnBanner('ok', '<i class="bi bi-check-circle-fill me-1"></i>已恢复连接');
    setTimeout(() => { if (el('log-conn-banner').classList.contains('is-ok')) el('log-conn-banner').classList.add('d-none'); }, 2000);
  }
  state.log.reconnectAttempts = 0;
  setLogConnected();
  refilterLogs();
  logScrollBottom();
}
function setLogConnected() {
  state.log.connected = true;
  setLogLed('on');
  setText('log-conn-text', '实时');
}

/* ── 断线重连（交互说明 5.3） ── */
function onStreamError() {
  if (currentSection !== 'log') return;
  state.log.connected = false;
  state.log.reconnectAttempts++;
  const n = state.log.reconnectAttempts;
  appendLogSeparator('连接断开 ' + fmtClock(Date.now()));
  setLogLed('warn');
  setText('log-conn-text', '重连中');
  if (n >= 5) {
    setConnBanner('err', '<i class="bi bi-wifi-off me-1"></i>无法连接日志服务，请检查平台状态 <button class="btn btn-sm btn-outline-secondary py-0 ms-2" onclick="retryLogConnect()"><i class="bi bi-arrow-clockwise me-1"></i>手动重试</button>');
    return;
  }
  setConnBanner('warn', '<i class="bi bi-wifi-off me-1"></i>日志连接已断开，正在重连…（第 ' + n + ' 次）');
  clearTimeout(logReconnectTimer);
  logReconnectTimer = setTimeout(() => openLogStream(), LOG_BACKOFF[Math.min(n - 1, LOG_BACKOFF.length - 1)]);
}
function retryLogConnect() {
  state.log.reconnectAttempts = 0;
  clearTimeout(logReconnectTimer);
  openLogStream();
}
function setConnBanner(kind, html) {
  const b = el('log-conn-banner');
  b.className = 'log-conn-banner mt-3 is-' + kind;
  b.innerHTML = html;
  b.classList.remove('d-none');
  b.setAttribute('role', kind === 'err' ? 'alert' : 'status');
}
function setLogLed(kind) {
  const led = el('log-conn-led');
  const cls = { on: 'led led-on', off: 'led led-off', warn: 'led led-warn', err: 'led led-err' }[kind] || 'led led-off';
  led.className = cls;
}

/* ── 行渲染 / 过滤 ── */
function logLineHtml(l, opts) {
  if (l.sep) return '<span class="log-sep">── ' + escapeHtml(l.text) + ' ──</span>\n';
  const ts = l.ts ? fmtClock(l.ts) : '--:--:--';
  const lvl = (l.level || 'INFO').toUpperCase();
  const lvlCls = (LOG_LEVEL_META[lvl] || {}).cls || '';
  let msg = escapeHtml(l.msg || '');
  const kw = opts && opts.keyword;
  if (kw) {
    const escKw = escapeHtml(kw).replace(/[.*+?^${}()|[\]\\]/g, '\\$&');
    if (escKw) msg = msg.replace(new RegExp(escKw, 'gi'), m => '<mark class="log-hit">' + m + '</mark>');
  }
  const svcPart = (opts && opts.omitService) ? '' : ' <span class="log-svc">[' + escapeHtml(l.service || '') + ']</span>';
  return '<span class="log-ts">' + ts + '</span> <span class="' + lvlCls + '">' + lvl + '</span>' + svcPart + ' ' + msg + '\n';
}
function matchesLogFilter(l, kw, lvl) {
  if (l.sep) return true;
  if (lvl && (l.level || '').toUpperCase() !== lvl) return false;
  if (kw && !((l.msg + ' ' + l.service + ' ' + (l.level || '')).toLowerCase().includes(kw.toLowerCase()))) return false;
  return true;
}
function refilterLogs() {
  const c = el('log-console');
  const kw = state.log.keyword = val('log-keyword');
  const lvl = state.log.levelFilter = val('log-level');
  const omit = !!state.log.serviceFilter;
  const visible = state.log.lines.filter(l => matchesLogFilter(l, kw, lvl));
  if (!visible.length) {
    if (!state.log.lines.length) c.textContent = state.log.connected ? '等待日志…' : '连接中…';
    else c.textContent = '无匹配 “' + kw + '” 的日志行（缓冲 ' + state.log.lines.length + ' 行）';
  } else {
    c.innerHTML = visible.map(l => logLineHtml(l, { keyword: kw, omitService: omit })).join('');
  }
  logView.rendered = state.log.lines.length;
  updateLogBufferInfo();
}
function ingestLogLines(rows) {
  if (!rows || !rows.length) return;
  const lines = state.log.lines;
  let removed = 0;
  for (const r of rows) {
    lines.push(r);
    if (lines.length > logBufferMax()) { lines.shift(); removed++; state.log.truncated = true; }
  }
  if (removed) { logView.rendered = Math.max(0, logView.rendered - removed); state.log.needRebuild = true; }
  if (state.log.paused) {
    state.log.pendingCount += rows.length;
    updatePauseBadge();
    updateLogBufferInfo();
    return;
  }
  if (logFlushTimer) return;
  logFlushTimer = setTimeout(() => {
    logFlushTimer = null;
    if (state.log.needRebuild) { state.log.needRebuild = false; refilterLogs(); logScrollBottomMaybe(); }
    else flushLogAppend();
  }, 180);
}
function flushLogAppend() {
  const c = el('log-console');
  const lines = state.log.lines;
  if (logView.rendered === 0) c.innerHTML = '';
  if (logView.rendered >= lines.length) { updateLogBufferInfo(); return; }
  const near = consoleNearBottom();
  const kw = state.log.keyword;
  const lvl = state.log.levelFilter;
  const omit = !!state.log.serviceFilter;
  let html = '';
  // 实时追加也必须过级别/关键字过滤（此前新行绕过过滤直接显示，行为不一致）。
  for (let i = logView.rendered; i < lines.length; i++) {
    if (!matchesLogFilter(lines[i], kw, lvl)) continue;
    html += logLineHtml(lines[i], { keyword: kw, omitService: omit });
  }
  c.insertAdjacentHTML('beforeend', html);
  logView.rendered = lines.length;
  updateLogBufferInfo();
  if (near) c.scrollTop = c.scrollHeight;
  else showLogJump(true);
}
function appendLogSeparator(text) {
  state.log.lines.push({ sep: true, text });
  if (!state.log.paused && logFlushTimer === null) {
    const c = el('log-console');
    c.insertAdjacentHTML('beforeend', logLineHtml({ sep: true, text }, {}));
    logView.rendered = state.log.lines.length;
  }
}
function consoleNearBottom() {
  const c = el('log-console');
  return c.scrollHeight - c.scrollTop - c.clientHeight < 40;
}
function onLogScroll() { showLogJump(!consoleNearBottom()); }
function showLogJump(show) { el('log-jump').classList.toggle('d-none', !show); }
function logScrollBottom() { const c = el('log-console'); c.scrollTop = c.scrollHeight; showLogJump(false); }
function logScrollBottomMaybe() { const c = el('log-console'); if (consoleNearBottom()) { c.scrollTop = c.scrollHeight; } }
function logJumpBottom() { logScrollBottom(); }

function updateLogBufferInfo() {
  const n = state.log.lines.length;
  setText('log-buffer-info', '缓冲 ' + n + (n >= logBufferMax() ? '+（已截断）' : '') + ' 行 / ' + logBufferMax());
}

/* ── 暂停 / 清屏 ── */
function toggleLogPause() {
  state.log.paused = !state.log.paused;
  const btn = el('log-pause');
  if (state.log.paused) {
    btn.innerHTML = '<i class="bi bi-play-fill me-1"></i>继续';
    el('log-paused-tip').classList.remove('d-none');
  } else {
    btn.innerHTML = '<i class="bi bi-pause-fill me-1"></i>暂停';
    el('log-paused-tip').classList.add('d-none');
    state.log.pendingCount = 0;
    updatePauseBadge();
    refilterLogs();
    logScrollBottom();
  }
  updatePauseBadge();
}
function updatePauseBadge() {
  const badge = el('log-pending-badge');
  const n = state.log.pendingCount;
  badge.textContent = '+' + n;
  badge.classList.toggle('d-none', n === 0);
}
function confirmClearLogs() {
  confirmDialog({ title: '清空日志缓冲', html: '清空当前面板缓冲？<span class="text-muted">不影响后端日志存储。</span>', level: 'L1', confirmText: '清屏' })
    .then(ok => {
      if (!ok) return;
      state.log.lines = [];
      state.log.pendingCount = 0;
      state.log.truncated = false;
      logView.rendered = 0;
      updatePauseBadge();
      refilterLogs();
    });
}

/* ── 导出 ── */
function openLogExport() {
  fillLeServiceSelect();
  leModal.show();
}
function fillLeServiceSelect() {
  const sel = el('le-service');
  const cur = state.log.serviceFilter;
  let html = '<option value="">全部服务（含平台）</option><option value="platform">仅平台自身</option>';
  state.services.forEach(s => {
    html += '<option value="' + s.id + '">' + escapeHtml(svcTitle(s)) + '</option>';
  });
  sel.innerHTML = html;
  if (cur && sel.querySelector('option[value="' + cur + '"]')) sel.value = cur;
}
function onLeRangeChange() {
  el('le-custom').classList.toggle('d-none', val('le-range') !== 'custom');
}
async function doLogExport() {
  const btn = el('le-confirm');
  btnBusy(btn, '导出中…');
  const finish = () => { btnIdle(btn); leModal.hide(); };
  const q = new URLSearchParams({ service: val('le-service'), range: val('le-range') });
  if (val('le-range') === 'custom') { q.set('from', val('le-from')); q.set('to', val('le-to')); }
  try {
    // 用 fetch + blob 下载：window.location 方案在非 2xx（如选中被管服务返回 501）
    // 时会把整个 SPA 导航到 JSON 错误响应，丢失全部界面状态。
    const r = await fetch('/api/logs/export?' + q.toString());
    if (!r.ok) {
      let msg = '导出失败（HTTP ' + r.status + '）';
      try { const j = await r.json(); if (j && j.msg) msg = j.msg; } catch (e) { }
      showToast('danger', msg);
      btnIdle(btn);
      return;
    }
    const blob = await r.blob();
    downloadBlob(blob, 'cairn-logs.zip');
    showToast('success', '日志已导出');
    finish();
  } catch (e) {
    showToast('danger', '导出失败：' + e.message);
    btnIdle(btn);
  }
}

/* ── 来源：程序输出 / 监管事件 ── */
function setLogSource(source) {
  source = source === 'event' ? 'event' : 'output';
  const prev = state.log.source || 'output';
  if (prev !== source) {
    if (prev === 'output') state.log.outputLevel = val('log-level');
    else state.log.eventLevel = val('log-level');
    state.log.source = source;
    fillLogLevelSelect(source);
    // 「全部级别」用空值表示，不能用 `|| 'warn+'` 判断是否设置过：空值会被当成
    // 没设置而落回默认的「警告及以上」，用户选的全部级别就恢复不回来。
    const saved = source === 'event' ? state.log.eventLevel : state.log.outputLevel;
    el('log-level').value = (saved === undefined || saved === null) ? (source === 'event' ? 'warn+' : '') : saved;
  }
  paintLogSource();
  if (source === 'event') {
    closeLogStreamConn();
    state.log.connected = false;
    if (prev !== 'event') state.log.eventsLoaded = false;
    loadEvents();
    startEventPoll();
  } else {
    stopEventPoll();
    openLogStream();
  }
}
function fillLogLevelSelect(source) {
  const sel = el('log-level');
  if (source === 'event') {
    sel.innerHTML = '<option value="warn+">警告及以上</option><option value="">全部级别</option><option value="info">信息</option><option value="warn">警告</option><option value="error">错误</option>';
  } else {
    sel.innerHTML = '<option value="">全部级别</option><option value="DEBUG">DEBUG</option><option value="INFO">INFO</option><option value="WARN">WARN</option><option value="ERROR">ERROR</option>';
  }
}
function paintLogSource() {
  const event = state.log.source === 'event';
  el('log-src-output').classList.toggle('market-tab-active', !event);
  el('log-src-event').classList.toggle('market-tab-active', event);
  el('log-console-wrap').classList.toggle('d-none', event);
  el('log-events').classList.toggle('d-none', !event);
  el('log-stream-tools').classList.toggle('is-hidden', event);
  el('log-conn-led').classList.toggle('d-none', event);
  el('log-conn-text').classList.toggle('d-none', event);
  if (!event) el('log-conn-banner').classList.add('d-none');
  setText('log-sub', event
    ? '平台记下的启停、告警、升级和发布。默认只看警告和错误，保留 30 天。'
    : '程序输出的实时跟踪、过滤和导出');
  if (event) setText('log-buffer-info', '最近 200 条');
  const kw = el('log-keyword');
  if (kw) kw.placeholder = event ? '过滤已加载的事件' : '即时过滤已缓冲行并高亮命中词';
}
function startEventPoll() {
  stopEventPoll();
  logEventTimer = setInterval(() => {
    if (currentSection === 'log' && state.log.source === 'event' && !document.hidden) loadEvents();
  }, EVENT_POLL_MS);
}
function stopEventPoll() {
  if (logEventTimer) { clearInterval(logEventTimer); logEventTimer = null; }
}
async function loadEvents() {
  const seq = ++logEventSeq;
  const level = val('log-level');
  const q = new URLSearchParams({ service: val('log-service'), limit: '200', level: level || 'all' });
  if (!state.log.eventsLoaded) {
    setHtml('log-events-state', loadingState('监管事件加载中…'));
  }
  try {
    const rows = await apiGet('/events?' + q.toString());
    if (seq !== logEventSeq) return;
    state.log.events = rows || [];
    state.log.eventsError = null;
    state.log.eventsLoaded = true;
    renderEvents();
  } catch (e) {
    if (seq !== logEventSeq) return;
    state.log.eventsError = e.message;
    state.log.eventsLoaded = true;
    renderEvents();
  }
}
function renderEvents() {
  const st = el('log-events-state');
  const tb = el('log-events-tbody');
  const wrap = el('log-events-table-wrap');
  if (state.log.eventsError && !state.log.events.length) {
    wrap.classList.add('d-none');
    st.innerHTML = errorState('监管事件加载失败：' + state.log.eventsError, 'loadEvents()');
    return;
  }
  const kw = (val('log-keyword') || '').trim().toLowerCase();
  const rows = state.log.events.filter(ev => {
    if (!kw) return true;
    const blob = (ev.message || '') + ' ' + (ev.serviceName || '') + ' ' + (EVENT_TYPE_LABEL[ev.type] || ev.type || '');
    return blob.toLowerCase().includes(kw);
  });
  setText('log-buffer-info', '最近 ' + state.log.events.length + ' 条');
  if (!rows.length) {
    tb.innerHTML = '';
    wrap.classList.add('d-none');
    const emptyText = state.log.events.length
      ? '没有符合关键字的事件'
      : (val('log-level') === 'warn+' ? '没有警告或错误' : '没有监管事件');
    st.innerHTML = emptyState('bi-journal-check', emptyText);
    return;
  }
  st.innerHTML = '';
  wrap.classList.remove('d-none');
  const kwRaw = (val('log-keyword') || '').trim();
  tb.innerHTML = rows.map(ev => {
    const lvl = (ev.level || 'info').toLowerCase();
    const badge = lvl === 'error' ? 'badge-err' : (lvl === 'warn' ? 'badge-r' : 'badge-plain');
    return '<tr>' +
      '<td class="event-time">' + escapeHtml(fmtDateTime(ev.at)) + '</td>' +
      '<td><span class="badge ' + badge + '">' + escapeHtml(EVENT_LEVEL_LABEL[lvl] || lvl) + '</span></td>' +
      '<td>' + escapeHtml(ev.serviceName || '—') + '</td>' +
      '<td>' + escapeHtml(EVENT_TYPE_LABEL[ev.type] || ev.type || '—') + '</td>' +
      '<td>' + highlightText(ev.message || '', kwRaw) + '</td>' +
      '</tr>';
  }).join('');
}
function highlightText(text, kw) {
  let msg = escapeHtml(text || '');
  if (!kw) return msg;
  const escKw = escapeHtml(kw).replace(/[.*+?^${}()|[\]\\]/g, '\\$&');
  if (!escKw) return msg;
  return msg.replace(new RegExp(escKw, 'gi'), m => '<mark class="log-hit">' + m + '</mark>');
}
