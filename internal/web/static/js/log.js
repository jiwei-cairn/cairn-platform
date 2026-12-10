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

/* fillServiceSelect 填一个「日志来源」下拉：全部 / 仅平台 / 各个服务。
   日志页和导出弹窗各有一个，选项相同，只是记住选中值的方式不同。 */
function fillServiceSelect(id, current) {
  const sel = el(id);
  // 被管服务日志走 svclog（fork 接管 stdout/stderr，平台侧落盘）；选项值为服务 id。
  // logPolicy.mode=file 的服务同样只有标准输出进日志页（不读服务自写文件）。
  let html = '<option value="">全部服务（含平台）</option><option value="platform">仅平台自身</option>';
  state.services.forEach(s => {
    html += '<option value="' + s.id + '">' + escapeHtml(svcTitle(s)) + '</option>';
  });
  sel.innerHTML = html;
  if (current && sel.querySelector('option[value="' + current + '"]')) sel.value = current;
}
function fillLogServiceSelect() { fillServiceSelect('log-service', el('log-service').value); }
function fillLeServiceSelect() { fillServiceSelect('le-service', state.log.serviceFilter); }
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
