import { exec } from './kernelsu.js';

const SCRIPT = '/data/adb/modules/apksort/apksort.sh';
const POLL_MS = 10000;

const $ = (id) => document.getElementById(id);
const clone = (o) => JSON.parse(JSON.stringify(o));
// 配置对象按键排序后比较，避免以后新增字段时因前后端字段顺序不同而永久显示“未保存”。
const canonical = (v) => {
  if (Array.isArray(v)) return v.map(canonical);
  if (v && typeof v === 'object') return Object.fromEntries(Object.keys(v).sort().map((k) => [k, canonical(v[k])]));
  return v;
};
const esc = (s) => String(s ?? '').replace(/[&<>"']/g, (c) => ({ '&': '&amp;', '<': '&lt;', '>': '&gt;', '"': '&quot;', "'": '&#39;' }[c]));

const F = {
  autoSort: $('auto-sort'),
  source: $('source'),
  apkEnabled: $('apk-enabled'),
  apkDest: $('apk-dest'),
  apkTemplate: $('apk-template'),
  moduleEnabled: $('module-enabled'),
  moduleDest: $('module-dest'),
  moduleTemplate: $('module-template'),
  interval: $('interval'),
  settlePreset: $('settle-preset'),
  settleCustom: $('settle-custom'),
  conflict: $('conflict'),
  dedupe: $('dedupe'),
  excludes: $('excludes'),
  notify: $('notify'),
  recursive: $('recursive'),
  cleanupEmpty: $('cleanup-empty'),
  minSize: $('min-size'),
  maxSize: $('max-size'),
};

const CAT_DEFS = [
  ['image', '图片'],
  ['video', '视频'],
  ['audio', '音频'],
  ['doc', '文档'],
  ['archive', '压缩包'],
  ['other', '其他'],
];
const CATS = {};
for (const [id] of CAT_DEFS) {
  CATS[id] = {
    enabled: $(`cat-${id}-enabled`),
    dest: $(`cat-${id}-dest`),
    template: $(`cat-${id}-template`),
    dateFolders: $(`cat-${id}-datefolders`),
  };
}

const state = {
  snapshot: null,
  draft: null,
  dirty: false,
  busy: false,
  preview: null,
  previewAt: 0,
  connected: false,
};

const VIEW_IDS = ['home', 'settings', 'history', 'about'];
let currentView = 'home';
const resultFilters = { last: 'all', preview: 'all' };
const historyFilters = {};

// 主题只存在本机 WebUI；system 会跟随系统深浅色变化。
function themePreference() {
  try { return localStorage.getItem('apksort-theme') || 'system'; } catch { return 'system'; }
}
function applyTheme() {
  const pref = themePreference();
  const dark = window.matchMedia && window.matchMedia('(prefers-color-scheme: dark)').matches;
  document.documentElement.dataset.theme = pref === 'system' ? (dark ? 'dark' : 'light') : pref;
  if ($('theme-select')) $('theme-select').value = pref;
}
applyTheme();
if (window.matchMedia) {
  const media = window.matchMedia('(prefers-color-scheme: dark)');
  const onSystemTheme = () => { if (themePreference() === 'system') applyTheme(); };
  if (media.addEventListener) media.addEventListener('change', onSystemTheme);
  else if (media.addListener) media.addListener(onSystemTheme); // 旧 WebView
}
$('theme-select').addEventListener('change', () => {
  try { localStorage.setItem('apksort-theme', $('theme-select').value); } catch { /* 仅本次页面生效 */ }
  applyTheme();
});

function setView(id) {
  if (!VIEW_IDS.includes(id)) return;
  currentView = id;
  for (const v of VIEW_IDS) {
    document.getElementById(`view-${v}`).classList.toggle('active', v === id);
  }
  document.querySelectorAll('#main-nav .nav-item').forEach((btn) => {
    const on = btn.dataset.view === id;
    btn.classList.toggle('active', on);
    if (on) btn.setAttribute('aria-current', 'page');
    else btn.removeAttribute('aria-current');
  });
  if (id === 'about') loadLog();
  if (id === 'history' && state.snapshot) renderHistory();
  const main = document.getElementById('main');
  if (main && window.scrollY > 0) window.scrollTo(0, 0);
}

document.getElementById('main-nav').addEventListener('click', (e) => {
  const btn = e.target.closest('.nav-item');
  if (btn) setView(btn.dataset.view);
});

let noticeTimer = 0;
function notice(text, type = 'info') {
  const el = $('notice');
  clearTimeout(noticeTimer);
  el.textContent = text;
  el.className = `notice${type === 'error' ? ' error' : type === 'success' ? ' success' : ''}`;
  el.hidden = false;
  if (type !== 'error') {
    noticeTimer = setTimeout(() => { el.hidden = true; }, 7000);
  }
}

function b64(obj) {
  const bytes = new TextEncoder().encode(JSON.stringify(obj));
  let bin = '';
  for (const b of bytes) bin += String.fromCharCode(b);
  return btoa(bin);
}

function execWithTimeout(command, ms = 25000) {
  return new Promise((resolve, reject) => {
    const timer = setTimeout(() => reject(new Error('设备响应超时，请点「刷新」重试。')), ms);
    exec(command).then(
      (r) => { clearTimeout(timer); resolve(r); },
      (e) => { clearTimeout(timer); reject(e); }
    );
  });
}

async function api(command, extra = {}) {
  const payload = b64({ command, ...extra });
  const { errno, stdout, stderr } = await execWithTimeout(`sh ${SCRIPT} request '${payload}'`);
  let resp = null;
  try { resp = JSON.parse((stdout || '').trim()); } catch { /* handled below */ }
  if (!resp || typeof resp.ok !== 'boolean') {
    const detail = (stderr || '').trim() || (stdout || '').trim();
    throw new Error(detail ? `设备返回异常（退出码 ${errno}）：${detail.slice(0, 200)}` : `设备没有返回数据（退出码 ${errno}）`);
  }
  if (!resp.ok) throw new Error(resp.error || '操作失败');
  return resp.data;
}

function fmtTime(sec) {
  if (!sec) return '—';
  const d = new Date(sec * 1000);
  const p = (n) => String(n).padStart(2, '0');
  return `${p(d.getMonth() + 1)}-${p(d.getDate())} ${p(d.getHours())}:${p(d.getMinutes())}`;
}

const STATUS_META = {
  moved: ['已整理', 'good'],
  dedupe: ['已去重', 'good'],
  plan: ['计划', 'good'],
  error: ['失败', 'bad'],
  undone: ['已恢复', 'warn'],
  skip: ['跳过', ''],
  skipped: ['已跳过', 'warn'],
};

const TAGS = {
  apk: ['APK', 'apk'],
  module: ['模块', 'module'],
  image: ['图片', 'misc'],
  video: ['视频', 'misc'],
  audio: ['音频', 'misc'],
  doc: ['文档', 'misc'],
  archive: ['压缩包', 'misc'],
  other: ['其他', 'misc'],
  system: ['状态', 'system'],
};

function itemHTML(it) {
  const [tagText, tagCls] = TAGS[it.type] || [it.type || '文件', 'misc'];
  const tag = `<span class="tag ${tagCls}">${esc(tagText)}</span>`;
  const [label, cls] = STATUS_META[it.status] || [it.status || '—', ''];
  const to = it.newName ? `<span class="arrow">→</span><span class="to">${esc(it.newName)}</span>` : '';
  const dest = it.dest
    ? `<div class="item-path">${esc(it.dest)}</div>`
    : (it.destDir ? `<div class="item-path">目标文件夹：${esc(it.destDir)}</div>` : '');
  const reason = it.reason
    ? `<div class="item-reason${it.status === 'error' ? ' err' : ''}">${esc(it.reason)}</div>`
    : '';
  return `<div class="item">
    <div class="item-main">
      <div class="item-title">${tag}<span class="from">${esc(it.fileName)}</span>${to}</div>
      ${dest}${reason}
    </div>
    <span class="pill ${cls}">${esc(label)}</span>
  </div>`;
}

function chipsHTML(sum, preview, opts = {}) {
  const s = sum || {};
  const active = opts.active || 'all';
  const scopeAttr = opts.runId
    ? ` data-run-filter="${esc(opts.runId)}"`
    : (opts.scope ? ` data-result="${esc(opts.scope)}"` : '');
  const chip = (filter, label, count, cls = '') => `<button type="button" class="chip filter-chip ${cls}${active === filter ? ' active' : ''}"${scopeAttr} data-filter="${filter}" aria-pressed="${active === filter}">${label} <strong>${count || 0}</strong></button>`;
  const chips = [chip('all', '全部', opts.total || 0), chip('moved', preview ? '将整理' : '已整理', s.moved, 'good')];
  if (s.overwritten) chips.push(chip('overwritten', preview ? '将覆盖' : '已覆盖', s.overwritten, 'warn'));
  if (s.skipped) chips.push(chip('skipped', preview ? '将跳过' : '已跳过', s.skipped, 'warn'));
  chips.push(chip('dedupe', preview ? '将去重' : '已去重', s.deduped, 'good'));
  chips.push(chip('failed', '失败', s.failed, 'bad'));
  return chips.join('\n    ');
}

function matchesFilter(it, filter, preview) {
  if (filter === 'all') return true;
  if (filter === 'failed') return it.status === 'error';
  if (filter === 'overwritten') return !!it.replaced && (it.status === 'moved' || it.status === 'plan');
  if (preview) {
    if (it.status !== 'plan') return false;
    const reason = it.reason || '';
    if (filter === 'dedupe') return reason.includes('将去重');
    if (filter === 'skipped') return reason.includes('将跳过');
    if (filter === 'moved') return !reason.includes('将去重') && !reason.includes('将跳过');
    return false;
  }
  if (filter === 'moved') return it.status === 'moved';
  if (filter === 'dedupe') return it.status === 'dedupe';
  if (filter === 'skipped') return it.status === 'skipped';
  return true;
}

function filteredItemsHTML(items, filter, preview) {
  const matched = items.filter((it) => matchesFilter(it, filter, preview));
  if (matched.length) return matched.map(itemHTML).join('');
  const label = { moved: preview ? '将整理' : '已整理', dedupe: preview ? '将去重' : '已去重', failed: '失败', skipped: preview ? '将跳过' : '已跳过', overwritten: preview ? '将覆盖' : '已覆盖' }[filter] || '该状态';
  return `<div class="empty">没有「${label}」的文件，点「全部」查看其他结果。</div>`;
}

const TRIGGER_TEXT = { manual: '手动整理', auto: '自动整理' };

function renderStatus() {
  const snap = state.snapshot;
  if (!snap) {
    $('service-badge').textContent = '未连接';
    $('service-badge').className = 'badge muted';
    $('status-line').textContent = '正在读取状态…';
    return;
  }
  $('version-label').textContent = `v${snap.version}`;
  const badge = $('service-badge');
  if (snap.serviceRunning) {
    badge.textContent = '服务运行中';
    badge.className = 'badge ok';
  } else {
    badge.textContent = '服务未运行';
    badge.className = 'badge off';
  }
  const last = snap.last;
  let line = '';
  if (last) {
    line = `上次检查：${fmtTime(last.time)} · ${TRIGGER_TEXT[last.trigger] || last.trigger}`;
    if (last.error) line += ` · ${last.error}`;
    else {
      line += ` · 整理 ${last.summary?.moved || 0}`;
      if (last.summary?.overwritten) line += `（其中覆盖 ${last.summary.overwritten}）`;
      line += `，去重 ${last.summary?.deduped || 0}`;
      if (last.summary?.skipped) line += `，跳过 ${last.summary.skipped}`;
      if (last.summary?.failed) line += `，失败 ${last.summary.failed}`;
    }
  } else {
    line = '还没有扫描记录。';
  }
  if (!snap.serviceRunning) {
    line += '（服务未运行：可点下方「启动服务」，或确认模块已启用后重启手机）';
  }
  if (snap.historyError) line += ` · ${snap.historyError}`;
  if (snap.holdsError) line += ` · ${snap.holdsError}`;
  $('status-line').textContent = line;
}

function renderLast() {
  const box = $('last-result');
  const last = state.snapshot?.last;
  if (!last) { box.hidden = true; return; }
  box.hidden = false;
  const items = Array.isArray(last.items) ? last.items : [];
  const err = last.error
    ? `<div class="item-reason err">${esc(last.error)}</div>`
    : '';
  let body = '';
  if (items.length) {
    body = `<div class="item-list">${filteredItemsHTML(items, resultFilters.last, false)}</div>`;
  } else if (!last.error) {
    body = '<div class="empty">这次检查没有需要整理的文件。</div>';
  }
  box.innerHTML = `<div class="result-head">
      <h3>上次检查结果</h3>
      <span class="small muted">${fmtTime(last.time)} · ${TRIGGER_TEXT[last.trigger] || esc(last.trigger)}</span>
    </div>
    <div class="chips">${chipsHTML(last.summary, false, { scope: 'last', active: resultFilters.last, total: items.length })}</div>
    ${err}${body}`;
}

function renderPreview() {
  const box = $('preview-box');
  if (!state.preview) { box.hidden = true; return; }
  box.hidden = false;
  const { items = [], summary = {} } = state.preview;
  $('preview-note').textContent = `按已保存的设置 · ${fmtTime(state.previewAt)} · 不改动文件`;
  $('preview-summary').innerHTML = chipsHTML(summary, true, { scope: 'preview', active: resultFilters.preview, total: items.length });
  $('preview-list').innerHTML = items.length
    ? filteredItemsHTML(items, resultFilters.preview, true)
    : '<div class="empty">下载目录里没有可整理的文件，或者对应类型的整理还是关闭状态。</div>';
}

function renderHolds() {
  const box = $('holds-box');
  const holds = state.snapshot?.holds || [];
  const err = state.snapshot?.holdsError;
  box.hidden = !holds.length && !err;
  $('holds-list').innerHTML = (err ? `<div class="item-reason err">${esc(err)}（点「全部放行」可清空并重建保护记录）</div>` : '') + holds.map((h) => `<div class="hold-item">
      <div class="hold-path">${esc(h.path)}</div>
      <button class="text-btn" type="button" data-hold="${esc(h.path)}">放行</button>
    </div>`).join('');
}

function renderHistory() {
  const box = $('history-list');
  const runs = state.snapshot?.history || [];
  if (!runs.length) {
    const err = state.snapshot?.historyError;
    box.innerHTML = err
      ? `<div class="item-reason err">${esc(err)}（可点上方「清空历史」重建）</div>`
      : '<div class="empty">还没有整理记录。新的整理会自动显示在这里。</div>';
    return;
  }
  box.innerHTML = runs.map((run) => {
    const items = Array.isArray(run.items) ? run.items : [];
    const remaining = items.filter((i) => i.status === 'moved').length;
    const undone = run.undone
      ? `<span class="pill warn">已撤销${run.undoRestored ? ` · 恢复 ${run.undoRestored}` : ''}</span>`
      : (run.undoRestored
        ? `<span class="pill warn">部分撤销 · 已恢复 ${run.undoRestored}${remaining ? ` · 剩余 ${remaining}` : ''}</span>`
        : '');
    const activeFilter = historyFilters[run.id] || 'all';
    const detail = items.length
      ? `<details class="run-details"${activeFilter !== 'all' ? ' open' : ''}><summary>查看 ${items.length} 个文件</summary><div class="item-list">${filteredItemsHTML(items, activeFilter, false)}</div></details>`
      : '';
    const undoBtn = remaining
      ? `<button class="text-btn run-undo" type="button" data-undo-run="${esc(run.id)}">撤销这一条（剩余 ${remaining} 个文件）</button>`
      : '';
    return `<article class="run">
      <div class="run-head">
        <div>
          <div class="run-title">${TRIGGER_TEXT[run.trigger] || esc(run.trigger)}</div>
          <div class="small muted">${fmtTime(run.finishedAt)}</div>
        </div>
        ${undone}
      </div>
      <div class="chips">${chipsHTML(run.summary, false, { runId: run.id, active: activeFilter, total: items.length })}</div>
      ${run.summary?.removedDirs ? `<p class="hint">已清理 ${run.summary.removedDirs} 个空目录。</p>` : ''}
      ${detail}
      ${undoBtn}
    </article>`;
  }).join('');
}

function fillForm(cfg) {
  F.autoSort.checked = !!cfg.autoSort;
  F.source.value = cfg.source || '';
  F.apkEnabled.checked = !!cfg.apkEnabled;
  F.apkDest.value = cfg.apkDest || '';
  F.apkTemplate.value = cfg.apkTemplate || '';
  F.moduleEnabled.checked = !!cfg.moduleEnabled;
  F.moduleDest.value = cfg.moduleDest || '';
  F.moduleTemplate.value = cfg.moduleTemplate || '';
  F.interval.value = cfg.intervalSeconds;
  const settleStr = String(cfg.settleSeconds ?? 3);
  if (F.settlePreset.querySelector(`option[value="${settleStr}"]`)) {
    F.settlePreset.value = settleStr;
    F.settleCustom.value = '';
  } else {
    F.settlePreset.value = 'custom';
    F.settleCustom.value = settleStr;
  }
  F.dedupe.checked = !!cfg.dedupe;
  F.notify.checked = !!cfg.notify;
  F.recursive.checked = !!cfg.recursive;
  F.cleanupEmpty.checked = !!cfg.cleanupEmptyDirs;
  F.minSize.value = cfg.minSizeMB || 0;
  F.maxSize.value = cfg.maxSizeMB || 0;
  F.excludes.value = (cfg.excludes || []).join('\n');
  F.conflict.value = cfg.conflict || 'rename';
  const cats = new Map((cfg.categories || []).map((c) => [c.id, c]));
  for (const [id] of CAT_DEFS) {
    const c = cats.get(id) || {};
    CATS[id].enabled.checked = !!c.enabled;
    CATS[id].dest.value = c.dest || '';
    CATS[id].template.value = c.template || '';
    CATS[id].dateFolders.value = c.dateFolders || '';
  }
  syncFieldDisabled();
}

function readSettleSeconds() {
  if (F.settlePreset.value === 'custom') return parseInt(F.settleCustom.value, 10);
  return parseInt(F.settlePreset.value, 10);
}

function syncFieldDisabled() {
  [F.apkDest, F.apkTemplate].forEach((el) => { el.disabled = !F.apkEnabled.checked; });
  [F.moduleDest, F.moduleTemplate].forEach((el) => { el.disabled = !F.moduleEnabled.checked; });
  for (const [id] of CAT_DEFS) {
    const c = CATS[id];
    [c.dest, c.template, c.dateFolders].forEach((el) => { el.disabled = !c.enabled.checked; });
  }
  const custom = F.settlePreset.value === 'custom';
  F.settleCustom.hidden = !custom;
  F.settleCustom.disabled = !custom;
}

function readForm() {
  return {
    schema: 3,
    autoSort: F.autoSort.checked,
    intervalSeconds: parseInt(F.interval.value, 10),
    settleSeconds: readSettleSeconds(),
    source: F.source.value.trim(),
    apkEnabled: F.apkEnabled.checked,
    apkDest: F.apkDest.value.trim(),
    apkTemplate: F.apkTemplate.value.trim(),
    moduleEnabled: F.moduleEnabled.checked,
    moduleDest: F.moduleDest.value.trim(),
    moduleTemplate: F.moduleTemplate.value.trim(),
    dedupe: F.dedupe.checked,
    conflict: F.conflict.value,
    categories: CAT_DEFS.map(([id]) => ({
      id,
      enabled: CATS[id].enabled.checked,
      dest: CATS[id].enabled.checked ? (CATS[id].dest.value.trim() || CATS[id].dest.placeholder) : CATS[id].dest.value.trim(),
      template: CATS[id].template.value.trim() || '{original}',
      dateFolders: CATS[id].dateFolders.value,
    })),
    excludes: F.excludes.value.split(/[\n,，;；]+/).map((x) => x.trim()).filter(Boolean),
    notify: F.notify.checked,
    recursive: F.recursive.checked,
    cleanupEmptyDirs: F.cleanupEmpty.checked,
    minSizeMB: Number.isFinite(Number(F.minSize.value || 0)) ? Number(F.minSize.value || 0) : -1,
    maxSizeMB: Number.isFinite(Number(F.maxSize.value || 0)) ? Number(F.maxSize.value || 0) : -1,
  };
}

function updateDirty() {
  if (!state.snapshot) return;
  state.dirty = JSON.stringify(canonical(readForm())) !== JSON.stringify(canonical(state.snapshot.settings));
  $('dirty-label').textContent = state.dirty ? '有未保存的更改' : '没有未保存的更改';
  updateButtons();
}

function canUndo() {
  const runs = state.snapshot?.history || [];
  return runs.some((r) => (r.items || []).some((i) => i.status === 'moved'));
}

function updateButtons() {
  const busy = state.busy;
  const ok = state.connected;
  $('btn-run').disabled = busy || !ok;
  $('btn-preview').disabled = busy || !ok;
  $('btn-refresh').disabled = busy; // 连接失败时也保持可点，方便重试
  const running = !!state.snapshot?.serviceRunning;
  $('btn-start-service').hidden = !ok || running;
  $('btn-start-service').disabled = busy || !ok || running;
  $('btn-undo').disabled = busy || !ok || !canUndo();
  $('btn-save').disabled = busy || !ok || !state.dirty;
  $('btn-reset').disabled = busy || !ok || !state.dirty;
  $('btn-clear-history').disabled = busy || !ok || (!(state.snapshot?.history || []).length && !state.snapshot?.historyError);
  $('btn-release-all').disabled = busy || !ok || (!(state.snapshot?.holds || []).length && !state.snapshot?.holdsError);
  document.querySelectorAll('main input, main select, main textarea').forEach((el) => { el.disabled = busy; });
  if (!busy) syncFieldDisabled();
}

function renderAll() {
  renderStatus();
  renderLast();
  renderPreview();
  renderHolds();
  renderHistory();
  updateDirty();
}

let refreshSeq = 0;
async function refresh(silent = false) {
  const seq = ++refreshSeq;
  try {
    const snap = await api('snapshot');
    if (seq !== refreshSeq) return; // 较晚发出的请求已返回，丢弃过期快照
    state.snapshot = snap;
    state.connected = true;
    logLoaded = false; // 新快照可能对应新的整理结果，下次打开「关于」重新拉日志
    if (!state.draft || !state.dirty) {
      state.draft = clone(snap.settings);
      fillForm(state.draft);
      state.dirty = false;
    }
    renderAll();
    if (!silent) notice('已刷新。', 'success');
  } catch (e) {
    if (seq !== refreshSeq) return; // 过期请求的失败不能覆盖新连接状态
    state.connected = false;
    $('service-badge').textContent = '连接失败';
    $('service-badge').className = 'badge off';
    $('status-line').textContent = e.message || String(e);
    updateButtons();
    if (!silent || !state.snapshot) notice(e.message || String(e), 'error');
  }
}

async function withBusy(fn) {
  if (state.busy) return;
  refreshSeq++; // 让操作前发出的静默刷新失效，避免旧快照覆盖操作结果
  state.busy = true;
  updateButtons();
  try {
    await fn();
  } catch (e) {
    notice(e.message || String(e), 'error');
    try { await refresh(true); } catch { /* ignore */ }
  } finally {
    state.busy = false;
    updateButtons();
  }
}

function bindSettingsChange() {
  const onChange = () => { syncFieldDisabled(); updateDirty(); };
  const fields = Object.values(F);
  for (const [id] of CAT_DEFS) fields.push(CATS[id].enabled, CATS[id].dest, CATS[id].template, CATS[id].dateFolders);
  fields.forEach((el) => {
    el.addEventListener('input', onChange);
    el.addEventListener('change', onChange);
  });
}

$('btn-run').addEventListener('click', () => withBusy(async () => {
  notice('正在整理…');
  const data = await api('run');
  state.preview = null;
  const s = data.summary || {};
  await refresh(true);
  let message = `整理完成：整理 ${s.moved || 0} 个`;
  if (s.overwritten) message += `（覆盖 ${s.overwritten} 个）`;
  message += `，去重 ${s.deduped || 0} 个，跳过 ${s.skipped || 0} 个，失败 ${s.failed || 0} 个。`;
  if (s.removedDirs) message += ` 清理空目录 ${s.removedDirs} 个。`;
  resultFilters.last = 'all';
  notice(data.warning ? `${message}${data.warning}` : message, s.failed || data.warning ? 'info' : 'success');
}));

$('btn-preview').addEventListener('click', () => withBusy(async () => {
  const data = await api('preview');
  state.preview = data;
  resultFilters.preview = 'all';
  state.previewAt = Math.floor(Date.now() / 1000);
  renderPreview();
  const s = data.summary || {};
  let message = `预览生成：计划整理 ${s.moved || 0} 个`;
  if (s.overwritten) message += `（覆盖 ${s.overwritten} 个）`;
  message += `，去重 ${s.deduped || 0} 个，跳过 ${s.skipped || 0} 个，未改动任何文件。`;
  notice(message, 'success');
}));

$('btn-undo').addEventListener('click', () => withBusy(async () => {
  const data = await api('undo');
  const r = data.result || {};
  const detail = `恢复 ${r.restored || 0} 个${r.conflicted ? `，冲突 ${r.conflicted} 个` : ''}${r.failed ? `，失败 ${r.failed} 个` : ''}`;
  const extra = r.note ? ` ${r.note}` : '';
  await refresh(true);
  if (data.warning) notice(`撤销结果：${detail}。${data.warning}${extra}`, r.restored ? 'info' : 'error');
  else if (r.conflicted || r.failed) notice(`部分撤销：${detail}。排除冲突后可再次点「撤销上次整理」继续恢复剩余文件。${extra}`, 'info');
  else notice(`已撤销上次整理：${detail}。恢复的文件已加入撤销保护，不会再次自动整理。${extra}`, r.restored ? (r.note ? 'info' : 'success') : 'error');
}));

$('view-home').addEventListener('click', (e) => {
  const chip = e.target.closest('.filter-chip[data-result]');
  if (!chip) return;
  const scope = chip.dataset.result;
  if (!(scope in resultFilters)) return;
  resultFilters[scope] = chip.dataset.filter || 'all';
  if (scope === 'last') renderLast();
  else renderPreview();
});

$('history-list').addEventListener('click', (e) => {
  const chip = e.target.closest('.filter-chip[data-run-filter]');
  if (!chip) return;
  historyFilters[chip.dataset.runFilter] = chip.dataset.filter || 'all';
  renderHistory();
});

$('history-list').addEventListener('click', (e) => {
  const btn = e.target.closest('[data-undo-run]');
  if (!btn || state.busy) return;
  const runId = btn.dataset.undoRun;
  withBusy(async () => {
    const data = await api('undo', { runId });
    const r = data.result || {};
    const detail = `恢复 ${r.restored || 0} 个${r.conflicted ? `，冲突 ${r.conflicted} 个` : ''}${r.failed ? `，失败 ${r.failed} 个` : ''}`;
    const extra = r.note ? ` ${r.note}` : '';
    await refresh(true);
    if (data.warning) notice(`撤销结果：${detail}。${data.warning}${extra}`, r.restored ? 'info' : 'error');
    else if (r.conflicted || r.failed) notice(`部分撤销：${detail}。可继续点同一条记录的撤销按钮。${extra}`, 'info');
    else notice(`已撤销该条整理：${detail}。${extra}`, r.restored ? 'success' : 'error');
  });
});

$('holds-list').addEventListener('click', (e) => {
  const btn = e.target.closest('[data-hold]');
  if (!btn || state.busy) return;
  const path = btn.dataset.hold;
  withBusy(async () => {
    await api('holds.release', { path });
    await refresh(true);
    notice(`已放行：${path.split('/').pop()}，下次整理会正常处理。`, 'success');
  });
});

$('btn-release-all').addEventListener('click', () => withBusy(async () => {
  await api('holds.release', { all: true });
  await refresh(true);
  notice('已全部放行，这些文件下次整理会正常处理。', 'success');
}));

$('btn-refresh').addEventListener('click', () => withBusy(() => refresh(false)));

$('btn-start-service').addEventListener('click', () => withBusy(async () => {
  notice('正在启动后台服务…');
  const data = await api('service.start');
  await refresh(true);
  if (!data.serviceRunning) throw new Error('后台服务启动检查未通过，请刷新后重试。');
  notice(data.alreadyRunning ? '后台服务已经在运行，无需重复启动。' : '后台服务已启动，自动整理已恢复运行。', 'success');
}));

$('settings-form').addEventListener('submit', (e) => {
  e.preventDefault();
  withBusy(async () => {
    const cfg = readForm();
    if (!Number.isInteger(cfg.intervalSeconds) || cfg.intervalSeconds < 3 || cfg.intervalSeconds > 86400) {
      throw new Error('检查间隔必须是 3–86400 之间的整数秒。');
    }
    if (!Number.isInteger(cfg.settleSeconds) || cfg.settleSeconds < 0 || cfg.settleSeconds > 86400) {
      throw new Error('稳定后等待时间必须是 0–86400 之间的整数秒（自定义项请填 1–86400）。');
    }
    const saved = await api('settings.save', { settings: cfg });
    state.draft = clone(saved);
    state.dirty = false;
    state.preview = null; // 设置变了，旧预览作废
    fillForm(saved);
    await refresh(true);
    notice('设置已保存。自动整理会按新设置运行。', 'success');
  });
});

$('btn-reset').addEventListener('click', () => {
  if (!state.snapshot) return;
  state.draft = clone(state.snapshot.settings);
  fillForm(state.draft);
  state.dirty = false;
  $('dirty-label').textContent = '没有未保存的更改';
  updateButtons();
  notice('已还原为上次保存的设置。');
});

// 清空历史用页面内“点两次确认”，不依赖某些 WebView 里会被直接拦截的 window.confirm。
let clearArmedUntil = 0;
let clearArmTimer = 0;
$('btn-clear-history').addEventListener('click', () => {
  if (state.busy) return;
  const btn = $('btn-clear-history');
  if (Date.now() > clearArmedUntil) {
    clearArmedUntil = Date.now() + 4000;
    btn.textContent = '再点一次确认清空';
    notice('再点一次「再点一次确认清空」将清空全部整理历史（不会删除已整理的文件）。');
    clearTimeout(clearArmTimer);
    clearArmTimer = setTimeout(() => {
      if (Date.now() >= clearArmedUntil) btn.textContent = '清空历史';
    }, 4100);
    return;
  }
  clearArmedUntil = 0;
  clearTimeout(clearArmTimer);
  withBusy(async () => {
    await api('history.clear');
    state.preview = null;
    await refresh(true);
    notice('历史已清空，已整理的文件不受影响。', 'success');
  }).finally(() => { btn.textContent = '清空历史'; });
});

let logLoaded = false;
async function loadLog(force = false) {
  if (logLoaded && !force) return;
  try {
    const data = await api('log.read');
    const text = (data.log || '').trim();
    $('log-box').textContent = text || '还没有日志。整理过一次之后这里会显示每次整理的数量与失败原因。';
    logLoaded = true;
  } catch (e) {
    $('log-box').textContent = `读取日志失败：${e.message || e}`;
  }
}
$('btn-refresh-log').addEventListener('click', () => loadLog(true));
$('btn-copy-log').addEventListener('click', async () => {
  const text = $('log-box').textContent || '';
  try {
    if (navigator.clipboard?.writeText) await navigator.clipboard.writeText(text);
    else {
      const area = document.createElement('textarea');
      area.value = text;
      area.style.position = 'fixed';
      area.style.opacity = '0';
      document.body.appendChild(area);
      area.select();
      const ok = document.execCommand('copy');
      area.remove();
      if (!ok) throw new Error('当前 WebView 不允许复制');
    }
    notice('日志已复制，可以粘贴给作者排查问题。', 'success');
  } catch (e) {
    notice(`复制失败：${e.message || e}。可长按日志手动选择复制。`, 'error');
  }
});

// 备份导出：用 Blob 生成下载，不需要写存储权限
$('btn-export').addEventListener('click', () => withBusy(async () => {
  const data = await api('backup.export');
  const text = JSON.stringify(data.backup, null, 2);
  const blob = new Blob([text], { type: 'application/json' });
  const url = URL.createObjectURL(blob);
  const a = document.createElement('a');
  a.href = url;
  a.download = data.fileName || 'apksort-backup.json';
  document.body.appendChild(a);
  a.click();
  a.remove();
  setTimeout(() => URL.revokeObjectURL(url), 4000);
  notice(`备份已生成：${a.download}。如果浏览器没有自动保存，请检查下载目录。`, 'success');
}));

// 备份导入：先本地预检并展示摘要，用户确认后才提交
let pendingBackup = null;
$('btn-import').addEventListener('click', () => {
  if (state.busy) return;
  $('import-file').value = '';
  $('import-file').click();
});

$('import-file').addEventListener('change', async (e) => {
  const file = e.target.files && e.target.files[0];
  // 立刻清空 input：否则取消后再次选择同一个文件不会触发 change
  e.target.value = '';
  if (!file) return;
  pendingBackup = null;
  const box = $('import-preview');
  try {
    if (file.size > 4 * 1024 * 1024) throw new Error('备份文件过大（上限 4 MB）');
    const text = await file.text();
    const obj = JSON.parse(text);
    if (obj.kind !== 'apksort-backup') throw new Error('不是 apksort 备份文件');
    pendingBackup = obj;
    const runs = obj.history?.runs?.length || 0;
    const cats = (obj.settings?.categories || []).filter((c) => c.enabled).map((c) => c.id).join('、') || '无';
    box.hidden = false;
    box.innerHTML = `<p>将导入 <strong>${esc(file.name)}</strong>：版本 ${esc(obj.version || '?')}，${runs} 条历史，已启用分类：${esc(cats)}。</p>
      <p class="hint">导入会覆盖当前设置、历史与撤销保护，但不会删除或移动任何文件。</p>
      <div class="actions">
        <button class="btn primary" type="button" id="btn-import-confirm">确认导入</button>
        <button class="btn ghost" type="button" id="btn-import-cancel">取消</button>
      </div>`;
  } catch (err) {
    box.hidden = false;
    box.innerHTML = `<p class="item-reason err">无法导入：${esc(err.message || err)}</p>`;
  }
});

$('import-preview').addEventListener('click', (e) => {
  if (e.target.id === 'btn-import-cancel') {
    pendingBackup = null;
    $('import-preview').hidden = true;
    return;
  }
  if (e.target.id !== 'btn-import-confirm' || !pendingBackup) return;
  withBusy(async () => {
    await api('backup.import', { backup: pendingBackup });
    pendingBackup = null;
    $('import-preview').hidden = true;
    state.dirty = false;
    state.preview = null;
    await refresh(true);
    notice('备份已导入，设置、历史和撤销保护已恢复。', 'success');
  });
});

bindSettingsChange();
updateButtons();

refresh(true);

const canAutoRefresh = () => !state.busy && (!document.visibilityState || document.visibilityState === 'visible');
setInterval(() => {
  if (canAutoRefresh()) refresh(true);
}, POLL_MS);

document.addEventListener('visibilitychange', () => {
  if (canAutoRefresh()) refresh(true);
});