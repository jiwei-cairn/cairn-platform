/* ══════════════════════════════════════════════
   升级：远程清单或本地包，任务轮询，升级历史。
     换回旧版是再上传一份旧包，不会自动回滚。
   主理人裁决：apply 返回 taskId，统一任务轮询
   ══════════════════════════════════════════════ */

let upTaskTimer = null;

function updateStartPolling() {
  loadUpdateAll();
  // USB/OTG 已裁撤（decisions.md A2）：无轮询任务。
  if (state.update.taskActive && state.update.taskId) startTaskPolling();
}
function upgradeLocked() { return !!state.update.taskActive; }
/* 任务状态查询连续失败这么多次后放弃（网络断了或平台在重启）。 */
const TASK_POLL_MAX_ERRORS = 5;

async function loadUpdateAll() {
  renderRecordsLoading();
  try { await loadServices(true); } catch (e) { /* services 错误态由卡片列表呈现 */ }
  renderServiceCards();
  loadUpgradeRecords();
  renderUpgradeSourceBanner();
}
function retryLoadUpdate() { loadUpdateAll(); }

function renderRecordsLoading() {
  setHtml('up-records-state', loadingState('升级历史加载中…'));
  setHtml('up-records-tbody', '');
}

/* ── 远程服务器状态卡 ── */
function renderUpgradeSourceBanner() {
  const ota = (state.settings && state.settings.ota) || {};
  const b = el('up-upgrade-source-banner');
  if (!ota.serverUrl) {
    b.innerHTML = '<i class="bi bi-hdd-network me-2" style="color:var(--warning)"></i>尚未配置远程升级服务器，OTA 不可用（仍可通过本地包升级）。' +
      '<button class="btn btn-sm btn-outline-secondary py-0 ms-2" onclick="switchSection(\'settings\')">去设置</button>';
    el('up-check-btn').disabled = true;
    el('up-check-btn').title = '请先在系统设置中配置远程升级服务器';
    return;
  }
  el('up-check-btn').disabled = upgradeLocked() || state.update.checking;
  el('up-check-btn').title = '';
  const when = state.update.checkedAt ? fmtClock(state.update.checkedAt) : '尚未检查';
  const cnt = Object.keys(state.update.available).length;
  b.innerHTML = '<i class="bi bi-hdd-network me-2" style="color:var(--primary)"></i>OTA 源：<b>' + escapeHtml(ota.serverUrl) + '</b>' +
    ' · 上次检查 ' + when + (state.update.checkedAt ? ' · ' + cnt + ' 条可用' : '') +
    ' <span class="text-muted">（静态清单 /cairn/services/index.json）</span>';
}

/* ── OTA 检查更新（新清单协议：services[]） ── */
async function checkUpdates() {
  if (upgradeLocked() || state.update.checking) return;
  const btn = el('up-check-btn');
  btnBusy(btn, '检查中…');
  state.update.checking = true;
  try {
    const r = await apiPost('/upgrade/check', {});
    state.update.check = r; /* 原始结果（enabled/offline/services） */
    state.update.checkedAt = Date.now();
    state.update.available = {}; /* name → 条目 */
    (r.services || []).forEach(it => { if (it.hasUpdate) state.update.available[it.name] = it; });
    renderServiceCards();
    renderUpgradeSourceBanner();
    const n = Object.keys(state.update.available).length;
    let msg;
    if (r.reason === 'no_account') msg = '还没填写 Hub 用户名和口令，显示内置清单';
    else if (r.offline) msg = 'OTA 服务器不可达，显示内置清单';
    else msg = n ? '发现 ' + n + ' 个可升级服务' : '全部服务已是最新版本';
    showToast('info', msg);
    renderUsOta();
  } catch (e) {
    showToast('danger', '检查失败：' + e.message);
  }
  state.update.checking = false;
  btnIdle(btn);
  renderUpgradeSourceBanner();
}

/* ── 单服务 OTA 升级（L1 确认，apply by name） ── */
function confirmUpgradeSvc(serviceId) {
  if (upgradeLocked()) return;
  const row = svcById(serviceId);
  if (!row) return;
  const item = state.update.available[row.name];
  if (!item) return;
  confirmDialog({
    title: '升级服务（OTA）',
    html: '<b>' + escapeHtml(svcDisplayName(row)) + '</b>：<code>' + escapeHtml(row.version || '—') + '</code> → <code>' + escapeHtml(item.latest) + '</code>' +
      '<div class="mt-1 text-muted">来源 OTA 最新版 · ' + fmtBytes(item.sizeBytes || 0) + ' · 升级期间服务将短暂停止</div>',
    level: 'L1', confirmText: '确认升级',
  }).then(ok => { if (ok) { closeUpgradeSource(); startUpgrade({ name: row.name }); } });
}

async function startUpgrade(body) {
  if (upgradeLocked()) { showToast('warning', '已有升级任务进行中'); return; }
  try {
    const r = await apiPost('/upgrade/apply', body);
    beginUpgradeTask(r.taskId);
    renderServiceCards();
    loadUpgradeRecords();
    renderUpgradeSourceBanner();
  } catch (e) {
    showToast('danger', '升级受理失败：' + e.message);
  }
}

/* 阶段条与任务队列的 phase 同名。首装没有停服和发起启动；本地包没有下载。 */
function upgradePhases(t) {
  const phases = [];
  if (t && t.source === 'ota') phases.push({ key: 'downloading', label: '下载' });
  phases.push({ key: 'verifying', label: '校验' }, { key: 'precheck', label: '预检' });
  if (!t || t.mode !== 'install') phases.push({ key: 'stopping', label: '停服' });
  phases.push({ key: 'swapping', label: '换文件' });
  if (!t || t.mode !== 'install') phases.push({ key: 'starting', label: '发起启动' });
  return phases;
}
function adaptTask(t) {
  const phases = upgradePhases(t);
  const terminal = t.phase === 'success' || t.phase === 'failed';
  let idx = phases.findIndex(p => p.key === t.phase);
  if (t.phase === 'queued') idx = 0;
  if (terminal) idx = phases.length - 1;
  if (idx < 0) idx = 0;
  return {
    status: terminal ? t.phase : 'running',
    phase: terminal ? phases[idx].key : (t.phase === 'queued' ? phases[0].key : t.phase),
    phaseIndex: idx,
    phases,
    mode: t.source === 'ota' ? 'ota' : 'manual',
    deployMode: t.mode,
    serviceName: t.name, targetVersion: t.toVersion, fromVersion: t.fromVersion,
    detail: t.error || t.detail || '', source: t.source, taskId: t.taskId,
  };
}

/* ── 任务轮询（1s，主理人裁决的统一任务接口） ── */
/* beginUpgradeTask 任务已受理：记下任务号、标记进行中，打开进度弹窗并开始轮询。
   升级、本地上传、市场安装三条入口都走这里。 */
function beginUpgradeTask(taskId) {
  state.update.taskId = taskId;
  state.update.taskActive = true;
  openUpgradeModal();
  startTaskPolling();
  renderTaskBanner();
}

function startTaskPolling() {
  stopTaskPolling();
  upTaskTimer = startPolling(pollUpgradeTask, 1000);
  pollUpgradeTask();
}
function stopTaskPolling() { upTaskTimer = stopPolling(upTaskTimer); }
async function pollUpgradeTask() {
  if (!state.update.taskId) return;
  try {
    const raw = await apiGet('/upgrade/tasks/' + encodeURIComponent(state.update.taskId));
    const t = adaptTask(raw);
    state.update.taskSnapshot = t;
    renderUpgradeModal(t);
    renderTaskBanner(t);
    if (!['running'].includes(t.status)) finalizeUpgrade(raw, t);
  } catch (e) {
    /* 任务查询失败：静默重试，连续多次后放弃 */
    state.update._taskErrors = (state.update._taskErrors || 0) + 1;
    if (state.update._taskErrors >= TASK_POLL_MAX_ERRORS) {
      stopTaskPolling();
      state.update.taskActive = false; state.update.taskId = null;
      showToast('danger', '升级任务状态查询失败：' + e.message);
      renderTaskBanner();
    }
  }
}
function finalizeUpgrade(raw, t) {
  stopTaskPolling();
  state.update._taskErrors = 0;
  state.update.taskActive = false;
  state.update.taskId = null;
  if (t.status === 'success') showToast('success', '部署成功：' + (t.targetVersion || '完成') + '（启动结果由运行监控接管）');
  else showToast('danger', '部署失败：' + (t.detail || raw.error || '未知原因'));
  el('um-bg').classList.add('d-none');
  el('um-close').classList.remove('d-none');
  renderTaskBanner();
  loadServices(true).then(() => { renderServiceCards(); if (currentSection === 'service') renderServiceCards(); });
  loadUpgradeRecords();
  // 修复「升级完成后依旧提示可升级」：清单快照必须随终态刷新，
  // 否则卡片上的升级提示（available 旧快照）在版本已相同后仍然残留。
  checkUpdates();
}

/* ── 全局任务横幅（后台化观察入口） ── */
function renderTaskBanner(t) {
  const b = el('up-task-banner');
  if (!state.update.taskActive) { b.classList.add('d-none'); renderServiceCards(); renderUpgradeSourceBanner(); return; }
  t = t || state.update.taskSnapshot;
  const phaseLabel = t && t.phase ? (((t.phases || []).find(p => p.key === t.phase) || {}).label || t.phase) : '准备中';
  const name = (t && t.serviceName) || '服务';
  b.innerHTML = '<i class="bi bi-arrow-repeat me-2"></i><b>升级进行中：' + escapeHtml(name) + '</b> · 当前阶段：' + phaseLabel +
    ' <span class="text-muted">（点击查看进度）</span>';
  b.classList.remove('d-none');
}
function reopenUpgradeModal() {
  if (state.update.taskSnapshot) { openUpgradeModal(); renderUpgradeModal(state.update.taskSnapshot); }
}
/* ── 升级 Modal 渲染（阶段清单 + 进度条 + 结果） ── */
function openUpgradeModal() {
  el('um-bg').classList.remove('d-none');
  el('um-close').classList.add('d-none');
  umModal.show();
}
function upgradeBgContinue() { umModal.hide(); } /* 后台继续：关 Modal 不断任务 */
function closeUpgradeModal() { umModal.hide(); }

async function startJustInstalled() {
  const name = state.update.taskSnapshot && state.update.taskSnapshot.serviceName;
  await loadServices(true);
  const row = state.services.find(s => s.name === name);
  if (!row) { showToast('warning', '还没找到刚装上的服务'); return; }
  closeUpgradeModal();
  switchSection('service');
  svcStart(row.id);
}

function renderUpgradeModal(t) {
  if (!t) return;
  setText('um-svc', t.serviceName || '服务');

  const phases = t.phases || upgradePhases(t);
  el('um-phases').innerHTML = phases.map((p, i) => {
    let cls = '', dot = '';
    if (i < t.phaseIndex) { cls = 'done'; dot = '<i class="bi bi-check-lg"></i>'; }
    else if (i === t.phaseIndex) {
      if (t.status === 'running') { cls = 'active'; dot = '<span class="spinner-border spinner-border-sm" style="width:11px;height:11px;border-width:2px"></span>'; }
      else if (t.status === 'failed') { cls = 'failed'; dot = '<i class="bi bi-x-lg"></i>'; }
      else { cls = 'done'; dot = '<i class="bi bi-check-lg"></i>'; }
    }
    if (t.status === 'success') { cls = 'done'; dot = '<i class="bi bi-check-lg"></i>'; }
    return '<li class="phase-item ' + cls + '"><span class="phase-dot">' + dot + '</span><span>' + p.label + '</span></li>';
  }).join('');

  /* 结果区 */
  const result = el('um-result');
  if (t.status === 'running') { result.classList.add('d-none'); result.innerHTML = ''; }
  else {
    result.classList.remove('d-none');
    let html = '';
    if (t.status === 'success') {
      if (t.deployMode === 'install') {
        html = '<div class="um-result-banner ok"><i class="bi bi-check-circle-fill me-2"></i>已安装、未运行' +
          (t.targetVersion ? '，版本 <b>' + escapeHtml(t.targetVersion) + '</b>' : '') +
          '</div><div class="small text-muted mt-2">首次安装不会自动启动。</div>' +
          '<button class="btn btn-primary btn-sm mt-2" type="button" onclick="startJustInstalled()"><i class="bi bi-play-fill me-1"></i>启动</button>';
      } else {
        html = '<div class="um-result-banner ok"><i class="bi bi-check-circle-fill me-2"></i>升级成功' +
          (t.targetVersion ? '，当前版本 <b>' + escapeHtml(t.targetVersion) + '</b>' : '') + '</div>';
      }
    } else if (t.status === 'failed') {
      html = '<div class="um-result-banner err"><i class="bi bi-x-octagon-fill me-2"></i>升级失败：' + escapeHtml(t.detail || '未知原因') + '</div>';
    }
    result.innerHTML = html;
  }
}

/* ── 升级历史 ── */
// fmtDurationMs 耗时的人读格式（台账 durationMs → "850ms / 3.2s / 1m05s"）。
function fmtDurationMs(ms) {
  if (ms == null || ms < 0) return '';
  if (ms < 1000) return ms + 'ms';
  const s = ms / 1000;
  if (s < 60) return (s < 10 ? s.toFixed(1) : Math.round(s)) + 's';
  return Math.floor(s / 60) + 'm' + String(Math.round(s % 60)).padStart(2, '0') + 's';
}

async function loadUpgradeRecords() {
  try {
    state.update.records = await apiGet('/upgrade/records') || [];
    state.update.recordsError = null;
  } catch (e) { state.update.recordsError = e.message; }
  renderRecords();
}
function renderRecords() {
  const tb = el('up-records-tbody');
  const st = el('up-records-state');
  if (state.update.recordsError) {
    tb.innerHTML = '';
    st.innerHTML = errorState('升级历史加载失败：' + state.update.recordsError, 'retryLoadUpdate()');
    return;
  }
  const rows = state.update.records;
  if (!rows.length) { tb.innerHTML = ''; st.innerHTML = emptyState('bi-journal-clock', '暂无升级记录'); return; }
  st.innerHTML = '';
  const locked = upgradeLocked();
  tb.innerHTML = rows.map(r => {
    // 行上同时有 message/at 和 source/mode/durationMs。
    const lvl = { info: ['badge-ok', '成功'], warn: ['badge-w', '警告'], error: ['badge-err', '失败'] }[r.level] || ['badge-muted', r.level || '—'];
    const svc = svcById(r.serviceId);
    const svcName = r.name || (svc ? svcTitle(svc) : ('#' + r.serviceId));
    const extra = [];
    if (r.source) extra.push(r.source === 'ota' ? 'OTA' : '本地包');
    if (r.mode === 'install') extra.push('首装');
    if (r.durationMs != null && r.durationMs >= 0) extra.push('耗时 ' + fmtDurationMs(r.durationMs));
    const extraHtml = extra.length ? ' <span class="text-muted" style="font-size:12px;">(' + extra.join(' · ') + ')</span>' : '';
    // 覆盖式升级无多版本目录，回退 = 重新上传旧版包（decisions.md B6/D1）。
    let action = '<button class="btn btn-outline-secondary btn-sm" onclick="promptLocalRollback(' + r.serviceId + ')" title="上传一份旧版本包装上，不会自动换回"><i class="bi bi-arrow-counterclockwise me-1"></i>旧版重装</button>';
    return '<tr>' +
      '<td class="text-nowrap">' + fmtDateTime(r.at) + '</td>' +
      '<td><span class="badge ' + lvl[0] + '">' + lvl[1] + '</span></td>' +
      '<td class="fw-semibold">' + escapeHtml(svcName) + '</td>' +
      '<td class="text-muted" style="max-width:420px;" title="' + escapeHtml(r.message || '') + '">' + escapeHtml(r.message || '') + extraHtml + '</td>' +
      '<td class="text-end text-nowrap">' + action + '</td>' +
      '</tr>';
  }).join('');
}

// promptLocalRollback 引导用户走本地包回退（不再有服务端一键回滚端点）。
/* promptLocalRollback 「旧版重装」：打开该服务的升级弹窗并停在「本地包」页签。
   平台不提供一键回滚，换回旧版本靠上传那一版的安装包。 */
function promptLocalRollback(serviceId) {
  if (!svcById(serviceId)) return;
  openUpgradeSource(serviceId);
  const tab = document.querySelector('#upgrade-source-modal [data-bs-target="#us-local"]');
  if (tab && window.bootstrap && bootstrap.Tab) bootstrap.Tab.getOrCreateInstance(tab).show();
}

/* ══════════════ 升级来源：OTA 或本地 .cairnpkg ══════════════ */
function openUpgradeSource(serviceId) {
  const row = svcById(serviceId);
  if (!row) return;
  if (upgradeLocked()) { showToast('warning', '已有升级任务进行中'); return; }
  state.update.usSvcId = serviceId;
  setText('us-svc', row.name);
  renderUsOta();
  renderUsLocal();
  usModal.show();
}
function closeUpgradeSource() { if (typeof usModal !== 'undefined' && usModal) usModal.hide(); }

/* ── OTA tab：远程最新版 ── */
function renderUsOta() {
  const body = el('us-ota-body');
  if (!body) return;
  const row = svcById(state.update.usSvcId);
  if (!row) { body.innerHTML = ''; return; }
  const ota = (state.settings && state.settings.ota) || {};
  const check = state.update.check;
  const item = (check && (check.services || []).find(s => s.name === row.name)) || null;
  let html = '<div class="info-banner mb-3"><i class="bi bi-broadcast me-2" style="color:var(--primary)"></i>OTA 源 <b>' + escapeHtml(ota.serverUrl || '未配置') + '</b>' +
    ' · 当前版本 <code>' + escapeHtml(row.version || '—') + '</code>' + (item && item.latest ? ' · 最新版 <code>' + escapeHtml(item.latest) + '</code>' : '') + '</div>';
  if (item && item.hasUpdate) {
    html += '<div class="d-flex align-items-center flex-wrap p-3" style="gap:12px;border:1px solid var(--primary-border);border-radius:10px;">' +
      '<div><div class="fw-semibold">' + escapeHtml(item.latest) + '</div>' +
      '<div class="small text-muted">' + fmtBytes(item.sizeBytes || 0) + (item.notes ? ' · ' + escapeHtml(item.notes) : '') + '</div></div>' +
      '<span class="badge badge-r ms-auto">可升级</span>' +
      '<button class="btn btn-primary" onclick="confirmUpgradeSvc(' + row.id + ')"><i class="bi bi-cloud-arrow-down me-1"></i>升级到 ' + escapeHtml(item.latest) + '</button></div>';
  } else if (item && item.latest) {
    html += '<div class="text-muted" style="padding:6px 2px;"><i class="bi bi-check-circle me-1"></i>已是最新版本 ' + escapeHtml(item.latest) + '。</div>';
  } else {
    html += '<div class="text-muted" style="padding:6px 2px;"><i class="bi bi-info-circle me-1"></i>暂无该服务的远程版本信息。' +
      (ota.serverUrl ? '点击「检查更新」从清单刷新。' : '请先在「设置」中配置远程升级服务器。') + '</div>' +
      '<button class="btn btn-outline-primary btn-sm mt-1" onclick="checkUpdates()"' + (ota.serverUrl ? '' : ' disabled') + '><i class="bi bi-arrow-repeat me-1"></i>检查更新</button>';
  }
  body.innerHTML = html;
}
/* ── LOCAL tab：上传 .cairnpkg（安装或升级，自动判别） ── */
function renderUsLocal() {
  const body = el('us-local-body');
  if (!body) return;
  const row = svcById(state.update.usSvcId);
  if (!row) { body.innerHTML = ''; return; }
  body.innerHTML =
    '<div class="mb-3"><label class="form-label fw-semibold" for="us-local-file">升级包（.cairnpkg）<span class="text-danger">*</span></label>' +
    '<input type="file" class="form-control" id="us-local-file" accept=".cairnpkg">' +
    '<div class="form-text">按包内清单安装。要换回旧版，上传那一版的包。失败时这一次部署会收回，不会自动换回更早的版本。</div></div>' +
    '<div class="info-banner mb-0"><i class="bi bi-info-circle me-2" style="color:var(--primary)"></i>覆盖式部署：停服 → 换文件 → 启服。数据目录 data/' + escapeHtml(row.name) + '/ 不受影响；被覆盖的用户配置保留 .bak 一份。</div>' +
    '<button class="btn btn-primary mt-3" onclick="startLocalUpgrade()"><i class="bi bi-box-arrow-in-up me-1"></i>上传并部署</button>';
}
function startLocalUpgrade() {
  if (upgradeLocked()) { showToast('warning', '已有升级任务进行中'); return; }
  const row = svcById(state.update.usSvcId);
  if (!row) return;
  const input = el('us-local-file');
  const file = input && input.files && input.files[0];
  if (!file) { showToast('warning', '请选择 .cairnpkg 包文件'); return; }
  const fd = new FormData();
  fd.append('file', file);
  btnBusy(input, '上传中…');
  fetch('/api/upgrade/local', { method: 'POST', body: fd })
    .then(async r => {
      const j = await r.json().catch(() => ({}));
      if (!r.ok || j.code) throw new Error(j.msg || ('HTTP ' + r.status));
      return j.data;
    })
    .then(d => {
      closeUpgradeSource();
      beginUpgradeTask(d.taskId);
      showToast('info', '已受理（' + (d.mode === 'upgrade' ? '升级' : '安装') + '），任务执行中');
    })
    .catch(e => showToast('danger', '上传失败：' + e.message))
    .finally(() => btnIdle(input));
}