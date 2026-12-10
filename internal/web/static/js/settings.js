/* ══════════════════════════════════════════════
   ⑥ settings 系统设置：表单回填、逐字段校验、
   保存（热应用 / 需重启提示）
   ══════════════════════════════════════════════ */

let settingsClockTimer = null;

/* 字段映射（路径 ↔ DOM ID，camelCase 全链路一致） */
const SET_NUM = [
  ['ota.timeoutSec', 'set-ota-timeout'],
  ['web.port', 'set-web-port'],
  ['logQuota.platformMaxMB', 'set-log-maxmb'], ['logQuota.platformMaxBackups', 'set-log-backups'], ['logQuota.retentionDays', 'set-log-days'], ['logQuota.bufferLines', 'set-log-buffer'], ['logQuota.servicesTotalMB', 'set-log-svctotal'],
  ['collect.intervalSec', 'set-collect-interval'],
];
const SET_TEXT = [
  ['ota.serverUrl', 'set-ota-server'],
  ['ota.username', 'set-ota-user'],
  ['ota.contentKeyId', 'set-ota-keyid'],
];
const SET_SELECT = [['logQuota.level', 'set-log-level']];
const SET_BOOL = [];
/* 密文字段：已保存时显示星号掩码（真实值不进 DOM），点击后转为密码输入；
   保存逻辑单独处理（见 collectSettings） */
const SET_SECRET = [
  ['ota.password', 'set-ota-password'],
  ['ota.contentPublicKey', 'set-ota-pubkey'],
];
const SECRET_MASK = '************';

/* fillSecret 按是否已保存设置掩码或空输入框。 */
function fillSecret(id, hasStored, emptyPlaceholder) {
  const e = el(id);
  if (!e) return;
  e.dataset.clear = '';
  if (hasStored) {
    e.type = 'text'; e.value = SECRET_MASK; e.dataset.masked = '1'; e.placeholder = '';
  } else {
    e.type = 'password'; e.value = ''; e.dataset.masked = ''; e.placeholder = emptyPlaceholder || '';
  }
  syncSecretClearBtn(id, hasStored);
}

/* 已保存的口令/公钥才能清除。留空仍表示不修改。 */
function syncSecretClearBtn(id, hasStored) {
  const btn = el(id + '-clear');
  if (!btn) return;
  btn.textContent = '清除';
  btn.classList.toggle('d-none', !hasStored);
}
function pairedField(id) {
  if (id === 'set-ota-password') return el('set-ota-user');
  if (id === 'set-ota-pubkey') return el('set-ota-keyid');
  return null;
}
function restorePaired(id) {
  const field = pairedField(id);
  if (field && field.value === '' && field.dataset.prev != null) field.value = field.dataset.prev;
}
/* markSecretClear 标记保存时清除；再点一次撤销。输入新值则改为替换，不再清除。 */
function markSecretClear(id) {
  const e = el(id);
  if (!e) return;
  if (e.dataset.clear === '1') { undoSecretClear(id); return; }
  const paired = pairedField(id);
  if (paired) paired.dataset.prev = paired.value;
  e.dataset.clear = '1';
  e.dataset.masked = '';
  e.type = 'password';
  e.value = '';
  e.placeholder = '保存后清除';
  if (paired) paired.value = '';
  const btn = el(id + '-clear');
  if (btn) btn.textContent = '撤销';
}
function undoSecretClear(id) {
  const stored = id === 'set-ota-password' ? hasStoredSecret('ota.password') : hasStoredSecret('ota.contentPublicKey');
  const ph = id === 'set-ota-pubkey' ? 'MCowBQYDK2VwAyEA…' : '';
  fillSecret(id, stored, ph);
  restorePaired(id);
}

/* bindSecret 点击掩码框 → 清空并转密码输入；空着离开 → 恢复掩码。
   已点「清除」时不要把掩码填回去。 */
function bindSecret(id, storedOf) {
  const e = el(id);
  if (!e) return;
  e.addEventListener('focus', () => {
    if (e.dataset.clear === '1') return;
    if (e.dataset.masked === '1') { e.dataset.masked = ''; e.type = 'password'; e.value = ''; }
  });
  e.addEventListener('input', () => {
    if (e.dataset.clear === '1' && e.value !== '') {
      e.dataset.clear = '';
      e.placeholder = '';
      const btn = el(id + '-clear');
      if (btn) btn.textContent = '清除';
      restorePaired(id);
    }
  });
  e.addEventListener('blur', () => {
    if (e.dataset.clear === '1') return;
    if (e.value === '' && e.dataset.masked !== '1' && storedOf()) {
      e.type = 'text'; e.value = SECRET_MASK; e.dataset.masked = '1';
    }
  });
}
function secretTyped(id) {
  const e = el(id);
  return (e && e.dataset.masked === '1') ? '' : val(id);
}
/* hasStoredSecret 读取视图只返回是否已设置（hasPassword / hasPublicKey），不返回原值。 */
function hasStoredSecret(field) {
  const ota = (state.settings && state.settings.ota) || {};
  return field === 'ota.password' ? !!ota.hasPassword : !!ota.hasPublicKey;
}

function getPath(obj, path) { return path.split('.').reduce((o, k) => (o == null ? undefined : o[k]), obj); }
function setPath(obj, path, v) {
  const keys = path.split('.');
  let o = obj;
  for (let i = 0; i < keys.length - 1; i++) { if (!o[keys[i]]) o[keys[i]] = {}; o = o[keys[i]]; }
  o[keys[keys.length - 1]] = v;
}
const SET_FIELD_LABEL = {
  'ota.serverUrl': '远程升级服务器', 'ota.timeoutSec': 'OTA 超时', 'ota.username': 'Hub 用户名', 'ota.contentKeyId': '内容钥匙编号', 'ota.contentPublicKey': '内容公钥', 'web.port': 'Web 监听端口',
  'logQuota.platformMaxMB': '日志单文件上限', 'collect.intervalSec': '指标采集周期',
};

function settingsEnter() {
  startSettingsClock();
  loadSettingsPage();
}
function settingsLeave() {
  if (settingsClockTimer) { clearInterval(settingsClockTimer); settingsClockTimer = null; }
}
function startSettingsClock() {
  if (settingsClockTimer) return;
  const tick = () => setText('set-about-time', fmtDateTime(Date.now()));
  tick();
  settingsClockTimer = setInterval(tick, 1000);
}

async function loadSettingsPage() {
  setHtml('set-state', loadingState('加载设置中…'));
  el('set-cards').classList.add('d-none');
  el('set-save').disabled = true;
  state.settingsLoading = true;
  try {
    state.settings = await apiGet('/settings');
    state.settingsError = null;
    setHtml('set-state', '');
    el('set-cards').classList.remove('d-none');
    el('set-save').disabled = false;
    fillSettingsForm(state.settings);
    fillAboutCard();
    dashboardRestart(); /* 采集周期可能变化，重建大盘轮询 */
  } catch (e) {
    state.settingsError = e.message;
    setHtml('set-state', errorState('无法读取平台设置：' + e.message, 'retryLoadSettings()'));
    el('set-save').disabled = true;
  }
  state.settingsLoading = false;
}
function retryLoadSettings() { loadSettingsPage(); }

function fillSettingsForm(st) {
  SET_NUM.forEach(([path, id]) => setVal(id, getPath(st, path) ?? ''));
  SET_TEXT.forEach(([path, id]) => setVal(id, getPath(st, path) ?? ''));
  SET_SELECT.forEach(([path, id]) => setVal(id, getPath(st, path) ?? ''));
  SET_BOOL.forEach(([path, id]) => setChecked(id, !!getPath(st, path)));
  fillSecret('set-ota-password', !!(st.ota && st.ota.hasPassword), '');
  fillSecret('set-ota-pubkey', !!(st.ota && st.ota.hasPublicKey), 'MCowBQYDK2VwAyEA…');
  clearSetInvalid();
}

function fillAboutCard() {
  const v = state.version || {};
  setText('set-about-version', v.version || '—');
  setText('set-about-build', v.buildTime || '—');
  setText('set-about-os', v.os || '—');
}
function collectSettings() {
  const out = {};
  SET_NUM.forEach(([path, id]) => setPath(out, path, toNum(val(id), 0)));
  SET_TEXT.forEach(([path, id]) => setPath(out, path, val(id)));
  SET_SELECT.forEach(([path, id]) => setPath(out, path, val(id)));
  SET_BOOL.forEach(([path, id]) => setPath(out, path, checked(id)));
  const typedPass = secretTyped('set-ota-password');
  /* 口令框未动：不提交口令，服务端保留原值（读取视图不下发原值）。 */
  out.ota.password = typedPass;
  const typedPub = secretTyped('set-ota-pubkey');
  /* 公钥框未动：不提交公钥，服务端保留原值。 */
  setPath(out, 'ota.contentPublicKey', typedPub);
  const passEl = el('set-ota-password');
  const keyEl = el('set-ota-pubkey');
  out.clearPassword = !!(passEl && passEl.dataset.clear === '1');
  out.clearPublicKey = !!(keyEl && keyEl.dataset.clear === '1');
  if (out.clearPassword) out.ota.username = '';
  if (out.clearPublicKey) out.ota.contentKeyId = '';
  return out;
}
function validateSettings(s) {
  const issues = [];
  const add = (field, message) => issues.push({ field, message });
  const idOf = path => {
    const all = SET_NUM.concat(SET_TEXT, SET_SELECT, SET_BOOL, SET_SECRET);
    const hit = all.find(([p]) => p === path);
    return hit ? hit[1] : null;
  };
  // OTA 服务器：空 = 未启用远程升级（出厂默认）；非空必须是 http(s):// 基址。
  const otaUrl = String(s.ota.serverUrl || '').trim();
  if (otaUrl !== '' && !/^https?:\/\/[A-Za-z0-9.:-]+(:[0-9]{1,5})?([\/A-Za-z0-9._\/-]*)?$/.test(otaUrl)) {
    add(idOf('ota.serverUrl'), '必须是 http:// 或 https:// 开头的基址（不含 /cairn 路径与尾斜杠）');
  }
  const otaUser = String(s.ota.username || '').trim();
  /* 口令/公钥未改动时不会出现在提交内容里，成对校验按「是否已保存」判断。
     点了清除则按空值校验：口令清除必须同时没有用户名，公钥清除必须同时没有钥匙编号。 */
  const clearingPass = el('set-ota-password') && el('set-ota-password').dataset.clear === '1';
  const clearingKey = el('set-ota-pubkey') && el('set-ota-pubkey').dataset.clear === '1';
  const otaPass = clearingPass ? '' : (String(s.ota.password || '') || (hasStoredSecret('ota.password') ? SECRET_MASK : ''));
  if ((otaUser !== '') !== (otaPass !== '')) add(idOf('ota.username'), '用户名和口令需要一起填写');
  const keyId = String(s.ota.contentKeyId || '').trim();
  const pubKey = clearingKey ? '' : (String(s.ota.contentPublicKey || '') || (hasStoredSecret('ota.contentPublicKey') ? SECRET_MASK : ''));
  if ((keyId !== '') !== (pubKey !== '')) add(idOf('ota.contentKeyId'), '钥匙编号和内容公钥需要一起填写');
  if (!(s.ota.timeoutSec >= 5 && s.ota.timeoutSec <= 120)) add(idOf('ota.timeoutSec'), 'OTA 超时需在 5–120 秒');
  const port = (p, label) => { if (!(s[p.split('.')[0]] && s[p.split('.')[0]][p.split('.')[1]] >= 1 && s[p.split('.')[0]][p.split('.')[1]] <= 65535)) add(idOf(p), label + '需在 1–65535 之间'); };
  port('web.port', 'Web 监听端口');
  if (!(s.logQuota.platformMaxMB >= 1 && s.logQuota.platformMaxMB <= 512)) add(idOf('logQuota.platformMaxMB'), '单文件上限需在 1–512 MB');
  if (!(s.logQuota.platformMaxBackups >= 1 && s.logQuota.platformMaxBackups <= 20)) add(idOf('logQuota.platformMaxBackups'), '保留份数需在 1–20');
  if (!(s.logQuota.retentionDays >= 1 && s.logQuota.retentionDays <= 365)) add(idOf('logQuota.retentionDays'), '保留天数需在 1–365 天');
  if (!(s.logQuota.bufferLines >= 500 && s.logQuota.bufferLines <= 5000)) add(idOf('logQuota.bufferLines'), '前端缓冲需在 500–5000 行');
  if (!(s.logQuota.servicesTotalMB >= 16 && s.logQuota.servicesTotalMB <= 16384)) add(idOf('logQuota.servicesTotalMB'), '服务日志总配额需在 16–16384 MB');
  if (!(s.collect.intervalSec >= 5 && s.collect.intervalSec <= 3600)) add(idOf('collect.intervalSec'), '采集周期需在 5–3600 秒');
  return issues;
}
function clearSetInvalid() {
  document.querySelectorAll('#set-cards .is-invalid').forEach(e => e.classList.remove('is-invalid'));
}
function markSetIssues(issues) {
  issues.forEach(it => {
    if (!it.field) return;
    const input = el(it.field);
    if (!input) return;
    input.classList.add('is-invalid');
    const fb = input.parentElement.querySelector('.invalid-feedback');
    if (fb && it.message) fb.textContent = it.message;
  });
}

/* describeSetIssues 把问题列表拼成「字段名：原因；…」，逐条告诉用户是哪里不对。 */
function describeSetIssues(issues) {
  return issues.map(it => (SET_FIELD_LABEL[it.field] || it.field) + '：' + it.message).join('；');
}
async function saveSettings() {
  clearSetInvalid();
  const s = collectSettings();
  const issues = validateSettings(s);
  if (issues.length) {
    markSetIssues(issues);
    showToast('danger', describeSetIssues(issues), { duration: 6000 });
    return;
  }
  const btn = el('set-save');
  /* 替换或清除已保存的内容公钥须输入当前口令确认（服务端校验）。
     没有设置过口令时不弹窗：公钥可以单独导入，此时没有口令可用于确认。 */
  const clearingKey = el('set-ota-pubkey') && el('set-ota-pubkey').dataset.clear === '1';
  if ((s.ota.contentPublicKey || clearingKey) && hasStoredSecret('ota.contentPublicKey') && hasStoredSecret('ota.password')) {
    const title = clearingKey ? '清除内容公钥' : '修改内容公钥';
    const hint = clearingKey
      ? '清除内容公钥和钥匙编号。请输入当前 Hub 口令确认：'
      : '替换已保存的内容公钥。请输入当前 Hub 口令确认：';
    const confirmPass = await promptSecret(title, hint);
    if (confirmPass === null) return;
    s.currentPassword = confirmPass;
  }
  btnBusy(btn, '保存中…');
  try {
    const res = await apiPut('/settings', s);
    /* 重新读取：读取视图只返回「是否已设置」，本地不再持有原值。 */
    state.settings = await apiGet('/settings');
    fillSecret('set-ota-password', !!state.settings.ota.hasPassword, '');
    fillSecret('set-ota-pubkey', !!state.settings.ota.hasPublicKey, 'MCowBQYDK2VwAyEA…');
    showSetRestartBanner(res || {});
    dashboardRestart();
  } catch (e) {
    if (e.issues && e.issues.length) {
      const mapped = e.issues.map(it => ({
        field: (SET_NUM.concat(SET_TEXT, SET_SELECT, SET_BOOL, SET_SECRET).find(([p]) => p === it.field) || [null, null])[1],
        message: it.message,
      })).filter(it => it.field);
      markSetIssues(mapped);
      showToast('danger', '保存失败：' + describeSetIssues(mapped), { duration: 6000 });
    } else showToast('danger', '保存失败：' + e.message);
  }
  btnIdle(btn);
}
function showSetRestartBanner(res) {
  const banner = el('set-restart-banner');
  const bar = el('set-restart-bar');
  const need = res.needRestart || [];
  el('set-web-restart-badge').classList.toggle('d-none', !need.some(n => n.field === 'web.port'));
  if (!need.length) {
    banner.classList.add('d-none');
    if (bar) bar.classList.add('d-none');
    showToast('success', '设置已保存并生效');
    return;
  }
  const labels = need.map(n => '<b>' + escapeHtml(n.label || SET_FIELD_LABEL[n.field] || n.field) + '</b>').join('、');
  banner.innerHTML = '<i class="bi bi-info-circle-fill me-2" style="color:var(--primary)"></i>以下字段已保存，重启平台后生效：' + labels;
  banner.classList.remove('d-none');
  if (bar) bar.classList.remove('d-none');
  showToast('warning', '设置已保存：其余字段已热应用，重启平台后生效：' + need.map(n => n.label || n.field).join('、'));
}

bindSecret('set-ota-password', () => hasStoredSecret('ota.password'));
bindSecret('set-ota-pubkey', () => hasStoredSecret('ota.contentPublicKey'));