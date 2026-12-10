/* 产品套件发布：管理页「发布套件」展开这张卡片。 */
function toggleSuiteCard() {
  const card = el('suite-card');
  if (!card) return;
  card.classList.toggle('d-none');
  if (!card.classList.contains('d-none')) loadSuiteServices();
}
async function loadSuiteServices() {
  const box = el('sp-services');
  if (!box) return;
  try {
    if (!state.services.length) {
      await loadServices(true);
    }
    const rows = state.services.filter(s => s.version && s.version !== 'current');
    if (!rows.length) {
      box.innerHTML = '<div class="text-muted small">没有可引用的已装服务（需包安装、有版本记录）</div>';
      return;
    }
    box.innerHTML = rows.map(s =>
      '<div class="form-check">' +
        '<input class="form-check-input sp-svc-check" type="checkbox" value="' + escapeHtml(s.name) + '" id="sp-svc-' + s.id + '">' +
        '<label class="form-check-label small" for="sp-svc-' + s.id + '">' +
          escapeHtml(svcTitle(s)) + ' <code>' + escapeHtml(s.version || '') + '</code>' +
        '</label>' +
      '</div>'
    ).join('');
  } catch (e) {
    box.innerHTML = '<div class="text-muted small">服务列表加载失败：' + escapeHtml(e.message) + '</div>';
  }
}

/* ── 发布 ── */
async function suitePublish() {
  const btn = el('sp-publish');
  try {
    const name = val('sp-name');
    const version = val('sp-version');
    const checked = Array.from(document.querySelectorAll('.sp-svc-check:checked')).map(c => c.value);

    // 前端校验：名称和版本的格式与后端、安装包同一条规则。
    if (!name || !version) { showToast('warning', '套件名与版本为必填'); return; }
    if (!/^[a-z0-9][a-z0-9._-]{0,63}$/.test(name)) { showToast('warning', '套件名仅限小写字母、数字和 ._ -，且以字母或数字开头'); return; }
    if (!isSemVer(version)) { showToast('warning', '版本号须为「主版本.次版本.修订号」形式，如 1.0.0'); return; }
    // 同一个服务只算一次。
    const unique = Array.from(new Set(checked));
    if (unique.length < 2) { showToast('warning', '至少勾选 2 个不同的服务'); return; }

    btnBusy(btn, '发布中…');
    setText('sp-status', '正在合成并上传…');
    setHtml('sp-result', '');
    const r = await apiPost('/publish/suite', {
      name, version,
      displayName: val('sp-display') || name,
      description: val('sp-desc'),
      services: unique,
    });
    showToast('success', '套件已发布：' + name + ' ' + version + '（引用 ' + checked.length + ' 个服务）');
    setText('sp-status', '已发布');
    setHtml('sp-result', '<div class="um-result-banner ok mt-2"><i class="bi bi-check-circle-fill me-2"></i>' +
      '套件 <b>' + escapeHtml(name) + ' ' + escapeHtml(version) + '</b> 已上传至服务端；市场页「产品套件」可见。</div>');
    // 下次进入市场时重新拉取，新发布的套件才会出现在产品列表里。
    state.market.stale = true;
  } catch (e) {
    setText('sp-status', '发布失败');
    showToast('danger', '套件发布失败：' + e.message);
    setHtml('sp-result', '<div class="um-result-banner err mt-2"><i class="bi bi-x-octagon-fill me-2"></i>' + escapeHtml(e.message) + '</div>');
  } finally {
    btnIdle(btn);
  }
}
