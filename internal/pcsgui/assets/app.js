/* ============================================================
 * BaiduPCS-X2 - 前端逻辑（原生 JS，无任何第三方依赖）
 * ============================================================ */
'use strict';

/* ---------- 基础工具 ---------- */
const $ = (sel, root = document) => root.querySelector(sel);
const $$ = (sel, root = document) => Array.from(root.querySelectorAll(sel));
const esc = (s) => String(s == null ? '' : s).replace(/[&<>"']/g, (c) => ({ '&': '&amp;', '<': '&lt;', '>': '&gt;', '"': '&quot;', "'": '&#39;' }[c]));

const ICONS = {
  folder: '<svg viewBox="0 0 24 24" fill="currentColor"><path d="M3 6.5A2.5 2.5 0 0 1 5.5 4h3.6c.7 0 1.4.3 1.9.8L12.6 6h5.9A2.5 2.5 0 0 1 21 8.5v9a2.5 2.5 0 0 1-2.5 2.5h-13A2.5 2.5 0 0 1 3 17.5v-11z"/></svg>',
  file: '<svg viewBox="0 0 24 24" fill="currentColor"><path d="M6 2.5h7.6L19 8v12a1.5 1.5 0 0 1-1.5 1.5h-11A1.5 1.5 0 0 1 5 20V4a1.5 1.5 0 0 1 1-1.5zm7 1.8V8.5h4.2L13 4.3z"/></svg>',
  download: '<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round"><path d="M12 4v11"/><path d="m7 11 5 5 5-5"/><path d="M5 20h14"/></svg>',
  upload: '<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round"><path d="M12 20V9"/><path d="m7 13 5-5 5 5"/><path d="M5 4h14"/></svg>',
  transfer: '<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round"><path d="M4 7h13"/><path d="m14 4 3 3-3 3"/><path d="M20 17H7"/><path d="m10 14-3 3 3 3"/></svg>',
  inbox: '<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.5" stroke-linecap="round" stroke-linejoin="round"><path d="M3 13h5l1.5 3h5L16 13h5"/><path d="M5.5 5h13L21 13v5a2 2 0 0 1-2 2H5a2 2 0 0 1-2-2v-5z"/></svg>',
  empty: '<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.5" stroke-linecap="round" stroke-linejoin="round"><path d="M3 7a2 2 0 0 1 2-2h4l2 2h8a2 2 0 0 1 2 2v8a2 2 0 0 1-2 2H5a2 2 0 0 1-2-2z"/></svg>',
  check: '<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2.4" stroke-linecap="round" stroke-linejoin="round"><path d="m5 12.5 4.5 4.5L19 7.5"/></svg>',
  warn: '<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.7" stroke-linecap="round" stroke-linejoin="round"><path d="M12 3 2.5 20h19z"/><path d="M12 10v4.5"/><path d="M12 17.5v.2"/></svg>',
};

const fileIcon = (isDir) => `<span class="ficon ${isDir ? 'dir' : 'file'}">${isDir ? ICONS.folder : ICONS.file}</span>`;
const firstChar = (s) => (Array.from(String(s || '?'))[0] || '?').toUpperCase();
const pad2 = (n) => String(n).padStart(2, '0');

/* ---------- 主题：system 跟随系统 / light 浅色 / dark 夜间 ---------- */
const themeMedia = window.matchMedia('(prefers-color-scheme: dark)');
function resolveTheme(mode) {
  if (mode === 'light') return 'light';
  if (mode === 'dark') return 'dark';
  // 跟随系统：优先用后端从 Windows 注册表读到的配色，拿不到再回退浏览器媒体查询
  if (typeof state.systemDark === 'boolean') return state.systemDark ? 'dark' : 'light';
  return themeMedia.matches ? 'dark' : 'light';
}
function onSystemThemeChange() {
  if (state.theme === 'system') document.documentElement.dataset.theme = resolveTheme('system');
}
function applyTheme(mode) {
  state.theme = ['light', 'dark', 'system'].includes(mode) ? mode : 'system';
  document.documentElement.dataset.theme = resolveTheme(state.theme);
  themeMedia.removeEventListener('change', onSystemThemeChange);
  if (state.theme === 'system') themeMedia.addEventListener('change', onSystemThemeChange);
}
function activeThemeCard() {
  const el = document.querySelector('#themeCards .theme-card.active');
  return el ? el.dataset.theme : 'system';
}
function setActiveThemeCard(mode) {
  document.querySelectorAll('#themeCards .theme-card').forEach((btn) => {
    btn.classList.toggle('active', btn.dataset.theme === mode);
  });
}

function fmtDur(sec) {
  sec = Math.max(0, Math.floor(sec || 0));
  const h = Math.floor(sec / 3600), m = Math.floor((sec % 3600) / 60), s = sec % 60;
  return h ? `${h}:${pad2(m)}:${pad2(s)}` : `${pad2(m)}:${pad2(s)}`;
}
function fmtBytes(n) {
  if (!n || n < 0) return '0 B';
  const u = ['B', 'KB', 'MB', 'GB', 'TB', 'PB'];
  let i = 0, v = n;
  while (v >= 1024 && i < u.length - 1) { v /= 1024; i++; }
  return (i === 0 ? v : v.toFixed(2)) + ' ' + u[i];
}

/* ---------- 全局状态 ---------- */
const state = {
  token: '',
  version: '',
  loggedIn: false,
  user: null,
  accounts: [],
  saveRoot: '',
  configDir: '',
  defaultDir: '/',
  theme: 'system',
  systemDark: false,
  view: 'files',
  loginTab: 'cookies',
  autoTimer: null,
  // 文件页
  dir: '/',
  history: ['/'],
  histIdx: 0,
  entries: [],
  total: null,
  selected: new Set(),
  shown: 100,
  pageSize: 100,
  // 目录分页（后端切片）：当前页 / 总页数 / 总条目数
  page: 1,
  totalPages: 1,
  totalItems: 0,
  sortBy: 'name',
  sortOrder: 'asc',
  // 文件视图：list 表格 / grid 图标卡片；选择记忆到 localStorage
  fileView: (() => { try { return localStorage.getItem('pcsx2_fileView') === 'grid' ? 'grid' : 'list'; } catch { return 'list'; } })(),
  loading: false,
  loadSeq: 0,
  search: null,
  // 配额
  quota: null,
  // 账号头像 URL
  avatar: '',
  // 任务
  tasks: [],
  tasksVersion: 0,
  tasksOpen: new Set(),
  pollTimer: null,
  // 分享 / 回收站
  sharePage: 1,
  shareItems: [],
  shareSelected: new Set(),
  // 离线下载
  offlineItems: [],
  recyclePage: 1,
  recycleItems: [],
  recycleSelected: new Set(),
  // 设置
  settings: null,
  es: null,
};

const VIEW_TITLES = { files: '全部文件', tasks: '传输任务', offline: '离线下载', shares: '我的分享', recycle: '回收站', settings: '设置' };
const STATUS_LABEL = { running: '进行中', pending: '排队中', done: '已完成', failed: '失败', canceled: '已取消', interrupted: '已中断' };

/* ---------- API ---------- */
async function api(path, opts = {}) {
  const init = {
    method: opts.body !== undefined ? 'POST' : 'GET',
    headers: {},
  };
  // 会话化：页面已种 httpOnly Cookie，本地无令牌时也由 Cookie 兜底鉴权；
  // 仅当本地存有令牌（URL 注入）时再带头，避免 Cookie 缺失时丢令牌。
  if (state.token) init.headers['X-PCS-Token'] = state.token;
  if (opts.body !== undefined) {
    init.headers['Content-Type'] = 'application/json';
    init.body = JSON.stringify(opts.body);
  }
  let res;
  try {
    res = await fetch('/api' + path, init);
  } catch (e) {
    throw new Error('无法连接本地服务，程序可能已经退出');
  }
  let json = null;
  try { json = await res.json(); } catch (e) { /* ignore */ }
  if (res.status === 401) throw new Error((json && json.error) || '访问令牌无效，请重新从 BaiduPCS-X2 打开窗口');
  if (!json) throw new Error('服务返回异常（HTTP ' + res.status + '）');
  if (!json.ok) throw new Error(json.error || '操作失败');
  return json.data;
}

/* ---------- 轻提示（相同提示在窗口内合并计数，F-10） ---------- */
const toastActive = new Map();
function toast(msg, type = 'info', ms = 3200) {
  const root = $('#toastRoot');
  const key = type + '|' + msg;
  const exist = toastActive.get(key);
  if (exist) {
    exist.count += 1;
    exist.label.textContent = exist.count > 1 ? `×${exist.count} ${msg}` : msg;
    clearTimeout(exist.timer);
    // 定时器闭包内显式带上 key，避免回调无参导致 dismissToast 查不到条目而不清除
    exist.timer = setTimeout(() => dismissToast(key), ms);
    return;
  }
  const el = document.createElement('div');
  el.className = 'toast ' + type;
  const ico = type === 'success' ? '✓' : type === 'error' ? '!' : 'i';
  const label = document.createElement('span');
  label.className = 't-msg';
  label.textContent = msg;
  el.innerHTML = `<span class="t-ico">${ico}</span>`;
  el.appendChild(label);
  root.appendChild(el);
  // 超过上限时挤掉最旧一条；同步清除其定时器与 Map 记录，避免条目泄漏
  while (root.children.length > 5) {
    const old = root.firstChild;
    for (const [k, e] of toastActive) { if (e.el === old) { toastActive.delete(k); clearTimeout(e.timer); break; } }
    old.remove();
  }
  const entry = { el, label, count: 1, timer: 0 };
  entry.timer = setTimeout(() => dismissToast(key), ms);
  toastActive.set(key, entry);
}

function dismissToast(keyOrEl) {
  let key = typeof keyOrEl === 'string' ? keyOrEl : null;
  if (!key) {
    for (const [k, e] of toastActive) { if (e.el === keyOrEl) { key = k; break; } }
  }
  const entry = key && toastActive.get(key);
  if (!entry) return;
  toastActive.delete(key);
  clearTimeout(entry.timer);
  entry.el.style.transition = 'opacity .25s';
  entry.el.style.opacity = '0';
  setTimeout(() => entry.el.remove(), 260);
}

async function copyText(text) {
  try {
    await navigator.clipboard.writeText(text);
    toast('已复制到剪贴板', 'success', 1600);
    return;
  } catch (e) { /* 剪贴板 API 不可用时回退 */ }
  try {
    const ta = document.createElement('textarea');
    ta.value = text;
    ta.style.cssText = 'position:fixed;left:-9999px;top:0;opacity:0';
    document.body.appendChild(ta);
    ta.select();
    const ok = document.execCommand('copy');
    ta.remove();
    toast(ok ? '已复制到剪贴板' : '复制失败，请手动选中复制', ok ? 'success' : 'error', 1800);
  } catch (e) {
    toast('复制失败，请手动选中复制', 'error');
  }
}

/* ---------- 弹窗系统 ---------- */
function openModal({ title, body = '', foot = '', size = '', onMount, onClose }) {
  const root = $('#modalRoot');
  const mask = document.createElement('div');
  mask.className = 'modal-mask';
  mask.innerHTML = `<div class="modal ${size}">
      <div class="modal-head"><h3>${esc(title)}</h3><button class="modal-close" data-close title="关闭">×</button></div>
      <div class="modal-body">${body}</div>
      ${foot ? `<div class="modal-foot">${foot}</div>` : ''}
    </div>`;
  root.appendChild(mask);
  let closed = false;
  const onKey = (e) => { if (e.key === 'Escape' && root.lastElementChild === mask) { e.stopPropagation(); close(); } };
  function close() {
    if (closed) return;
    closed = true;
    mask.remove();
    document.removeEventListener('keydown', onKey, true);
    if (onClose) onClose();
  }
  document.addEventListener('keydown', onKey, true);
  mask.addEventListener('mousedown', (e) => { if (e.target === mask) close(); });
  const closeBtn = $('[data-close]', mask);
  if (closeBtn) closeBtn.onclick = close;
  const ctx = { mask, close, body: $('.modal-body', mask), foot: $('.modal-foot', mask) };
  if (onMount) onMount(ctx);
  return ctx;
}

function confirmDialog({ title, html, okText = '确定', danger = false }) {
  return new Promise((resolve) => {
    let done = false;
    openModal({
      title, size: 'narrow',
      body: `<div class="modal-desc">${html}</div>`,
      foot: `<button class="btn" data-act="cancel">取消</button><button class="btn ${danger ? 'btn-danger' : 'btn-primary'}" data-act="ok">${esc(okText)}</button>`,
      onClose: () => { if (!done) resolve(false); },
      onMount: ({ foot, close }) => {
        $('[data-act="cancel"]', foot).onclick = close;
        $('[data-act="ok"]', foot).onclick = () => { done = true; close(); resolve(true); };
      },
    });
  });
}

function promptDialog({ title, label, value = '', placeholder = '', okText = '确定', hint = '' }) {
  return new Promise((resolve) => {
    let done = false;
    openModal({
      title, size: 'narrow',
      body: `<div class="field"><label>${esc(label)}</label><input id="promptInput" type="text" value="${esc(value)}" placeholder="${esc(placeholder)}" spellcheck="false"></div>${hint ? `<p class="hint">${esc(hint)}</p>` : ''}`,
      foot: `<button class="btn" data-act="cancel">取消</button><button class="btn btn-primary" data-act="ok">${esc(okText)}</button>`,
      onClose: () => { if (!done) resolve(null); },
      onMount: ({ body, foot, close }) => {
        const inp = $('#promptInput', body);
        setTimeout(() => {
          inp.focus();
          const dot = inp.value.lastIndexOf('.');
          inp.setSelectionRange(0, dot > 0 ? dot : inp.value.length);
        }, 30);
        const submit = () => {
          const v = inp.value.trim();
          if (!v) { inp.focus(); return; }
          done = true;
          close();
          resolve(v);
        };
        $('[data-act="cancel"]', foot).onclick = close;
        $('[data-act="ok"]', foot).onclick = submit;
        inp.addEventListener('keydown', (e) => { if (e.key === 'Enter') { e.preventDefault(); submit(); } });
      },
    });
  });
}

/* ---------- 路径小工具（网盘路径统一用 /） ---------- */
const pathJoin = (dir, name) => (dir === '/' ? '/' + name : dir + '/' + name);
const pathBase = (p) => { const parts = String(p).split('/').filter(Boolean); return parts.length ? parts[parts.length - 1] : '/'; };
const pathDir = (p) => { const i = String(p).lastIndexOf('/'); return i <= 0 ? '/' : String(p).slice(0, i); };

/* ============================================================
 * 启动 / 登录 / 帐号
 * ============================================================ */
async function boot() {
  const qs = new URLSearchParams(location.search);
  state.token = qs.get('k') || sessionStorage.getItem('pcs_token') || '';
  if (qs.get('k')) {
    sessionStorage.setItem('pcs_token', state.token);
    history.replaceState(null, '', location.pathname);
  }
  // 会话化：页面合法打开后后端已种 httpOnly Cookie，本地令牌可缺省；
  // 不再因 URL / sessionStorage 无令牌直接硬拦截，后续接口由 Cookie 兜底鉴权。
  connectEvents();
  bindUI();

  try {
    await loadState();
  } catch (e) {
    toast(e.message, 'error', 6000);
  }

  if (state.loggedIn) enterApp(); else showLogin(false);
  startTaskPolling();
}

function connectEvents() {
  try {
    // SSE 自动携带会话 Cookie，不再把令牌拼进查询串；无本地令牌时同样可连。
    state.es = new EventSource('/api/events');
    // P1-1：后端事件总线推送 → 按需刷新对应页面，定时轮询保留为兜底。
    state.es.addEventListener('task', () => pollTasksOnce());
    state.es.addEventListener('state', async () => {
      try { await loadState(); } catch { /* 静默 */ }
      if (state.loggedIn) enterApp(); else showLogin(false);
    });
    // 剪贴板变化（Win32 监听触发）→ 读一次剪贴板识别分享链接；轮询仍是兜底。
    state.es.addEventListener('clip', () => checkClipboard());
    // 托盘「设置」等菜单动作 → 在已开着的窗口内直接切换到指定视图（后端 goto 事件）；
    // 窗口未打开时由后端回退带哈希重开。
    state.es.addEventListener('goto', (e) => {
      let d = {};
      try { d = JSON.parse(e.data || '{}'); } catch { /* 载荷缺失则忽略 */ }
      const v = d.view;
      if (v && VIEW_TITLES[v] && state.loggedIn) switchView(v);
    });
  } catch (e) { /* 忽略：SSE 不可用不影响功能 */ }
  bindDragDrop();
}

/* ---------- 拖拽上传：浏览器拿不到本地绝对路径，先暂存到后端再走上传弹窗 ---------- */
function bindDragDrop() {
  const zone = $('#view-files');
  if (!zone || zone._dragBound) return;
  zone._dragBound = true;
  zone.addEventListener('dragenter', (e) => {
    e.preventDefault();
    if (e.dataTransfer && [...(e.dataTransfer.types || [])].includes('Files')) zone.classList.add('drag-over');
  });
  zone.addEventListener('dragover', (e) => e.preventDefault());
  zone.addEventListener('dragleave', () => zone.classList.remove('drag-over'));
  zone.addEventListener('drop', async (e) => {
    e.preventDefault();
    zone.classList.remove('drag-over');
    const files = [...(e.dataTransfer.files || [])];
    if (!files.length) return;
    try {
      toast('正在接收拖拽文件…');
      const paths = await stageDroppedFiles(files);
      if (paths.length) openUploadModal(paths, false);
    } catch (err) { toast(err.message, 'error', 6000); }
  });
}

async function stageDroppedFiles(files) {
  const fd = new FormData();
  for (const f of files) fd.append('files', f, f.name);
  const headers = {};
  if (state.token) headers['X-PCS-Token'] = state.token;
  const res = await fetch('/api/upload/stage', {
    method: 'POST',
    headers,
    body: fd,
  });
  let json = null;
  try { json = await res.json(); } catch { /* ignore */ }
  if (!json || !json.ok) throw new Error((json && json.error) || '拖拽文件暂存失败');
  return (json.data && json.data.paths) || [];
}

async function loadState() {
  const s = await api('/state');
  state.version = s.version || '';
  state.loggedIn = !!s.loggedIn;
  state.user = s.user || null;
  state.accounts = s.accounts || [];
  state.saveRoot = s.saveRoot || '';
  state.configDir = s.configDir || '';
  state.defaultDir = s.defaultDir || '/';
  state.systemDark = !!s.systemDark;
  try { state.settings = await api('/config'); } catch { state.settings = null; }
  applyTheme(state.settings && state.settings.guiTheme);
  syncViewSwitch();
  renderAccountChip();
}

function renderAccountChip() {
  const chip = $('#accountChip');
  if (!state.loggedIn || !state.user) {
    chip.innerHTML = `<span class="avatar">?</span><span class="name">未登录</span><span class="caret">▾</span>`;
    return;
  }
  const n = state.user.name || ('UID ' + state.user.uid);
  const letter = firstChar(n);
  const avatarHtml = state.avatar
    ? `<img class="avatar avatar-img" src="${esc(state.avatar)}" alt="">`
    : `<span class="avatar">${esc(letter)}</span>`;
  chip.innerHTML = `${avatarHtml}<span class="name" title="${esc(n)}">${esc(n)}</span><span class="caret">▾</span>`;
  const img = chip.querySelector('.avatar-img');
  if (img) img.onerror = () => img.replaceWith(Object.assign(document.createElement('span'), { className: 'avatar', textContent: letter }));
}

async function loadAvatar() {
  try {
    const d = await api('/avatar');
    state.avatar = d.avatar || '';
  } catch {
    state.avatar = '';
  }
  renderAccountChip();
}

function renderAccountMenu() {
  const menu = $('#accountMenu');
  let html = `<div class="am-title">已登录帐号（${state.accounts.length}）</div>`;
  for (const a of state.accounts) {
    html += `<div class="am-item" data-uid="${a.uid}" data-name="${esc(a.name)}" data-active="${a.active ? '1' : '0'}" title="${a.active ? '当前帐号' : '点击切换到此帐号'}">
        <span class="avatar">${esc(firstChar(a.name))}</span>
        <span class="am-name">${esc(a.name)}</span>
        ${a.active ? '<span class="am-tag">当前</span>' : ''}
        <button class="am-out" data-out="${a.uid}" title="退出该帐号">退出</button>
      </div>`;
  }
  html += `<div class="am-divider"></div><button class="am-action" data-act="add">＋ 添加 / 重新登录其他帐号</button>`;
  menu.innerHTML = html;
  menu.classList.remove('hidden');
}

function toggleAccountMenu(forceHide) {
  const menu = $('#accountMenu');
  if (forceHide || !menu.classList.contains('hidden')) { menu.classList.add('hidden'); return; }
  renderAccountMenu();
}

async function onAccountMenuClick(e) {
  const menu = $('#accountMenu');
  const outBtn = e.target.closest('[data-out]');
  if (outBtn) {
    e.stopPropagation();
    const item = outBtn.closest('.am-item');
    const uid = Number(outBtn.dataset.out);
    menu.classList.add('hidden');
    const yes = await confirmDialog({
      title: '退出帐号',
      html: `确定退出百度帐号 <b>${esc(item.dataset.name)}</b> 吗？<br><span class="hint">只是从本机配置中移除登录信息，不会注销百度帐号。</span>`,
      okText: '退出', danger: true,
    });
    if (!yes) return;
    try {
      await api('/logout', { body: { uid } });
      toast('已退出帐号', 'success');
      await loadState();
      if (state.loggedIn) { resetToDir(state.defaultDir); refreshQuota(); }
      else { showLogin(false); $('#quotaText').textContent = '登录后显示'; $('#quotaPct').textContent = '--'; $('#quotaFill').style.width = '0'; }
    } catch (err) { toast(err.message, 'error', 6000); }
    return;
  }

  const addBtn = e.target.closest('[data-act="add"]');
  if (addBtn) {
    menu.classList.add('hidden');
    showLogin(state.loggedIn);
    return;
  }

  const item = e.target.closest('.am-item');
  if (item) {
    menu.classList.add('hidden');
    if (item.dataset.active === '1') return;
    try {
      await api('/su', { body: { uid: Number(item.dataset.uid) } });
      toast('已切换到帐号：' + item.dataset.name, 'success');
      await loadState();
      $('#searchInput').value = '';
      resetToDir(state.defaultDir);
      refreshQuota();
    } catch (err) { toast(err.message, 'error', 6000); }
  }
}

function showLogin(canClose) {
  $('#loginMask').classList.remove('hidden');
  $('#loginClose').classList.toggle('hidden', !canClose);
  loginError('');
  resumeAutoLoginIfWaiting();
  setTimeout(() => {
    const el = state.loginTab === 'cookies' ? $('#loginCookies') : $('#loginBduss');
    if (el) el.focus();
  }, 60);
}

function loginError(msg) {
  const el = $('#loginError');
  if (!msg) { el.classList.add('hidden'); el.textContent = ''; return; }
  el.textContent = msg;
  el.classList.remove('hidden');
}

/* ---------- 浏览器自动登录 ---------- */
function setAutoUI(mode, msg) {
  const btn = $('#btnAutoLogin');
  const cancel = $('#btnAutoCancel');
  const status = $('#autoStatus');
  if (!btn || !status) return;
  if (mode === 'waiting') {
    btn.disabled = true; btn.textContent = '等待浏览器中完成登录…';
    cancel.classList.remove('hidden');
    status.classList.remove('hidden', 'error', 'ok');
    status.textContent = msg || '等待在弹出的浏览器窗口中完成登录…';
  } else if (mode === 'done') {
    btn.disabled = false; btn.textContent = '在浏览器中登录百度网盘';
    cancel.classList.add('hidden');
    status.classList.remove('error'); status.classList.add('ok');
    status.textContent = msg || '登录成功';
  } else if (mode === 'failed' || mode === 'canceled') {
    btn.disabled = false; btn.textContent = '重新在浏览器中登录';
    cancel.classList.add('hidden');
    status.classList.remove('ok');
    if (msg) { status.classList.remove('hidden'); status.classList.add('error'); status.textContent = msg; }
    else status.classList.add('hidden');
  } else {
    btn.disabled = false; btn.textContent = '在浏览器中登录百度网盘';
    cancel.classList.add('hidden'); status.classList.add('hidden');
  }
}

function stopAutoPoll() {
  if (state.autoTimer) { clearInterval(state.autoTimer); state.autoTimer = null; }
}

async function startAutoLogin() {
  loginError('');
  setAutoUI('waiting', '正在启动浏览器…');
  try {
    await api('/login-auto', { body: {} }); // body 占位以走 POST
    pollAutoLogin();
  } catch (e) {
    setAutoUI('failed', e.message);
  }
}

function pollAutoLogin() {
  stopAutoPoll();
  state.autoTimer = setInterval(async () => {
    let d;
    try { d = await api('/login-auto/status'); } catch (e) { return; }
    if (d.status === 'waiting') { setAutoUI('waiting', d.msg); return; }
    stopAutoPoll();
    if (d.status === 'done') {
      setAutoUI('done', d.msg || '登录成功');
      toast('登录成功', 'success');
      await loadState();
      enterApp();
    } else if (d.status === 'canceled') {
      setAutoUI('canceled', d.msg || '已取消');
    } else {
      setAutoUI('failed', d.msg || '自动登录失败');
    }
  }, 1200);
}

async function cancelAutoLogin() {
  try { await api('/login-auto/cancel', { body: {} }); } catch (e) { /* 忽略 */ }
  stopAutoPoll();
  setAutoUI('canceled', '已取消自动登录');
}

async function resumeAutoLoginIfWaiting() {
  let d;
  try { d = await api('/login-auto/status'); } catch (e) { return; }
  if (d && d.status === 'waiting') { setAutoUI('waiting', d.msg); pollAutoLogin(); }
}

async function doLogin(e) {
  e.preventDefault();
  const body = {};
  if (state.loginTab === 'cookies') {
    const c = $('#loginCookies').value.trim();
    if (!c) { loginError('请粘贴百度网盘 Cookie 内容'); return; }
    body.cookies = c;
  } else {
    const b = $('#loginBduss').value.trim();
    if (!b) { loginError('请填写 BDUSS'); return; }
    body.bduss = b;
    const st = $('#loginStoken').value.trim();
    if (st) body.stoken = st;
  }
  loginError('');
  const btn = $('#btnLogin');
  btn.disabled = true;
  btn.textContent = '登录中…';
  try {
    const r = await api('/login', { body });
    toast('登录成功：' + r.name, 'success');
    $('#loginCookies').value = '';
    $('#loginBduss').value = '';
    $('#loginStoken').value = '';
    await loadState();
    enterApp();
  } catch (err) {
    loginError(err.message);
  } finally {
    btn.disabled = false;
    btn.textContent = '手动登录';
  }
}

function enterApp() {
  $('#loginMask').classList.add('hidden');
  renderAccountChip();
  loadAvatar();
  if (!state.dir) state.dir = state.defaultDir || '/';
  resetToDir(state.defaultDir || '/');
  refreshQuota();
  pollTasksOnce();
  ensureNotifyPermission();
  startClipWatch();
  // 托盘“设置”菜单以 #settings 唤起，启动时按 hash 定位到对应视图
  const hashView = (location.hash || '').replace(/^#/, '');
  if (hashView && VIEW_TITLES[hashView]) switchView(hashView);
  if (state.view === 'shares') loadShares(state.sharePage);
  if (state.view === 'offline') loadOffline();
  if (state.view === 'recycle') loadRecycle(state.recyclePage);
  if (state.view === 'settings') loadSettings();
}

function resetToDir(dir) {
  state.search = null;
  state.history = [dir || '/'];
  state.histIdx = 0;
  loadDir(dir || '/', { push: false });
}

/* ============================================================
 * 视图切换
 * ============================================================ */
function switchView(view) {
  state.view = view;
  $$('.nav-item').forEach((b) => b.classList.toggle('active', b.dataset.view === view));
  $$('.view').forEach((v) => v.classList.toggle('hidden', v.id !== 'view-' + view));
  $('#pageTitle').textContent = VIEW_TITLES[view] || '';
  $('#accountMenu').classList.add('hidden');
  if (view === 'files') { renderFiles(); updateNavButtons(); }
  else if (view === 'tasks') renderTasks();
  else if (view === 'shares') loadShares(state.sharePage);
  else if (view === 'offline') loadOffline();
  else if (view === 'recycle') loadRecycle(state.recyclePage);
  else if (view === 'settings') loadSettings();
}

async function refreshCurrent() {
  try { await loadState(); } catch (e) { /* 忽略 */ }
  if (!state.loggedIn) { showLogin(state.loggedIn); return; }
  refreshQuota();
  if (state.view === 'files') reloadCurrent();
  else if (state.view === 'tasks') pollTasksOnce();
  else if (state.view === 'shares') loadShares(state.sharePage);
  else if (state.view === 'offline') loadOffline();
  else if (state.view === 'recycle') loadRecycle(state.recyclePage);
  else if (state.view === 'settings') loadSettings();
}

async function refreshQuota() {
  if (!state.loggedIn) return;
  try {
    const q = await api('/quota');
    state.quota = q;
    $('#quotaPct').textContent = q.ratio.toFixed(1) + '%';
    const bar = $('#quotaFill').parentElement;
    bar.classList.toggle('warn', q.ratio >= 80 && q.ratio < 95);
    bar.classList.toggle('full', q.ratio >= 95);
    $('#quotaFill').style.width = Math.min(100, q.ratio) + '%';
    $('#quotaText').textContent = `已用 ${q.usedText} / 共 ${q.totalText}`;
  } catch (e) {
    $('#quotaText').textContent = '空间信息获取失败';
  }
}

/* ============================================================
 * 文件页
 * ============================================================ */
function pushHistory(dir) {
  if (state.history[state.histIdx] === dir) return;
  state.history = state.history.slice(0, state.histIdx + 1);
  state.history.push(dir);
  state.histIdx = state.history.length - 1;
}

function updateNavButtons() {
  $('#btnBack').disabled = state.search ? true : state.histIdx <= 0;
  $('#btnForward').disabled = state.search ? true : state.histIdx >= state.history.length - 1;
  $('#btnUp').disabled = !!state.search ? false : state.dir === '/';
}

async function loadDir(dir, opts = {}) {
  const seq = ++state.loadSeq;
  state.loading = true;
  state.search = null;
  state.selected.clear();
  state.dir = dir || '/';
  // 翻页（gotoPage）保留当前页；进入新目录 / 上级目录 / 切换排序时回到第 1 页。
  state.page = opts.page || 1;
  if (opts.push !== false) pushHistory(state.dir);
  renderCrumbs();
  updateSelUI();
  showFileState('loading');
  try {
    const data = await api(`/ls?path=${encodeURIComponent(state.dir)}&by=${state.sortBy}&order=${state.sortOrder}&page=${state.page}&size=${state.pageSize}`);
    if (seq !== state.loadSeq) return;
    state.entries = data.entries || [];
    state.total = data.total || { dirs: 0, files: 0, sizeText: '0B' };
    state.dir = data.path || state.dir;
    state.page = data.page || 1;
    state.totalPages = data.totalPages || 1;
    state.totalItems = data.totalItems || 0;
    state.shown = state.pageSize;
    state.loading = false;
    hideFileState();
    renderFiles();
    renderCrumbs();
  } catch (e) {
    if (seq !== state.loadSeq) return;
    state.loading = false;
    state.entries = [];
    state.total = null;
    renderFiles();
    renderCrumbs();
    showFileState('error', e.message, true);
  }
}

// gotoPage 跳转到指定目录页；越界由后端收敛，这里先做前端兜底。
function gotoPage(n) {
  const target = Math.max(1, Math.min(state.totalPages, n));
  if (target === state.page && state.totalPages > 1) return;
  loadDir(state.dir, { push: false, page: target });
}

function reloadCurrent() {
  if (state.view !== 'files') return;
  if (state.search) searchBy(state.search.keyword, state.search.recursive);
  else loadDir(state.dir, { push: false });
}

function renderCrumbs() {
  const c = $('#crumbs');
  if (state.search) {
    c.innerHTML = `<span class="crumb-result">搜索 “${esc(state.search.keyword)}” 的结果（目录 ${esc(state.search.path)}${state.search.recursive ? '，含子目录' : ''}）</span>`;
    updateNavButtons();
    return;
  }
  const parts = state.dir.split('/').filter(Boolean);
  let html = `<button class="crumb ${parts.length === 0 ? 'current' : ''}" data-dir="/">根目录</button>`;
  let acc = '';
  parts.forEach((p, i) => {
    acc += '/' + p;
    html += `<span class="crumb-sep">›</span><button class="crumb ${i === parts.length - 1 ? 'current' : ''}" data-dir="${esc(acc)}" title="${esc(acc)}">${esc(p)}</button>`;
  });
  c.innerHTML = html;
  c.scrollLeft = c.scrollWidth;
  updateNavButtons();
}

function currentList() {
  return state.search ? (state.search.entries || []) : state.entries;
}
function currentTotal() {
  return state.search ? state.search.total : state.total;
}
function findEntry(p) {
  return currentList().find((f) => f.path === p) || null;
}
function selectedEntries() {
  return currentList().filter((f) => state.selected.has(f.path));
}

function showFileState(kind, msg = '', retry = false) {
  const box = $('#fileState');
  box.classList.remove('hidden');
  box.classList.toggle('error', kind === 'error');
  if (kind === 'loading') {
    box.innerHTML = `<div class="spinner"></div><div>正在加载…</div>`;
    return;
  }
  if (kind === 'empty') {
    box.innerHTML = `<div class="state-icon">${ICONS.empty}</div><div>${esc(msg)}</div>`;
    return;
  }
  box.innerHTML = `<div class="state-icon">${ICONS.warn}</div><div>${esc(msg)}</div>${retry ? '<button class="btn btn-sm" id="btnRetryLoad">重试</button>' : ''}`;
  if (retry) $('#btnRetryLoad').onclick = () => reloadCurrent();
}
function hideFileState() { $('#fileState').classList.add('hidden'); }

function showState(id, msg, isError) {
  const el = $('#' + id);
  el.classList.remove('hidden');
  el.classList.toggle('error', !!isError);
  el.innerHTML = `<div class="state-icon">${isError ? ICONS.warn : ICONS.empty}</div><div>${esc(msg)}</div>`;
}
function hideState(id) { $('#' + id).classList.add('hidden'); }

// syncViewSwitch 同步列表/图标切换按钮的高亮态，与 state.fileView 保持一致。
function syncViewSwitch() {
  $$('#viewSwitch [data-fileview]').forEach((b) => b.classList.toggle('active', b.dataset.fileview === state.fileView));
}

// setFileView 切换文件视图（list 表格 / grid 图标卡片），选择写入 localStorage 记忆。
function setFileView(mode) {
  state.fileView = mode === 'grid' ? 'grid' : 'list';
  try { localStorage.setItem('pcsx2_fileView', state.fileView); } catch {}
  syncViewSwitch();
  renderFiles();
}

function renderFiles() {
  const isSearch = !!state.search;
  const list = currentList();
  // 搜索结果仍走前端分片（shown 滚动加载）；目录视图由后端按页切片，直接渲染当前页。
  const visible = isSearch ? list.slice(0, state.shown) : list;
  const grid = state.fileView === 'grid';
  const tbody = $('#fileTbody');
  const gridEl = $('#fileGrid');

  $$('#fileTable th.sortable').forEach((th) => {
    th.style.visibility = isSearch || grid ? 'hidden' : '';
    const on = th.dataset.sort === state.sortBy;
    th.classList.toggle('sorted', on);
    let arrow = th.querySelector('.arrow');
    if (!arrow) { arrow = document.createElement('span'); arrow.className = 'arrow'; th.appendChild(arrow); }
    arrow.textContent = on ? (state.sortOrder === 'asc' ? '▲' : '▼') : '⇅';
    arrow.style.opacity = on ? '1' : '.45';
  });

  if (!list.length) {
    tbody.innerHTML = '';
    gridEl.innerHTML = '';
    if (!state.loading) {
      showFileState('empty', isSearch ? `没有找到文件名包含 “${state.search.keyword}” 的文件` : '这个文件夹是空的，可以点击上方「上传文件」开始');
    }
    $('#filesFoot').innerHTML = '';
    syncCheckAll();
    updateSelUI();
    return;
  }

  const ops = `<div class="row-ops">
        <button data-rop="download">下载</button><button data-rop="share">分享</button><button data-rop="rename">重命名</button><button class="op-del" data-rop="delete">删除</button>
      </div>`;

  const rowHtml = visible.map((f) => {
    const sel = state.selected.has(f.path);
    const sub = isSearch ? `<span class="fpath" title="${esc(pathDir(f.path))}">${esc(pathDir(f.path))}</span>` : '';
    return `<tr class="${f.isDir ? 'is-dir' : ''}${sel ? ' selected' : ''}" data-path="${esc(f.path)}" data-dir="${f.isDir ? '1' : '0'}">
      <td class="col-check"><input type="checkbox" data-check ${sel ? 'checked' : ''}></td>
      <td class="col-name"><div class="name-cell">${fileIcon(f.isDir)}<div class="fname-wrap"><span class="fname" title="${esc(f.name)}">${esc(f.name)}</span>${sub}</div></div></td>
      <td class="col-size num">${esc(f.sizeText || '-')}</td>
      <td class="col-time">${esc(f.mtimeText || '')}</td>
      <td class="col-ops">${ops}</td>
    </tr>`;
  }).join('');

  const cardHtml = visible.map((f) => {
    const sel = state.selected.has(f.path);
    const sub = isSearch ? `<span class="fpath" title="${esc(pathDir(f.path))}">${esc(pathDir(f.path))}</span>` : '';
    return `<div class="file-card ${f.isDir ? 'is-dir' : ''}${sel ? ' selected' : ''}" data-path="${esc(f.path)}" data-dir="${f.isDir ? '1' : '0'}">
      <label class="col-check"><input type="checkbox" data-check ${sel ? 'checked' : ''}></label>
      <div class="card-icon">${fileIcon(f.isDir)}</div>
      <div class="fname" title="${esc(f.name)}">${esc(f.name)}</div>
      <div class="fmeta">${esc(f.sizeText || '-')} · ${esc(f.mtimeText || '')}</div>
      ${sub}
      ${ops}
    </div>`;
  }).join('');

  tbody.innerHTML = grid ? '' : rowHtml;
  gridEl.innerHTML = grid ? cardHtml : '';
  $('#fileTable').classList.toggle('hidden', grid);
  gridEl.classList.toggle('hidden', !grid);

  const t = currentTotal() || { dirs: 0, files: 0, sizeText: '0B' };
  let right = '';
  if (isSearch) {
    let moreBtn = '';
    if (list.length > state.shown) {
      const left = list.length - state.shown;
      moreBtn = `<button class="btn btn-sm" id="btnMore">加载更多（剩余 ${left} 项）</button>`;
    }
    right = moreBtn || '<button class="btn btn-sm" id="btnExitSearch">返回原目录</button>';
  } else {
    // 目录分页：上一页 / 第 x/y 页 / 下一页；仅一页时不渲染翻页控件。
    const tp = state.totalPages;
    const prevDis = state.page <= 1 ? ' disabled' : '';
    const nextDis = state.page >= tp ? ' disabled' : '';
    right = tp > 1
      ? `<span class="pager">
          <button class="btn btn-sm" id="btnPagePrev"${prevDis}>上一页</button>
          <span class="pager-text">第 ${state.page} / ${tp} 页（共 ${state.totalItems} 项）</span>
          <button class="btn btn-sm" id="btnPageNext"${nextDis}>下一页</button>
        </span>`
      : (state.version ? 'BaiduPCS-X2 ' + esc(state.version) : '');
  }
  $('#filesFoot').innerHTML = `<span>${isSearch ? '搜索结果：' : '当前目录：'}共 <b>${t.dirs}</b> 个文件夹，<b>${t.files}</b> 个文件，合计 <b>${esc(t.sizeText)}</b></span>
    <span>${right}</span>`;
  const exitBtn = $('#btnExitSearch');
  if (exitBtn) exitBtn.onclick = exitSearch;
  const moreBtnEl = $('#btnMore');
  if (moreBtnEl) moreBtnEl.onclick = () => { state.shown += state.pageSize; renderFiles(); };
  const prevEl = $('#btnPagePrev');
  if (prevEl) prevEl.onclick = () => gotoPage(state.page - 1);
  const nextEl = $('#btnPageNext');
  if (nextEl) nextEl.onclick = () => gotoPage(state.page + 1);
  syncCheckAll();
  updateSelUI();
}

function updateSelUI() {
  const n = state.selected.size;
  $('#selInfo').innerHTML = n ? `已选 <b>${n}</b> 项` : '';
  $$('[data-selact]').forEach((b) => {
    const act = b.dataset.selact;
    b.disabled = act === 'rename' ? n !== 1 : n === 0;
  });
}

function syncCheckAll() {
  const list = currentList();
  const cb = $('#checkAll');
  const n = list.filter((f) => state.selected.has(f.path)).length;
  cb.checked = list.length > 0 && n === list.length;
  cb.indeterminate = n > 0 && n < list.length;
}

function enterDir(p) {
  $('#searchInput').value = '';
  loadDir(p);
}

function exitSearch() {
  if (!state.search) return;
  state.search = null;
  loadDir(state.dir, { push: false });
}

async function searchBy(kw, recursive) {
  const seq = ++state.loadSeq;
  state.selected.clear();
  state.loading = true;
  showFileState('loading');
  try {
    const data = await api(`/search?q=${encodeURIComponent(kw)}&path=${encodeURIComponent(state.dir)}&r=${recursive ? '1' : '0'}`);
    if (seq !== state.loadSeq) return;
    state.loading = false;
    state.search = { keyword: data.keyword, path: data.path, recursive: data.recursive, entries: data.entries || [], total: data.total };
    state.shown = state.pageSize;
    hideFileState();
    renderCrumbs();
    renderFiles();
  } catch (e) {
    if (seq !== state.loadSeq) return;
    state.loading = false;
    if (state.search) renderFiles(); else { renderCrumbs(); showFileState('error', e.message, false); }
    showFileState('error', e.message, false);
  }
}

function doSearchFromInput() {
  const kw = $('#searchInput').value.trim();
  if (!kw) { toast('请输入要搜索的文件名关键字'); $('#searchInput').focus(); return; }
  searchBy(kw, $('#searchRecursive').checked);
}

/* ---------- 行内操作 & 选择操作 ---------- */
function onRowOp(op, item) {
  if (op === 'download') openDownloadModal([item]);
  else if (op === 'share') openShareModal([item]);
  else if (op === 'rename') doRename(item);
  else if (op === 'delete') doDelete([item]);
}

function onSelAction(act) {
  const sel = selectedEntries();
  if (!sel.length) return;
  if (act === 'download') openDownloadModal(sel);
  else if (act === 'share') openShareModal(sel);
  else if (act === 'move') openCpMvModal('move', sel);
  else if (act === 'copy') openCpMvModal('copy', sel);
  else if (act === 'rename') { if (sel.length === 1) doRename(sel[0]); }
  else if (act === 'delete') doDelete(sel);
}

/* ---------- 自定义右键菜单（替代浏览器原生菜单） ---------- */
let ctxMenuEl = null;

function closeCtxMenu() {
  if (ctxMenuEl) { ctxMenuEl.remove(); ctxMenuEl = null; }
}

function openCtxMenu(x, y, items) {
  closeCtxMenu();
  const menu = document.createElement('div');
  menu.className = 'ctx-menu';
  items.forEach((it) => {
    if (it === 'sep') {
      const s = document.createElement('div');
      s.className = 'ctx-sep';
      menu.appendChild(s);
      return;
    }
    const b = document.createElement('button');
    b.className = 'ctx-item' + (it.danger ? ' danger' : '');
    b.innerHTML = (it.icon ? `<span class="ctx-ico">${it.icon}</span>` : '') + `<span>${esc(it.label)}</span>`;
    b.onclick = () => { closeCtxMenu(); if (it.onClick) it.onClick(); };
    menu.appendChild(b);
  });
  document.body.appendChild(menu);
  const mw = menu.offsetWidth, mh = menu.offsetHeight;
  menu.style.left = Math.max(4, Math.min(x, window.innerWidth - mw - 4)) + 'px';
  menu.style.top = Math.max(4, Math.min(y, window.innerHeight - mh - 4)) + 'px';
  ctxMenuEl = menu;
}

function fileCtxMenu(e, item) {
  const items = [];
  if (item) {
    if (item.isDir) items.push({ label: '打开文件夹', icon: ICONS.folder, onClick: () => enterDir(item.path) });
    items.push({ label: '下载', icon: ICONS.download, onClick: () => openDownloadModal([item]) });
    items.push({ label: '分享', icon: ICONS.inbox, onClick: () => openShareModal([item]) });
    items.push({ label: '移动到…', onClick: () => openCpMvModal('move', [item]) });
    items.push({ label: '复制到…', onClick: () => openCpMvModal('copy', [item]) });
    items.push({ label: '重命名', onClick: () => doRename(item) });
    items.push('sep');
    items.push({ label: '删除', danger: true, onClick: () => doDelete([item]) });
  } else {
    items.push({ label: '上传文件', icon: ICONS.upload, onClick: () => startUpload('files') });
    items.push({ label: '上传文件夹', icon: ICONS.upload, onClick: () => startUpload('folder') });
    items.push({ label: '新建文件夹', icon: ICONS.folder, onClick: doMkdir });
    items.push({ label: '转存链接', icon: ICONS.transfer, onClick: () => openTransferModal() });
    items.push('sep');
    items.push({ label: '刷新', icon: ICONS.check, onClick: reloadCurrent });
  }
  openCtxMenu(e.clientX, e.clientY, items);
}

async function doMkdir() {
  if (state.search) { toast('请先返回原目录再新建文件夹'); return; }
  const name = await promptDialog({ title: '新建文件夹', label: '文件夹名称', placeholder: '请输入文件夹名称', okText: '创建' });
  if (name === null) return;
  if (/[\\/]/.test(name)) { toast('文件夹名称不能包含 / 或 \\', 'error'); return; }
  try {
    await api('/mkdir', { body: { path: pathJoin(state.dir, name) } });
    toast('已创建文件夹：' + name, 'success');
    reloadCurrent();
  } catch (e) { toast(e.message, 'error', 6000); }
}

async function doRename(item) {
  const name = await promptDialog({ title: '重命名', label: '新名称', value: item.name, okText: '保存' });
  if (name === null || name === item.name) return;
  if (/[\\/]/.test(name)) { toast('名称不能包含 / 或 \\', 'error'); return; }
  try {
    await api('/rename', { body: { path: item.path, newName: name } });
    toast('重命名成功', 'success');
    reloadCurrent();
  } catch (e) { toast(e.message, 'error', 6000); }
}

async function doDelete(items) {
  const names = items.slice(0, 4).map((i) => i.name).join('、') + (items.length > 4 ? ` 等 ${items.length} 项` : '');
  const yes = await confirmDialog({
    title: '删除确认',
    html: `确定删除 <b>${esc(names)}</b> 吗？<br><span class="hint">删除后会进入百度网盘回收站，可在「回收站」中还原。</span>`,
    okText: '删除', danger: true,
  });
  if (!yes) return;
  try {
    await api('/remove', { body: { paths: items.map((i) => i.path) } });
    toast(`已删除 ${items.length} 项（移入回收站）`, 'success');
    reloadCurrent();
  } catch (e) { toast(e.message, 'error', 6000); }
}

/* ---------- 下载弹窗 ---------- */
function openDownloadModal(items) {
  const paths = items.map((i) => i.path);
  const dirCount = items.filter((i) => i.isDir).length;
  const totalSize = items.reduce((s, i) => s + (i.size || 0), 0);
  const defaultSave = state.saveRoot || '';
  const listHtml = items.slice(0, 5).map((i) => `<div class="dl-item">${fileIcon(i.isDir)}<span class="fname">${esc(i.name)}</span><span class="fsize">${esc(i.isDir ? '文件夹' : i.sizeText)}</span></div>`).join('')
    + (items.length > 5 ? `<div class="dl-item muted"><span>… 以及其他 ${items.length - 5} 项</span></div>` : '');
  const body = `
    <p class="modal-desc">将下载 <b>${items.length}</b> 个项目${dirCount ? `（其中 ${dirCount} 个文件夹会连同内部文件一起下载）` : ''}${totalSize ? `，文件总计 <b>${fmtBytes(totalSize)}</b>` : ''}：</p>
    <div class="dl-list">${listHtml}</div>
    <div class="field" style="margin-top:14px"><label>保存到本地目录</label>
      <div class="modal-inline"><input id="dlSaveTo" type="text" value="${esc(defaultSave)}" spellcheck="false" placeholder="留空使用默认保存目录"><button type="button" class="btn" id="dlPick">浏览…</button></div>
      <p class="hint">文件会按网盘路径结构保存在该目录下；留空则保存到默认下载目录。</p>
    </div>
    <div class="opts-row">
      <label class="chk"><input type="checkbox" id="dlOw"><span>覆盖已存在的文件</span></label>
      <label class="chk"><input type="checkbox" id="dlFull"><span>保留网盘完整路径</span></label>
      <label class="chk"><input type="checkbox" id="dlMtime"><span>保留修改时间</span></label>
    </div>`;
  openModal({
    title: '下载', body, size: 'wide',
    foot: `<button class="btn" data-act="cancel">取消</button><button class="btn btn-primary" data-act="go">开始下载</button>`,
    onMount: ({ body, foot, close }) => {
      $('#dlPick', body).onclick = async () => {
        try {
          const p = await pickPath('folder', '选择下载保存目录');
          if (p.length) $('#dlSaveTo', body).value = p[0];
        } catch (e) { toast(e.message, 'error', 5000); }
      };
      $('[data-act="cancel"]', foot).onclick = close;
      $('[data-act="go"]', foot).onclick = async () => {
        const payload = {
          paths,
          saveTo: $('#dlSaveTo', body).value.trim(),
          overwrite: $('#dlOw', body).checked,
          fullPath: $('#dlFull', body).checked,
          mtime: $('#dlMtime', body).checked,
        };
        close();
        try {
          const t = await api('/download', { body: payload });
          toast('已加入下载队列：' + t.title, 'success');
          switchView('tasks');
          pollTasksOnce();
        } catch (e) { toast(e.message, 'error', 6000); }
      };
    },
  });
}

/* ---------- 上传 ---------- */
async function pickPath(mode, title) {
  const r = await api('/pick', { body: { mode, title } });
  return r.paths || [];
}

async function startUpload(mode) {
  if (state.search) { toast('请先返回原目录再上传'); return; }
  if (mode === 'folder') {
    let paths;
    try { paths = await pickPath('folder', '选择要上传的文件夹'); }
    catch (e) { toast(e.message, 'error', 6000); return; }
    if (paths.length) openUploadModal(paths, true);
  } else {
    let paths;
    try { paths = await pickPath('files', '选择要上传的文件（可多选）'); }
    catch (e) { toast(e.message, 'error', 6000); return; }
    if (paths.length) openUploadModal(paths, false);
  }
}

function openUploadModal(localPaths, isFolder) {
  const target = state.dir;
  const names = localPaths.map((p) => p.split(/[\\/]/).filter(Boolean).pop() || p);
  const listHtml = names.slice(0, 5).map((n, i) => `<div class="dl-item">${fileIcon(isFolder)}<span class="fname" title="${esc(localPaths[i])}">${esc(n)}</span></div>`).join('')
    + (names.length > 5 ? `<div class="dl-item muted"><span>… 以及其他 ${names.length - 5} 项</span></div>` : '');
  const body = `
    <p class="modal-desc">将上传 <b>${names.length}</b> 个项目到网盘目录 <b>${esc(target)}</b>：</p>
    <div class="dl-list">${listHtml}</div>
    <div class="field" style="margin-top:14px"><label>目标目录（网盘路径，可修改）</label><input id="ulTarget" type="text" value="${esc(target)}" spellcheck="false"></div>
    <div class="field"><label>同名文件处理策略</label>
      <select id="ulPolicy">
        <option value="">使用设置中的默认策略</option>
        <option value="skip">skip - 跳过已存在的文件</option>
        <option value="overwrite">overwrite - 覆盖已存在的文件</option>
        <option value="rsync">rsync - 仅大小变化时上传</option>
      </select>
    </div>
    <div class="opts-row"><label class="chk"><input type="checkbox" id="ulNoRapid"><span>跳过秒传（强制真实上传）</span></label></div>`;
  openModal({
    title: '上传', body, size: 'wide',
    foot: `<button class="btn" data-act="cancel">取消</button><button class="btn btn-primary" data-act="go">开始上传</button>`,
    onMount: ({ body, foot, close }) => {
      $('[data-act="cancel"]', foot).onclick = close;
      $('[data-act="go"]', foot).onclick = async () => {
        const payload = {
          localPaths,
          targetDir: $('#ulTarget', body).value.trim() || '/',
          policy: $('#ulPolicy', body).value,
          norapid: $('#ulNoRapid', body).checked,
        };
        close();
        try {
          const t = await api('/upload', { body: payload });
          toast('已加入上传队列：' + t.title, 'success');
          switchView('tasks');
          pollTasksOnce();
        } catch (e) { toast(e.message, 'error', 6000); }
      };
    },
  });
}

/* ---------- 移动 / 复制 ---------- */
function openCpMvModal(mode, items) {
  const isCopy = mode === 'copy';
  const paths = items.map((i) => i.path);
  const body = `
    <p class="modal-desc">将 <b>${items.length}</b> 个项目${isCopy ? '复制' : '移动到'}下面的网盘目录：</p>
    <div class="field"><label>目标目录</label><input id="cmTo" type="text" value="${esc(state.dir)}" spellcheck="false" placeholder="/目标目录"></div>
    <p class="hint">填写网盘中的绝对路径（例如 <code>/备份/2026</code>），目标目录需要已经存在。</p>`;
  openModal({
    title: isCopy ? '复制到' : '移动到', body, size: 'narrow',
    foot: `<button class="btn" data-act="cancel">取消</button><button class="btn btn-primary" data-act="go">${isCopy ? '复制' : '移动'}</button>`,
    onMount: ({ body, foot, close }) => {
      const inp = $('#cmTo', body);
      setTimeout(() => inp.focus(), 30);
      $('[data-act="cancel"]', foot).onclick = close;
      $('[data-act="go"]', foot).onclick = async () => {
        const to = inp.value.trim();
        if (!to) { inp.focus(); return; }
        close();
        try {
          await api(isCopy ? '/copy' : '/move', { body: { paths, to } });
          toast(`${isCopy ? '复制' : '移动'}成功（${items.length} 项）`, 'success');
          reloadCurrent();
        } catch (e) { toast(e.message, 'error', 6000); }
      };
    },
  });
}

/* ---------- 分享 ---------- */
function openShareModal(items) {
  const paths = items.map((i) => i.path);
  const names = items.slice(0, 3).map((i) => i.name).join('、') + (items.length > 3 ? ' 等' : '');
  const body = `
    <p class="modal-desc">分享 <b>${items.length}</b> 个项目：<b>${esc(names)}</b></p>
    <div class="field"><label>有效期</label>
      <select id="shPeriod"><option value="7">7 天</option><option value="1">1 天</option><option value="30">30 天</option><option value="0">永久有效</option></select>
    </div>
    <div class="field"><label>提取码（4 位字符，留空自动生成）</label>
      <input id="shPwd" type="text" maxlength="4" placeholder="留空自动生成" spellcheck="false" autocomplete="off">
    </div>`;
  openModal({
    title: '创建分享链接', body, size: 'narrow',
    foot: `<button class="btn" data-act="cancel">取消</button><button class="btn btn-primary" data-act="go">创建分享</button>`,
    onMount: ({ body, foot, close }) => {
      $('[data-act="cancel"]', foot).onclick = close;
      const go = $('[data-act="go"]', foot);
      go.onclick = async () => {
        const pwd = $('#shPwd', body).value.trim();
        if (pwd && pwd.length !== 4) { toast('提取码需为 4 位字符，或留空自动生成', 'error'); return; }
        go.disabled = true;
        go.textContent = '创建中…';
        try {
          const r = await api('/share', { body: { paths, pwd, period: parseInt($('#shPeriod', body).value, 10) || 0, combined: true } });
          close();
          showShareResult(r);
        } catch (e) {
          toast(e.message, 'error', 6000);
          go.disabled = false;
          go.textContent = '创建分享';
        }
      };
    },
  });
}

function showShareResult(r) {
  const text = r.pwd ? `链接: ${r.link} 提取码: ${r.pwd}` : `链接: ${r.link}`;
  const body = `
    <div class="share-ok">${ICONS.check}<span>分享创建成功</span></div>
    <div class="share-result">
      <div class="sr-line"><span class="sr-label">链接</span><span class="sr-val">${esc(r.link)}</span><button class="btn btn-sm" data-copy="${esc(r.link)}">复制</button></div>
      <div class="sr-line"><span class="sr-label">提取码</span><span class="sr-val"><span class="pwd-chip">${esc(r.pwd || '无')}</span></span>${r.pwd ? `<button class="btn btn-sm" data-copy="${esc(r.pwd)}">复制</button>` : ''}</div>
      <div class="sr-line"><span class="sr-label">带码链接</span><span class="sr-val">${esc(r.fullLink)}</span><button class="btn btn-sm" data-copy="${esc(r.fullLink)}">复制</button></div>
    </div>
    <p class="hint" style="margin-top:12px">也可以直接复制整段分享文本（已带提取码）：</p>
    <div class="share-result" style="margin-top:6px"><div class="sr-line"><span class="sr-val">${esc(text)}</span><button class="btn btn-sm" data-copy="${esc(text)}">复制整段</button></div></div>`;
  openModal({
    title: '分享成功', body, size: 'wide',
    foot: `<button class="btn btn-primary" data-act="ok">完成</button>`,
    onMount: ({ body, foot, close }) => {
      $('[data-act="ok"]', foot).onclick = close;
      body.addEventListener('click', (e) => {
        const b = e.target.closest('[data-copy]');
        if (b) copyText(b.dataset.copy);
      });
    },
  });
}

/* ---------- 分享链接：转存 / 提取下载 ---------- */
const SHARE_RE = /(?:https?:\/\/)?(?:pan|yun|a|alipay)\.baidu\.com\/(?:s\/|d\/s\/|share\/init\?surl=)[A-Za-z0-9_-]+/i;
const DEFAULT_TRANSFER_DIR = '/我的转存';

/* 从粘贴文本里提取提取码：优先 URL 查询串 ?pwd=xxxx，其次「提取码: xxxx」明文格式 */
function pwdFromURL(text) {
  let m = String(text || '').match(/[?&]pwd=([A-Za-z0-9]{4})/);
  if (m) return m[1];
  m = String(text || '').match(/提取码[:：]\s*([A-Za-z0-9]{4})/);
  return m ? m[1] : '';
}

function openTransferModal(preset = {}) {
  const target = preset.dir || DEFAULT_TRANSFER_DIR;
  const body = `
    <div class="field"><label>分享链接</label>
      <textarea id="trLink" rows="2" spellcheck="false" placeholder="https://pan.baidu.com/s/1YMBehMT6SheEuorOWllzzQ?pwd=w7vc">${esc(preset.link || '')}</textarea>
    </div>
    <div class="field"><label>提取码</label>
      <input id="trPwd" type="text" placeholder="提取码" spellcheck="false" autocomplete="off" value="${esc(preset.pwd || '')}">
    </div>
    <div class="field">
      <label>操作方式</label>
      <div class="radio-row">
        <label class="chk"><input type="radio" name="trAction" value="save" checked><span>仅转存到网盘</span></label>
        <label class="chk"><input type="radio" name="trAction" value="download"><span>转存后下载（只下载我勾选的项）</span></label>
      </div>
    </div>
    <div class="field" id="trDirField"><label>保存到网盘目录</label><input id="trDir" type="text" value="${esc(target)}" spellcheck="false"></div>
    <div class="field" id="trPickField" style="display:none">
      <label>勾选要转存的内容 <span class="tr-count" id="trPickCount">已选 0 项</span></label>
      <div class="tr-crumb" id="trCrumb"></div>
      <div class="tr-pick" id="trPick"><p class="hint">解析中…</p></div>
      <div class="tr-pick-bar">
        <button class="btn btn-sm" type="button" id="trSelAll">全选本层</button>
        <button class="btn btn-sm" type="button" id="trSelNone">清空选择</button>
        <span class="hint" style="margin-left:auto">点文件夹名可进入下一层</span>
      </div>
    </div>
    <div class="opts-row">
      <label class="chk"><input type="checkbox" id="trCollect"><span>多选时整合到一个文件夹</span></label>
    </div>
    <p class="hint">链接与 4 位提取码填齐后会自动列出分享内容（也可点「重新解析」手动刷新）；勾选后点「开始转存」。转存需要登录信息里带 <code>STOKEN</code>。</p>`;
  openModal({
    title: '分享链接', body, size: 'wide',
    foot: `<button class="btn" data-act="cancel">取消</button><button class="btn" data-act="parse">重新解析</button><button class="btn btn-primary" data-act="go" disabled>开始转存</button>`,
    onMount: ({ body, foot, close }) => {
      const linkEl = $('#trLink', body);
      const pwdEl = $('#trPwd', body);
      const dirField = $('#trDirField', body);
      const pickField = $('#trPickField', body);
      const pickEl = $('#trPick', body);
      const crumbEl = $('#trCrumb', body);
      const countEl = $('#trPickCount', body);
      const goBtn = $('[data-act="go"]', foot);
      const parseBtn = $('[data-act="parse"]', foot);
      const radios = () => [...body.querySelectorAll('input[name="trAction"]')];

      // picked：跨目录累积的勾选结果（fsid → {name, isdir}）
      const picked = new Map();
      let curDir = '/';
      let parsed = false;      // 已成功解析（链接/提取码变更后作废）
      let parsing = false;     // 解析请求进行中，避免并发重复请求
      let lastKey = '';        // 上次解析用的 link|pwd，重复输入不重复请求
      let autoTimer = null;    // 自动解析防抖定时器
      let parsedBase = '';     // 已解析的分享标识，换分享时清空旧勾选

      // baseOf 取分享短链标识（/s/xxxx 里的 xxxx），用于判断是否换了另一个分享
      const baseOf = (l) => {
        const m = String(l || '').match(/pan\.baidu\.com\/s\/([0-9A-Za-z_-]+)/);
        return m ? m[1] : '';
      };

      const syncGo = () => {
        goBtn.disabled = !(parsed && picked.size > 0);
        countEl.textContent = `已选 ${picked.size} 项`;
      };

      // 面包屑：/ 与各级子目录，点击可回跳
      const renderCrumb = () => {
        const parts = curDir.split('/').filter(Boolean);
        let acc = '';
        const segs = ['<a data-dir="/">根目录</a>'];
        parts.forEach((p) => {
          acc += '/' + p;
          segs.push(`<a data-dir="${esc(acc)}">${esc(p)}</a>`);
        });
        crumbEl.innerHTML = segs.join('<span class="sep">/</span>');
        crumbEl.querySelectorAll('a').forEach((a) => {
          a.onclick = () => loadDir(a.dataset.dir);
        });
      };

      const renderList = (entries) => {
        if (!entries.length) {
          pickEl.innerHTML = '<p class="hint">这个目录里没有文件</p>';
          return;
        }
        pickEl.innerHTML = entries.map((e) => {
          const on = picked.has(e.fsid) ? 'checked' : '';
          const icon = e.isdir ? '📁' : '📄';
          const size = e.isdir ? '' : fmtBytes(e.size || 0);
          return `<label class="tr-row" data-fsid="${e.fsid}">
            <input type="checkbox" ${on}>
            <span class="tr-ico">${icon}</span>
            <span class="tr-name${e.isdir ? ' is-dir' : ''}" data-enter="${e.isdir ? 1 : 0}" data-path="${esc(e.path || '')}">${esc(e.name)}</span>
            <span class="tr-size">${size}</span>
          </label>`;
        }).join('');

        pickEl.querySelectorAll('.tr-row').forEach((row) => {
          const fsid = Number(row.dataset.fsid);
          const entry = entries.find((x) => x.fsid === fsid);
          const cb = row.querySelector('input');
          cb.onchange = () => {
            if (cb.checked) picked.set(fsid, { name: entry.name, isdir: entry.isdir });
            else picked.delete(fsid);
            syncGo();
          };
          const nameEl = row.querySelector('.tr-name');
          if (entry.isdir) {
            // 后端个别版本不返回 path 时，用当前目录 + 文件夹名兜底，避免钻取退化成根目录
            const sub = entry.path || (curDir.replace(/\/$/, '') + '/' + entry.name);
            nameEl.onclick = () => loadDir(sub);
          }
        });
      };

      // loadDir 解析分享（首次由后端拉分享页，之后 10 分钟内复用会话）并列出某一层
      const loadDir = async (dir) => {
        const link = linkEl.value.trim();
        if (!link || parsing) return;
        parsing = true;
        pickEl.innerHTML = '<p class="hint">加载中…</p>';
        renderCrumb();
        try {
          const r = await api('/share/parse', {
            body: { link, pwd: pwdEl.value.trim(), dir },
          });
          parsed = true;
          parsedBase = baseOf(link);
          curDir = r.dir || '/';
          renderCrumb();
          renderList(r.entries || []);
          // 分享里只有一个文件时自动勾选它，省掉一次点击；用户仍可取消
          const only = (r.entries || []).length === 1 ? r.entries[0] : null;
          if (only && !only.isdir && picked.size === 0 && curDir === '/') {
            picked.set(only.fsid, { name: only.name, isdir: false });
            const cb = pickEl.querySelector('.tr-row input');
            if (cb) cb.checked = true;
          }
          syncGo();
        } catch (e) {
          parsed = false;
          // 自动解析失败不弹提示（用户可能还没输完），只在面板内说明，可点“重新解析”重试
          pickEl.innerHTML = `<p class="hint">解析失败：${esc(e.message)}</p>`;
          syncGo();
        } finally {
          parsing = false;
        }
      };

      // autoParse 自动解析：链接完整 + 提取码 4 位（或链接自带 pwd）才发请求，
      // 700ms 防抖；同 link|pwd 已解析过就不再重复请求。
      const autoParse = (immediate) => {
        if (autoTimer) clearTimeout(autoTimer);
        autoTimer = setTimeout(() => {
          const link = linkEl.value.trim();
          const pwd = pwdEl.value.trim();
          if (!baseOf(link)) return;
          if (pwd.length !== 4 && !/[?&]pwd=/.test(link)) return;
          const key = link + '|' + pwd;
          if (key === lastKey) return;
          lastKey = key;
          pickField.style.display = '';
          loadDir('/');
        }, immediate ? 0 : 700);
      };

      const syncAction = () => { dirField.style.display = ''; };
      radios().forEach((r) => r.addEventListener('change', syncAction));

      // 输入变化：提取码从链接里回填 → 判定是否换分享（换则清空旧勾选）→ 自动解析
      linkEl.addEventListener('input', () => {
        const p = pwdFromURL(linkEl.value);
        if (p && !pwdEl.value) pwdEl.value = p;
        parsed = false; lastKey = '';
        if (parsedBase && baseOf(linkEl.value) !== parsedBase) {
          picked.clear();
          pickField.style.display = 'none';
        }
        syncGo();
        autoParse(false);
      });
      pwdEl.addEventListener('input', () => {
        parsed = false; lastKey = '';
        if (pwdEl.value.trim().length === 4) syncGo();
        autoParse(false);
      });

      syncAction();
      setTimeout(() => linkEl.focus(), 30);
      // 从剪贴板 / 我的分享带链接进来时，直接开解析（无需用户再点一次）
      if (baseOf(linkEl.value)) {
        pickField.style.display = '';
        autoParse(true);
      }

      $('[data-act="cancel"]', foot).onclick = close;
      parseBtn.onclick = () => {
        lastKey = '';
        pickField.style.display = '';
        if (!baseOf(linkEl.value)) { linkEl.focus(); return; }
        loadDir('/');
      };
      $('#trSelAll', body).onclick = () => {
        pickEl.querySelectorAll('.tr-row').forEach((row) => {
          const cb = row.querySelector('input');
          if (!cb.checked) cb.click();
        });
      };
      $('#trSelNone', body).onclick = () => {
        picked.clear();
        pickEl.querySelectorAll('.tr-row input').forEach((cb) => { cb.checked = false; });
        syncGo();
      };

      goBtn.onclick = async () => {
        if (picked.size === 0) return;
        const action = radios().find((r) => r.checked).value;
        const names = [];
        const fsids = [];
        picked.forEach((v, k) => { fsids.push(k); names.push(v.name); });
        const payload = {
          link: linkEl.value.trim(),
          pwd: pwdEl.value.trim(),
          dir: $('#trDir', body).value.trim() || DEFAULT_TRANSFER_DIR,
          download: action === 'download',
          collect: $('#trCollect', body).checked,
          fsids,
          names,
        };
        close();
        try {
          const t = await api('/transfer', { body: payload });
          toast(`已加入转存队列（${fsids.length} 项）：` + t.title, 'success');
          switchView('tasks');
          pollTasksOnce();
        } catch (e) { toast(e.message, 'error', 6000); }
      };
    },
  });
}

/* ---------- 剪贴板：复制动作触发识别百度分享链接 ----------
 * 主路径：后端 Win32 监听 WM_CLIPBOARDUPDATE，经 SSE clip 事件触发 checkClipboard；
 * 兜底：startClipWatch 的低频率轮询，在监听未注册 / 事件丢失时仍能识别。 */
let clipTimer = null;
let lastClipText = '';

// checkClipboard 读一次系统剪贴板并识别分享链接；重复内容 / 无链接直接忽略。
async function checkClipboard() {
  if (!state.settings || !state.settings.clipWatch) return;
  if (document.hidden) return;
  let text = '';
  // 由后端读系统剪贴板，绕开浏览器 Clipboard API 的授权弹窗
  try { const c = await api('/clipboard'); text = c.text || ''; } catch { return; }
  // 剪贴板内容没变化（同一次复制）不重复触发；复制文件 / 普通文本匹配不到链接，自然忽略
  if (!text || text === lastClipText) return;
  lastClipText = text;
  const m = text.match(SHARE_RE);
  if (!m) return;
  const link = m[0];
  const pwd = pwdFromURL(text);
  const existing = $('#trLink');
  if (existing) {
    // 面板已打开：就地更新链接与提取码，不叠加弹窗；
    // 派发 input 事件让面板内部的“自动解析”逻辑收到新链接（直接改 value 不会触发）。
    existing.value = link;
    const pwdEl = $('#trPwd');
    if (pwdEl && !pwdEl.value) pwdEl.value = pwd;
    existing.dispatchEvent(new Event('input'));
  } else {
    openTransferModal({ link, pwd });
  }
  toast('检测到复制的百度分享链接', 'success');
}

function startClipWatch() {
  stopClipWatch();
  if (!state.settings || !state.settings.clipWatch) return;
  // 事件监听为主，轮询放宽到 5s 仅作兜底，避免高频读剪贴板空转。
  clipTimer = setInterval(checkClipboard, 5000);
}

function stopClipWatch() {
  if (clipTimer) { clearInterval(clipTimer); clipTimer = null; }
}

/* ============================================================
 * 传输任务
 * 轮询分级（P0-4）：有活动任务 900ms，空闲 3s，窗口隐藏 5s；
 * 用 setTimeout 逐轮重排，间隔随当前任务状态自适应，空闲不空转高频轮询。
 * ============================================================ */
const POLL_ACTIVE = 900;
const POLL_IDLE = 3000;
const POLL_HIDDEN = 5000;

function startTaskPolling() {
  if (state.pollTimer) return;
  scheduleTaskPoll();
}

// scheduleTaskPoll 按当前活动状态与窗口可见性安排下一次轮询
function scheduleTaskPoll() {
  if (state.pollTimer) { clearTimeout(state.pollTimer); state.pollTimer = null; }
  const active = (state.tasks || []).some((t) => t.status === 'running' || t.status === 'pending');
  let delay = active ? POLL_ACTIVE : POLL_IDLE;
  if (document.hidden) delay = POLL_HIDDEN;
  state.pollTimer = setTimeout(pollTasksOnce, delay);
}

async function pollTasksOnce() {
  // 会话化后本地令牌可缺省（Cookie 兜底），不再因无本地令牌跳过任务轮询。
  try {
    const d = await api('/tasks');
    applyTasks(d.tasks || [], d.version);
  } catch (e) { /* 程序退出后静默 */ }
  scheduleTaskPoll();
}

function applyTasks(tasks, version) {
  const myUid = state.user && state.user.uid;
  // 只展示当前登录账号发起的任务（历史记录无 uid 时保留兼容）
  const visible = tasks.filter((t) => !myUid || !t.uid || t.uid === myUid);
  const prev = {};
  state.tasks.forEach((t) => { prev[t.id] = t.status; });

  // P1-5：后端维护单调版本戳，前端只比版本号，不再每轮全量 JSON.stringify 文件明细。
  const same = version != null && version === state.tasksVersion;
  if (!same) state.tasksVersion = version;

  // 新进入完成 / 失败态时弹通知（已授权走系统通知，否则应用内 toast）
  visible.forEach((t) => {
    if (prev[t.id] && prev[t.id] !== t.status && (t.status === 'done' || t.status === 'failed')) notifyTask(t);
  });
  state.tasks = visible;
  const running = visible.filter((t) => t.status === 'running' || t.status === 'pending').length;
  const badge = $('#taskBadge');
  badge.classList.toggle('hidden', running === 0);
  badge.textContent = String(running);
  $('#taskBadge').title = running ? `${running} 个任务进行中` : '';
  // 任务汇总（F-3）：完成 / 失败 / 卡死 / 累计传输字节
  const done = visible.filter((t) => t.status === 'done').length;
  const failed = visible.filter((t) => t.status === 'failed').length;
  const stalled = visible.filter((t) => t.stalled).length;
  const bytes = visible.reduce((a, t) => a + (t.doneBytes || 0), 0);
  const statsEl = $('#taskStats');
  if (statsEl) {
    let line = `进行中 ${running} · 完成 ${done} · 失败 ${failed} · 累计传输 ${fmtBytes(bytes)}`;
    if (stalled) line += ` · ${stalled} 个疑似卡死`;
    statsEl.textContent = line;
  }
  if (same) return;
  if (state.view === 'tasks') renderTasks();
}

// 完成 / 失败通知：优先系统通知，未授权时退回应用内提示
function notifyTask(t) {
  const kindLabel = t.kind === 'upload' ? '上传' : t.kind === 'transfer' ? '转存' : '下载';
  const ok = t.status === 'done';
  const body = (t.title || '') + (t.message ? '：' + friendlyError(t.message) : '');
  if (window.Notification && Notification.permission === 'granted') {
    try { new Notification(`${kindLabel}${ok ? '完成' : '失败'}`, { body }); } catch { /* 部分环境构造失败则静默 */ }
  } else {
    toast(`${kindLabel}${ok ? '完成' : '失败'}：${t.title}`, ok ? 'success' : 'error', 5000);
  }
}

// 进入应用时尝试申请系统通知权限（浏览器会自行决定是否弹窗）
function ensureNotifyPermission() {
  if (window.Notification && Notification.permission === 'default') {
    Notification.requestPermission().catch(() => { /* 忽略拒绝 */ });
  }
}

// 后端 / 日志原始报错映射为友好文案，匹配不上则原样返回
function friendlyError(msg) {
  if (!msg) return '';
  const s = String(msg);
  const map = [
    [/登录|未登录|cookie|bdstoken|凭证|session|过期/i, '登录已失效，请重新登录账号'],
    [/超时|timeout|timed out/i, '网络连接超时，请检查网络后重试'],
    [/link|链接|url/i, '分享链接无效或已失效'],
    [/不存在|no such|路径|删除/i, '路径不存在或已被删除'],
    [/磁盘|空间不足|no space|disk/i, '本地磁盘空间不足'],
    [/权限|permission|denied|拒绝/i, '没有文件访问权限'],
    [/提取码|密码|pwd/i, '提取码错误或已过期'],
  ];
  for (const [re, txt] of map) if (re.test(s)) return txt;
  return s;
}

function renderTasks() {
  const box = $('#taskList');
  const top = box.scrollTop;
  const list = state.tasks;
  if (!list.length) {
    box.innerHTML = `<div class="task-empty">${ICONS.inbox}<div>还没有传输任务</div><div class="hint" style="margin-top:4px">在「文件」页选择文件后点击下载 / 上传 / 转存，就能在这里看到实时进度</div></div>`;
    return;
  }
  box.innerHTML = list.map(renderTaskCard).join('');
  box.scrollTop = top;
}

function renderTaskCard(t) {
  const icon = t.kind === 'upload' ? ICONS.upload : t.kind === 'transfer' ? ICONS.transfer : ICONS.download;
  const pct = t.status === 'done' ? 100 : Math.min(100, Math.max(0, t.percent || 0));
  const pctText = (t.status === 'done' ? 100 : pct).toFixed(pct >= 99.95 || pct === 0 ? 0 : 1);

  let filesHtml = '';
  if (t.files && t.files.length) {
    filesHtml = `<div class="task-files">${t.files.map((f) => {
      // 任务被手动取消时，子进程里正在传输的文件会被标记为 failed，这里按“已取消”展示
      const canceled = t.status === 'canceled' && f.state === 'failed';
      const fst = canceled ? 'canceled' : f.state;
      let info;
      if (fst === 'running') info = `${f.done || ''}/${f.total || ''} · ${f.speed || ''}/s${f.left ? ' · 剩 ' + f.left : ''}`;
      else if (fst === 'done') info = '完成';
      else if (fst === 'skipped') info = '已跳过';
      else if (fst === 'canceled') info = '已取消';
      else if (fst === 'failed') info = '失败';
      else info = '等待中';
      const full = f.name || ('#' + f.id);
      const base = full.split('/').filter(Boolean).pop() || full;
      return `<div class="tfile ${fst === 'running' ? '' : fst}">
          <div class="bar tmini"><i style="width:${Math.min(100, f.percent || 0)}%"></i></div>
          <span class="tname" title="${esc(full)}">${esc(base)}</span>
          <span class="tinfo">${esc(info)}</span>
        </div>`;
    }).join('')}</div>`;
  }

  let logsHtml = '';
  if (t.logs && t.logs.length) {
    const shown = t.logs.slice(-300);
    logsHtml = `<details class="task-logs" data-logs="${t.id}" ${state.tasksOpen.has(t.id) ? 'open' : ''}>
        <summary>运行日志（共 ${t.logs.length} 行）</summary>
        <pre>${esc(shown.join('\n'))}</pre>
      </details>`;
  }

  const pending = t.status === 'pending';
  const meta = [`<span class="pct">${pctText}%</span>`, `<span>已用 ${fmtDur(t.elapsed)}</span>`];
  if (pending) meta.push(`<span class="msg">排队中，等待并发名额</span>`);
  if (t.message) meta.push(`<span class="msg">${esc(friendlyError(t.message))}</span>`);

  const actionable = t.status === 'running' || pending;
  const retryable = ['failed', 'canceled', 'interrupted'].includes(t.status);
  // 仅已完成的下载任务提供「打开目录」，打开其本地保存文件夹
  const canOpenDir = t.kind === 'download' && t.status === 'done' && !!t.localDir;
  let actions = '';
  if (actionable) {
    actions = `<button class="btn btn-sm btn-danger-ghost" data-task-cancel="${t.id}">取消</button>`;
  } else {
    if (retryable) actions += `<button class="btn btn-sm" data-task-retry="${t.id}">重试</button>`;
    if (canOpenDir) actions += `<button class="btn btn-sm" data-task-opendir="${t.id}">打开目录</button>`;
    actions += `<button class="btn btn-sm" data-task-remove="${t.id}">移除</button>`;
  }

  return `<div class="task-card st-${t.status} kind-${t.kind}">
    <div class="task-head">
      <div class="task-icon">${icon}</div>
      <div class="task-main">
        <div class="task-title-row"><span class="task-title" title="${esc(t.title)}">${esc(t.title)}</span><span class="pill ${t.status}">${STATUS_LABEL[t.status] || esc(t.status)}</span>${t.stalled ? '<span class="pill stalled">疑似卡死</span>' : ''}</div>
        <div class="task-detail">${esc(t.detail || '')}</div>
        <div class="bar"><i style="width:${pct}%"></i></div>
        <div class="task-meta">${meta.join('')}</div>
        ${filesHtml}
        ${logsHtml}
        <div class="task-cmd" title="实际执行的命令行">$ ${esc(t.command || '')}</div>
      </div>
      <div class="task-actions">${actions}</div>
    </div>
  </div>`;
}

async function onTaskListClick(e) {
  const retryBtn = e.target.closest('[data-task-retry]');
  if (retryBtn) {
    const id = retryBtn.dataset.taskRetry;
    retryBtn.disabled = true;
    try {
      await api('/task/retry', { body: { id } });
      toast('已重新发起任务', 'success');
    } catch (err) { toast(err.message, 'error', 5000); retryBtn.disabled = false; }
    pollTasksOnce();
    return;
  }
  const cancelBtn = e.target.closest('[data-task-cancel]');
  if (cancelBtn) {
    const id = cancelBtn.dataset.taskCancel;
    cancelBtn.disabled = true;
    try {
      await api('/task/cancel', { body: { id } });
      toast('已取消任务', 'success');
    } catch (err) { toast(err.message, 'error', 5000); cancelBtn.disabled = false; }
    pollTasksOnce();
    return;
  }
  const openDirBtn = e.target.closest('[data-task-opendir]');
  if (openDirBtn) {
    const t = state.tasks.find((x) => String(x.id) === openDirBtn.dataset.taskOpendir);
    if (t && t.localDir) {
      try { await api('/openpath', { body: { path: t.localDir } }); }
      catch (err) { toast(err.message, 'error', 5000); }
    }
    return;
  }
  const removeBtn = e.target.closest('[data-task-remove]');
  if (removeBtn) {
    try {
      const d = await api('/task/clear', { body: { id: removeBtn.dataset.taskRemove } });
      applyTasks(d.tasks || []);
      state.tasksVersion = 0;
      renderTasks();
    } catch (err) { toast(err.message, 'error', 5000); }
  }
}

async function clearFinishedTasks() {
  try {
    const d = await api('/task/clear', { body: { id: '' } });
    applyTasks(d.tasks || []);
    state.tasksVersion = 0;
    renderTasks();
    toast('已清除结束的任务', 'success', 1800);
  } catch (e) { toast(e.message, 'error', 5000); }
}

// 暂停全部：取消所有运行中 / 排队中的任务（F-2）
async function cancelAllTasks() {
  try {
    await api('/task/cancel-all', { body: {} });
    state.tasksVersion = 0;
    await pollTasksOnce();
    toast('已暂停全部任务', 'success', 1800);
  } catch (e) { toast(e.message, 'error', 5000); }
}

// 重试全部失败 / 取消 / 中断的任务（F-2）
async function retryAllTasks() {
  try {
    await api('/task/retry-all', { body: {} });
    state.tasksVersion = 0;
    await pollTasksOnce();
    toast('已重新发起失败任务', 'success', 1800);
  } catch (e) { toast(e.message, 'error', 5000); }
}

/* ============================================================
 * 我的分享
 * ============================================================ */
async function loadShares(page) {
  state.sharePage = page || 1;
  state.shareSelected.clear();
  $('#sharePageNum').textContent = `第 ${state.sharePage} 页`;
  const st = $('#shareState');
  $('#shareTbody').innerHTML = '';
  st.classList.remove('hidden', 'error');
  st.innerHTML = '<div class="spinner"></div>';
  try {
    const d = await api('/sharelist?page=' + state.sharePage);
    state.shareItems = d.items || [];
    hideState('shareState');
    if (!state.shareItems.length) {
      showState('shareState', state.sharePage > 1 ? '这一页没有更多分享了' : '还没有分享记录，在「文件」页选择文件后点击「分享」即可创建');
      $('#sharePrev').disabled = state.sharePage <= 1;
      $('#shareNext').disabled = true;
      syncShareCheckAll();
      return;
    }
    $('#shareTbody').innerHTML = state.shareItems.map((s, idx) => {
      const full = s.pwd ? `${s.link}?pwd=${s.pwd}` : s.link;
      const sid = String(s.shareId);
      const checked = state.shareSelected.has(sid);
      return `<tr data-idx="${idx}">
        <td><input type="checkbox" data-share-check="${sid}" ${checked ? 'checked' : ''}></td>
        <td><span class="link-text" title="${esc(s.link)}">${esc(s.link)}</span></td>
        <td>${s.pwd ? `<span class="pwd-chip">${esc(s.pwd)}</span>` : '-'}</td>
        <td title="${esc(s.path || '')}">${esc(s.path || '')}</td>
        <td>${esc(s.valid || '')}${s.expired ? ' <span class="pill failed">已失效</span>' : ''}</td>
        <td class="num">${s.views}</td>
        <td class="col-ops"><div class="row-ops">
          <button data-share-copy="${esc(full)}">复制链接</button>${s.expired ? '' : `<button class="op-del" data-share-cancel="${sid}">取消分享</button>`}
        </div></td>
      </tr>`;
    }).join('');
    $('#sharePrev').disabled = state.sharePage <= 1;
    $('#shareNext').disabled = false;
    syncShareCheckAll();
  } catch (e) {
    hideState('shareState');
    showState('shareState', e.message, true);
    $('#shareNext').disabled = true;
  }
}

function syncShareCheckAll() {
  const boxes = $$('[data-share-check]');
  const all = boxes.length > 0 && boxes.every((b) => b.checked);
  const allEl = $('#shareCheckAll');
  if (allEl) allEl.checked = all;
}

function toggleShareCheckAll(checked) {
  state.shareSelected.clear();
  $$('[data-share-check]').forEach((b) => {
    b.checked = checked;
    if (checked) state.shareSelected.add(b.dataset.shareCheck);
  });
  syncShareCheckAll();
}

async function cancelSharesBatch() {
  if (!state.shareSelected.size) { toast('请先勾选要取消的分享'); return; }
  const yes = await confirmDialog({
    title: '批量取消分享',
    html: `确定取消选中的 <b>${state.shareSelected.size}</b> 条分享吗？<br><span class="hint">取消后该链接和提取码将立即失效。</span>`,
    okText: '取消分享', danger: true,
  });
  if (!yes) return;
  try {
    await api('/sharecancel', { body: { ids: [...state.shareSelected] } });
    toast('已取消选中分享', 'success');
    loadShares(state.sharePage);
  } catch (err) { toast(err.message, 'error', 6000); }
}

async function onShareTbodyClick(e) {
  const checkBox = e.target.closest('[data-share-check]');
  if (checkBox) {
    const sid = checkBox.dataset.shareCheck;
    if (checkBox.checked) state.shareSelected.add(sid); else state.shareSelected.delete(sid);
    syncShareCheckAll();
    return;
  }
  const copyBtn = e.target.closest('[data-share-copy]');
  if (copyBtn) { copyText(copyBtn.dataset.shareCopy); return; }
  const cancelBtn = e.target.closest('[data-share-cancel]');
  if (cancelBtn) {
    const id = cancelBtn.dataset.shareCancel;
    const row = cancelBtn.closest('tr');
    const idx = row ? Number(row.dataset.idx) : -1;
    const item = state.shareItems[idx] || {};
    const yes = await confirmDialog({
      title: '取消分享',
      html: `确定取消分享 <b>${esc(item.path || item.link || '')}</b> 吗？<br><span class="hint">取消后该链接和提取码将立即失效。</span>`,
      okText: '取消分享', danger: true,
    });
    if (!yes) return;
    try {
      await api('/sharecancel', { body: { ids: [String(id)] } });
      toast('已取消分享', 'success');
      loadShares(state.sharePage);
    } catch (err) { toast(err.message, 'error', 6000); }
  }
}

/* ============================================================
 * 离线下载
 * ============================================================ */
async function loadOffline() {
  const tbody = $('#offlineTbody');
  const st = $('#offlineState');
  tbody.innerHTML = '';
  st.classList.remove('hidden', 'error');
  st.innerHTML = '<div class="spinner"></div>';
  try {
    const d = await api('/offline/list');
    state.offlineItems = d.items || [];
    hideState('offlineState');
    if (!state.offlineItems.length) {
      showState('offlineState', '还没有离线下载任务，点「添加任务」提交 HTTP / 磁力链 / 电驴资源');
      return;
    }
    tbody.innerHTML = state.offlineItems.map((t, idx) => {
      const sizeText = t.fileSize > 0 ? `${fmtBytes(t.finishedSize)}/${fmtBytes(t.fileSize)}` : '-';
      const statusCls = t.status === 0 ? 'done' : t.status === 1 ? '' : 'failed';
      return `<tr data-idx="${idx}">
        <td><div class="name-cell">${fileIcon(false)}<div class="fname-wrap"><span class="fname" title="${esc(t.taskName || '')}">${esc(t.taskName || '(未命名)')}</span></div></div></td>
        <td><span class="link-text" title="${esc(t.sourceUrl || '')}">${esc(t.sourceUrl || '')}</span></td>
        <td>${esc(t.savePath || '')}</td>
        <td><span class="pill ${statusCls}">${esc(t.statusText || '')}</span></td>
        <td class="num">${sizeText}</td>
        <td class="col-ops"><div class="row-ops">
          ${t.status === 1 ? `<button data-offline-cancel="${t.taskId}">取消</button>` : ''}
          <button class="op-del" data-offline-delete="${t.taskId}">删除记录</button>
        </div></td>
      </tr>`;
    }).join('');
  } catch (e) {
    hideState('offlineState');
    showState('offlineState', e.message, true);
  }
}

function openOfflineAddModal() {
  const body = `
    <p class="modal-desc">每行一个资源地址，支持 http/https/ftp/磁力链/电驴；下载完成后保存在指定网盘目录。</p>
    <div class="field"><label>资源地址（每行一个）</label><textarea id="odUrls" rows="4" spellcheck="false" placeholder="https://example.com/file.zip&#10;magnet:?xt=urn:btih:..."></textarea></div>
    <div class="field"><label>保存目录（网盘路径）</label><input id="odDir" type="text" value="/" spellcheck="false"></div>`;
  openModal({
    title: '添加离线下载', body, size: 'wide',
    foot: `<button class="btn" data-act="cancel">取消</button><button class="btn btn-primary" data-act="go">开始下载</button>`,
    onMount: ({ body, foot, close }) => {
      $('[data-act="cancel"]', foot).onclick = close;
      $('[data-act="go"]', foot).onclick = async () => {
        const urls = $('#odUrls', body).value.split(/\r?\n/).map((s) => s.trim()).filter(Boolean);
        const dir = $('#odDir', body).value.trim() || '/';
        if (!urls.length) { toast('请填写资源地址'); return; }
        close();
        try {
          const r = await api('/offline/add', { body: { urls, dir } });
          const errs = (r.errors || []).filter(Boolean);
          toast(`已提交 ${r.added.length} 个离线任务` + (errs.length ? `，${errs.length} 个失败` : ''), errs.length ? 'error' : 'success', 5000);
          loadOffline();
        } catch (err) { toast(err.message, 'error', 6000); }
      };
    },
  });
}

async function offlineAction(kind, id) {
  const ep = kind === 'cancel' ? '/offline/cancel' : '/offline/delete';
  try {
    await api(ep, { body: { ids: [String(id)] } });
    toast(kind === 'cancel' ? '已取消离线任务' : '已删除记录', 'success');
    loadOffline();
  } catch (err) { toast(err.message, 'error', 6000); }
}

/* ============================================================
 * 回收站
 * ============================================================ */
async function loadRecycle(page) {
  state.recyclePage = page || 1;
  state.recycleSelected.clear();
  $('#recyclePageNum').textContent = `第 ${state.recyclePage} 页`;
  const st = $('#recycleState');
  $('#recycleTbody').innerHTML = '';
  st.classList.remove('hidden', 'error');
  st.innerHTML = '<div class="spinner"></div>';
  try {
    const d = await api('/recycle/list?page=' + state.recyclePage);
    state.recycleItems = d.items || [];
    hideState('recycleState');
    if (!state.recycleItems.length) {
      showState('recycleState', state.recyclePage > 1 ? '这一页没有更多内容了' : '回收站是空的');
      $('#recyclePrev').disabled = state.recyclePage <= 1;
      $('#recycleNext').disabled = true;
      updateRecycleButtons();
      return;
    }
    $('#recycleTbody').innerHTML = state.recycleItems.map((f, i) => `<tr data-idx="${i}">
      <td class="col-check"><input type="checkbox" data-rcheck></td>
      <td><div class="name-cell">${fileIcon(f.isDir)}<span class="fname" title="${esc(f.name)}">${esc(f.name)}</span></div></td>
      <td title="${esc(f.path || '')}">${esc(f.path || '')}</td>
      <td class="col-size num">${esc(f.sizeText || '-')}</td>
      <td class="col-time">${esc(f.mtimeText || '')}</td>
      <td>${esc(f.leftText || '-')}</td>
      <td class="col-ops"><div class="row-ops"><button data-rrestore="${f.fsId}">还原</button><button class="op-del" data-rdel="${f.fsId}">彻底删除</button></div></td>
    </tr>`).join('');
    $('#recyclePrev').disabled = state.recyclePage <= 1;
    $('#recycleNext').disabled = false;
    updateRecycleButtons();
    $('#recycleCheckAll').checked = false;
    $('#recycleCheckAll').indeterminate = false;
  } catch (e) {
    hideState('recycleState');
    showState('recycleState', e.message, true);
    $('#recycleNext').disabled = true;
    updateRecycleButtons();
  }
}

function selectedRecycleIDs() {
  return state.recycleItems.filter((f) => state.recycleSelected.has(f.fsId)).map((f) => String(f.fsId));
}

function updateRecycleButtons() {
  const n = state.recycleSelected.size;
  $('#btnRecycleRestore').disabled = n === 0;
  $('#btnRecycleDelete').disabled = n === 0;
  $('#btnRecycleClear').disabled = state.recycleItems.length === 0;
}

async function recycleOp(kind, ids) {
  const idList = ids.map(String);
  try {
    if (kind === 'restore') {
      const r = await api('/recycle/restore', { body: { ids: idList } });
      toast(`已还原 ${r.restored} 项`, 'success');
    } else if (kind === 'delete') {
      await api('/recycle/delete', { body: { ids: idList } });
      toast(`已彻底删除 ${idList.length} 项`, 'success');
    } else if (kind === 'clear') {
      const r = await api('/recycle/clear', { body: { confirm: true } });
      toast(`回收站已清空（${r.cleared} 项）`, 'success');
    }
  } catch (e) { toast(e.message, 'error', 6000); }
  loadRecycle(kind === 'clear' ? 1 : state.recyclePage);
}

/* ============================================================
 * 设置
 * ============================================================ */
async function loadSettings() {
  try {
    const c = await api('/config');
    state.settings = c;
    $('#setSaveDir').value = c.saveDir || '';
    $('#setMaxParallel').value = c.maxParallel;
    $('#setMaxDownloadLoad').value = c.maxDownloadLoad;
    $('#setMaxDownloadRate').value = c.maxDownloadRateKB;
    $('#setCacheSize').value = c.cacheSize;
    $('#setMaxUploadParallel').value = c.maxUploadParallel;
    $('#setMaxUploadLoad').value = c.maxUploadLoad;
    $('#setMaxTransferLoad').value = c.maxTransferLoad;
    $('#setMaxUploadRate').value = c.maxUploadRateKB;
    $('#setUPolicy').value = c.uPolicy;
    $('#setNoCheck').checked = !!c.noCheck;
    $('#setIgnoreIllegal').checked = !!c.ignoreIllegal;
    $('#setProxy').value = c.proxy || '';
    $('#setClipWatch').checked = !!c.clipWatch;
    $('#setAutoRetry').value = String(c.guiAutoRetry || 0);
    $('#setIdleExit').value = String(c.guiIdleExit || 0);
    setActiveThemeCard(c.guiTheme || 'system');
    $('#cfgPath').textContent = '配置文件目录：' + (c.configDir || '');
    startClipWatch();
  } catch (e) { toast(e.message, 'error', 5000); }
}

async function saveSettings(e) {
  e.preventDefault();
  const numOrNull = (id) => {
    const v = parseInt($(id).value, 10);
    return Number.isFinite(v) ? v : null;
  };
  const payload = {
    saveDir: $('#setSaveDir').value.trim(),
    maxParallel: numOrNull('#setMaxParallel'),
    maxDownloadLoad: numOrNull('#setMaxDownloadLoad'),
    maxDownloadRateKB: numOrNull('#setMaxDownloadRate'),
    cacheSize: numOrNull('#setCacheSize'),
    maxUploadParallel: numOrNull('#setMaxUploadParallel'),
    maxUploadLoad: numOrNull('#setMaxUploadLoad'),
    maxTransferLoad: numOrNull('#setMaxTransferLoad'),
    maxUploadRateKB: numOrNull('#setMaxUploadRate'),
    uPolicy: $('#setUPolicy').value,
    noCheck: $('#setNoCheck').checked,
    ignoreIllegal: $('#setIgnoreIllegal').checked,
    proxy: $('#setProxy').value.trim(),
    clipWatch: $('#setClipWatch').checked,
    guiTheme: activeThemeCard(),
    guiAutoRetry: parseInt($('#setAutoRetry').value, 10) || 0,
    guiIdleExit: parseInt($('#setIdleExit').value, 10) || 0,
  };
  const btn = $('#btnSaveSettings');
  btn.disabled = true;
  try {
    const c = await api('/config', { body: payload });
    state.settings = c;
    applyTheme(c.guiTheme);
    startClipWatch();
    toast('设置已保存', 'success');
    $('#cfgPath').textContent = '配置文件目录：' + (c.configDir || '');
  } catch (err) {
    toast(err.message, 'error', 6000);
  } finally {
    btn.disabled = false;
  }
}

/* ============================================================
 * 事件绑定
 * ============================================================ */
function bindUI() {
  /* 侧边导航（含底部设置按钮，事件委托到整个侧栏） */
  $('.sidebar').addEventListener('click', (e) => {
    const btn = e.target.closest('.nav-item');
    if (!btn) return;
    // 「提取链接」是动作项：直接打开转存/提取弹窗，不切换视图
    if (btn.dataset.view === 'import') { openTransferModal(); return; }
    switchView(btn.dataset.view);
  });

  /* 顶栏 */
  $('#btnRefresh').onclick = refreshCurrent;
  $('#accountChip').onclick = (e) => { e.stopPropagation(); toggleAccountMenu(false); };
  $('#accountMenu').addEventListener('click', onAccountMenuClick);
  document.addEventListener('click', (e) => {
    if (!e.target.closest('#accountWrap')) $('#accountMenu').classList.add('hidden');
  });

  /* 退出程序 */
  $('#btnQuit').onclick = async () => {
    const running = state.tasks.filter((t) => t.status === 'running').length;
    const html = running
      ? `当前有 <b>${running}</b> 个传输任务正在运行，退出程序会同时终止它们。<br>确定要退出吗？`
      : '确定退出 BaiduPCS-X2 吗？退出后后台服务也会一并关闭（托盘常驻时可从托盘「退出程序」结束）。';
    const yes = await confirmDialog({ title: '退出程序', html, okText: '退出', danger: true });
    if (!yes) return;
    try { await api('/quit'); } catch (e) { /* 忽略 */ }
    if (state.es) { try { state.es.close(); } catch (e) { /* */ } }
    document.body.innerHTML = '<div style="height:100vh;display:flex;flex-direction:column;align-items:center;justify-content:center;gap:12px;background:#0b1324;color:#cbd5e1;font-size:15px"><div style="font-size:22px;font-weight:700;color:#fff">BaiduPCS-X2 已退出</div><div>现在可以关闭此窗口了</div></div>';
    setTimeout(() => { try { window.close(); } catch (e) { /* */ } }, 500);
  };

  /* 登录 */
  $$('.ltab').forEach((b) => {
    b.onclick = () => {
      state.loginTab = b.dataset.ltab;
      $$('.ltab').forEach((x) => x.classList.toggle('active', x === b));
      $('#lpane-cookies').classList.toggle('hidden', state.loginTab !== 'cookies');
      $('#lpane-bduss').classList.toggle('hidden', state.loginTab !== 'bduss');
      loginError('');
    };
  });
  $('#loginForm').addEventListener('submit', doLogin);
  $('#btnAutoLogin').onclick = startAutoLogin;
  $('#btnAutoCancel').onclick = cancelAutoLogin;
  $('#loginClose').onclick = () => { if (state.loggedIn) $('#loginMask').classList.add('hidden'); };

  /* 文件页：导航 */
  $('#btnBack').onclick = () => {
    if (state.search) { exitSearch(); return; }
    if (state.histIdx > 0) {
      state.histIdx--;
      loadDir(state.history[state.histIdx], { push: false });
    }
  };
  $('#btnForward').onclick = () => {
    if (state.search || state.histIdx >= state.history.length - 1) return;
    state.histIdx++;
    loadDir(state.history[state.histIdx], { push: false });
  };
  $('#btnUp').onclick = () => {
    if (state.search) { exitSearch(); return; }
    if (state.dir !== '/') loadDir(pathDir(state.dir));
  };
  $('#crumbs').addEventListener('click', (e) => {
    const b = e.target.closest('.crumb');
    if (b && b.dataset.dir && !state.search) loadDir(b.dataset.dir);
  });

  /* 文件页：搜索 */
  $('#btnSearch').onclick = doSearchFromInput;
  $('#searchInput').addEventListener('keydown', (e) => { if (e.key === 'Enter') { e.preventDefault(); doSearchFromInput(); } });
  $('#searchRecursive').addEventListener('change', () => { if (state.search) doSearchFromInput(); });

  /* 文件页：排序 */
  $$('#fileTable th.sortable').forEach((th) => {
    th.onclick = () => {
      if (state.search) return;
      const by = th.dataset.sort;
      if (state.sortBy === by) state.sortOrder = state.sortOrder === 'asc' ? 'desc' : 'asc';
      else { state.sortBy = by; state.sortOrder = by === 'name' ? 'asc' : 'desc'; }
      loadDir(state.dir, { push: false });
    };
  });

  /* 文件页：全选 */
  $('#checkAll').addEventListener('change', (e) => {
    const on = e.target.checked;
    const list = currentList();
    state.selected.clear();
    if (on) list.forEach((f) => state.selected.add(f.path));
    renderFiles();
  });

  /* 文件页：表格 / 图标卡片共用一套交互委托（挂在容器上，兼容两种视图） */
  const listHost = $('#tableWrap');
  const rowOf = (el) => el.closest('[data-path]');
  listHost.addEventListener('click', (e) => {
    const tr = rowOf(e.target);
    if (!tr) return;
    const rop = e.target.closest('[data-rop]');
    if (rop) {
      e.stopPropagation();
      const item = findEntry(tr.dataset.path);
      if (item) onRowOp(rop.dataset.rop, item);
      return;
    }
    if (e.target.closest('.col-check')) return;
    const p = tr.dataset.path;
    if (!state.selected.has(p)) {
      state.selected.add(p);
      tr.classList.add('selected');
      const cb = tr.querySelector('[data-check]');
      if (cb) cb.checked = true;
      updateSelUI();
      syncCheckAll();
    }
  });
  listHost.addEventListener('change', (e) => {
    if (!e.target.matches('[data-check]')) return;
    const tr = rowOf(e.target);
    const p = tr.dataset.path;
    if (e.target.checked) state.selected.add(p); else state.selected.delete(p);
    tr.classList.toggle('selected', e.target.checked);
    updateSelUI();
    syncCheckAll();
  });
  listHost.addEventListener('dblclick', (e) => {
    if (e.target.closest('[data-rop]') || e.target.closest('.col-check')) return;
    const tr = rowOf(e.target);
    if (tr && tr.dataset.dir === '1') enterDir(tr.dataset.path);
  });
  listHost.addEventListener('contextmenu', (e) => {
    e.preventDefault();
    e.stopPropagation();
    const tr = rowOf(e.target);
    if (!tr) { fileCtxMenu(e, null); return; }
    const item = findEntry(tr.dataset.path);
    if (!item) return;
    // 右键等同于先选中该项
    if (!state.selected.has(item.path)) {
      state.selected.add(item.path);
      tr.classList.add('selected');
      const cb = tr.querySelector('[data-check]');
      if (cb) cb.checked = true;
      updateSelUI();
      syncCheckAll();
    }
    fileCtxMenu(e, item);
  });

  /* 视图切换：列表 / 图标卡片，选择持久化到 localStorage */
  $('#viewSwitch').addEventListener('click', (e) => {
    const b = e.target.closest('[data-fileview]');
    if (b) setFileView(b.dataset.fileview);
  });

  /* 全局：关闭右键菜单；输入框保留浏览器原生菜单（复制/粘贴） */
  document.addEventListener('contextmenu', (e) => {
    if (e.target.closest('input, textarea, [contenteditable="true"]')) return;
    if (!e.target.closest('#tableWrap')) e.preventDefault();
  });
  document.addEventListener('click', closeCtxMenu);
  document.addEventListener('keydown', (e) => {
    if (e.key === 'Escape') { closeCtxMenu(); return; }
    // F5 / Ctrl+R 刷新当前页
    if (e.key === 'F5' || ((e.ctrlKey || e.metaKey) && e.key.toLowerCase() === 'r')) {
      e.preventDefault(); refreshCurrent(); return;
    }
    // Ctrl+K 聚焦搜索框
    if ((e.ctrlKey || e.metaKey) && e.key.toLowerCase() === 'k') {
      e.preventDefault();
      const si = $('#searchInput');
      if (si) { si.focus(); si.select(); }
    }
  });
  window.addEventListener('scroll', closeCtxMenu, true);
  window.addEventListener('resize', closeCtxMenu);

  /* 文件页：工具按钮 */
  $('#btnUploadFiles').onclick = () => startUpload('files');
  $('#btnUploadFolder').onclick = () => startUpload('folder');
  $('#btnMkdir').onclick = doMkdir;
  $('#btnTransfer').onclick = () => openTransferModal();
  $$('[data-selact]').forEach((b) => { b.onclick = () => onSelAction(b.dataset.selact); });

  /* 任务页 */
  $('#taskList').addEventListener('click', onTaskListClick);
  $('#taskList').addEventListener('toggle', (e) => {
    const d = e.target;
    if (d && d.matches && d.matches('details[data-logs]')) {
      if (d.open) state.tasksOpen.add(d.dataset.logs); else state.tasksOpen.delete(d.dataset.logs);
    }
  }, true);
  $('#btnClearTasks').onclick = clearFinishedTasks;
  $('#btnCancelAll').onclick = cancelAllTasks;
  $('#btnRetryAll').onclick = retryAllTasks;

  /* 分享页 */
  $('#sharePrev').onclick = () => { if (state.sharePage > 1) loadShares(state.sharePage - 1); };
  $('#shareNext').onclick = () => loadShares(state.sharePage + 1);
  $('#shareTbody').addEventListener('click', onShareTbodyClick);
  $('#shareCheckAll').onchange = (e) => toggleShareCheckAll(e.target.checked);
  $('#btnShareCancelBatch').onclick = cancelSharesBatch;

  /* 离线下载 */
  $('#btnOfflineRefresh').onclick = loadOffline;
  $('#btnOfflineAdd').onclick = openOfflineAddModal;
  $('#offlineTbody').addEventListener('click', (e) => {
    const cancelBtn = e.target.closest('[data-offline-cancel]');
    if (cancelBtn) { offlineAction('cancel', cancelBtn.dataset.offlineCancel); return; }
    const delBtn = e.target.closest('[data-offline-delete]');
    if (delBtn) { offlineAction('delete', delBtn.dataset.offlineDelete); }
  });

  /* 回收站 */
  $('#recyclePrev').onclick = () => { if (state.recyclePage > 1) loadRecycle(state.recyclePage - 1); };
  $('#recycleNext').onclick = () => loadRecycle(state.recyclePage + 1);
  $('#recycleTbody').addEventListener('change', (e) => {
    if (!e.target.matches('[data-rcheck]')) return;
    const tr = e.target.closest('tr');
    const item = state.recycleItems[Number(tr.dataset.idx)];
    if (!item) return;
    if (e.target.checked) state.recycleSelected.add(item.fsId); else state.recycleSelected.delete(item.fsId);
    tr.classList.toggle('selected', e.target.checked);
    const n = state.recycleSelected.size;
    const cb = $('#recycleCheckAll');
    cb.checked = state.recycleItems.length > 0 && n === state.recycleItems.length;
    cb.indeterminate = n > 0 && n < state.recycleItems.length;
    updateRecycleButtons();
  });
  $('#recycleTbody').addEventListener('click', async (e) => {
    const restoreBtn = e.target.closest('[data-rrestore]');
    if (restoreBtn) {
      recycleOp('restore', [restoreBtn.dataset.rrestore]);
      return;
    }
    const delBtn = e.target.closest('[data-rdel]');
    if (delBtn) {
      const yes = await confirmDialog({ title: '彻底删除', html: '彻底删除后文件<b>无法恢复</b>，确定继续吗？', okText: '彻底删除', danger: true });
      if (yes) recycleOp('delete', [delBtn.dataset.rdel]);
      return;
    }
    if (e.target.closest('.col-check')) return;
    const tr = e.target.closest('tr');
    if (!tr) return;
    const cb = tr.querySelector('[data-rcheck]');
    if (cb) { cb.checked = !cb.checked; cb.dispatchEvent(new Event('change', { bubbles: true })); }
  });
  $('#recycleCheckAll').addEventListener('change', (e) => {
    state.recycleSelected.clear();
    if (e.target.checked) state.recycleItems.forEach((f) => state.recycleSelected.add(f.fsId));
    $$('#recycleTbody [data-rcheck]').forEach((cb) => {
      cb.checked = e.target.checked;
      const tr = cb.closest('tr');
      if (tr) tr.classList.toggle('selected', e.target.checked);
    });
    updateRecycleButtons();
  });
  $('#btnRecycleRestore').onclick = () => {
    const ids = selectedRecycleIDs();
    if (ids.length) recycleOp('restore', ids);
  };
  $('#btnRecycleDelete').onclick = async () => {
    const ids = selectedRecycleIDs();
    if (!ids.length) return;
    const yes = await confirmDialog({ title: '彻底删除', html: `确定彻底删除选中的 <b>${ids.length}</b> 项吗？<br><span class="hint">彻底删除后无法恢复。</span>`, okText: '彻底删除', danger: true });
    if (yes) recycleOp('delete', ids);
  };
  $('#btnRecycleClear').onclick = async () => {
    const yes = await confirmDialog({ title: '清空回收站', html: `确定清空回收站吗？其中所有文件都将被<b>彻底删除且无法恢复</b>。`, okText: '清空', danger: true });
    if (yes) recycleOp('clear', []);
  };

  /* 设置页 */
  $('#settingsForm').addEventListener('submit', saveSettings);
  // 主题卡片：点击即时预览（最终以点「保存设置」写回配置为准）
  $('#themeCards').addEventListener('click', (e) => {
    const card = e.target.closest('.theme-card');
    if (!card) return;
    setActiveThemeCard(card.dataset.theme);
    applyTheme(card.dataset.theme);
  });
  $('#btnPickSaveDir').onclick = async () => {
    try {
      const p = await pickPath('folder', '选择默认下载保存目录');
      if (p.length) $('#setSaveDir').value = p[0];
    } catch (e) { toast(e.message, 'error', 5000); }
  };
  $('#btnOpenSaveDir').onclick = async () => {
    try { await api('/openpath', { body: { path: $('#setSaveDir').value.trim() } }); }
    catch (e) { toast(e.message, 'error', 5000); }
  };
  $('#btnOpenLogDir').onclick = async () => {
    try { await api('/openlogdir'); }
    catch (e) { toast(e.message, 'error', 5000); }
  };

  /* 配置 / 历史 导出导入与暂存清理（F-8 / F-6） */
  $('#btnExportConfig').onclick = async () => {
    try {
      const d = await api('/config/export');
      const blob = new Blob([JSON.stringify(d, null, 2)], { type: 'application/json' });
      const a = document.createElement('a');
      a.href = URL.createObjectURL(blob);
      a.download = 'BaiduPCS-X2-配置备份.json';
      document.body.appendChild(a);
      a.click();
      a.remove();
      URL.revokeObjectURL(a.href);
      toast('已导出配置与任务历史', 'success', 1800);
    } catch (e) { toast(e.message, 'error', 5000); }
  };

  $('#btnImportConfig').onclick = () => {
    const inp = document.createElement('input');
    inp.type = 'file';
    inp.accept = '.json';
    inp.onchange = async () => {
      const f = inp.files[0];
      if (!f) return;
      try {
        const text = await f.text();
        await api('/config/import', { body: JSON.parse(text) });
        toast('已导入，重启程序后生效', 'success', 3000);
      } catch (e) { toast(e.message, 'error', 6000); }
    };
    inp.click();
  };

  $('#btnCleanupStage').onclick = async () => {
    try {
      const d = await api('/cleanup/list');
      if (!d.items || !d.items.length) { toast('没有暂存残留', 'info', 1800); return; }
      await api('/cleanup/remove', { body: { all: true } });
      toast(`已清理 ${d.items.length} 个暂存文件`, 'success', 1800);
    } catch (e) { toast(e.message, 'error', 5000); }
  };

  /* 快捷键 */
  document.addEventListener('keydown', (e) => {
    if (e.key === 'F5') { e.preventDefault(); refreshCurrent(); }
  });
}

document.addEventListener('DOMContentLoaded', boot);