package workdocsui

import (
	"encoding/json"
	"fmt"
	"html"
	"regexp"
	"strings"

	wd "fancun/internal/workdocs"
)

var (
	reSVGUnsafeTag  = regexp.MustCompile(`(?is)<\s*(script|iframe|object|embed|foreignObject)\b[^>]*>.*?<\s*/\s*(script|iframe|object|embed|foreignObject)\s*>|<\s*(script|iframe|object|embed|link|meta|base|foreignObject)\b[^>]*/?>`)
	reSVGEventAttr  = regexp.MustCompile(`(?i)\s+on[a-z]+\s*=\s*(?:"[^"]*"|'[^']*'|[^\s>]+)`)
	reSVGUnsafeHref = regexp.MustCompile(`(?i)\s+(xlink:)?(href|src)\s*=\s*(?:"\s*(?:javascript|vbscript|data:text/html):[^"]*"|'\s*(?:javascript|vbscript|data:text/html):[^']*')`)
)

func sanitizeRawSVG(raw string) string {
	s := reSVGUnsafeTag.ReplaceAllString(raw, "")
	s = reSVGEventAttr.ReplaceAllString(s, "")
	s = reSVGUnsafeHref.ReplaceAllString(s, "")
	return s
}

func safeInlineJSON(v any) string {
	raw, _ := json.Marshal(v)
	return strings.ReplaceAll(string(raw), "</", `<\/`)
}

// buildDrawioViewerHTML builds a dual-mode Draw.io viewer & in-place editor:
// 1. Official Draw.io embed engine (embed.diagrams.net postMessage protocol) with Ctrl+S save back to disk.
// 2. Instant 100% offline pure-JS <mxGraphModel> vector SVG pan/zoom renderer (auto-engages if offline,
//    supports multi-page tabs, deflate-raw decompression, zoom/fit, SVG export, and text selection for redaction).
func buildDrawioViewerHTML(title, xmlContent, saveURL string, redacted bool) string {
	safeTitle := html.EscapeString(title)
	xmlJSON := safeInlineJSON(xmlContent)
	saveJSON := safeInlineJSON(saveURL)

	return fmt.Sprintf(`<!DOCTYPE html>
<html lang="zh-CN">
<head>
<meta charset="UTF-8" />
<meta name="viewport" content="width=device-width, initial-scale=1.0" />
<title>%s</title>
<style>
  * { box-sizing: border-box; }
  html, body { margin: 0; padding: 0; height: 100%%; overflow: hidden; background: #FAF8F4; color: #1C1917; font-family: "Noto Sans SC", "Microsoft YaHei UI", "Segoe UI Variable Text", sans-serif; font-size: 12px; }
  body { display: flex; flex-direction: column; }
  .tb { height: 38px; padding: 0 12px; display: flex; align-items: center; gap: 8px; background: #EFECE6; border-bottom: 1px solid #E2DDD3; flex-shrink: 0; }
  .badge { font-size: 11px; font-weight: 600; color: #0F766E; background: #CCFBF1; border: 1px solid #99F6E4; padding: 2px 7px; border-radius: 4px; white-space: nowrap; }
  .seg { display: inline-flex; padding: 2px; background: #E5E0D6; border-radius: 6px; border: 1px solid #D6CFC3; }
  .seg button { border: 0; background: transparent; color: #57534E; font-size: 11px; font-weight: 500; padding: 3px 9px; border-radius: 4px; cursor: pointer; white-space: nowrap; }
  .seg button.active { background: #FFFFFF; color: #8C4A12; font-weight: 600; box-shadow: 0 1px 2px rgba(28,25,23,0.08); }
  .btn { height: 26px; padding: 0 10px; border-radius: 5px; border: 1px solid #CEC7B9; background: #FFFFFF; color: #1C1917; font-size: 12px; font-weight: 500; cursor: pointer; display: inline-flex; align-items: center; gap: 4px; white-space: nowrap; }
  .btn:hover:not(:disabled) { background: #F2EFE9; border-color: #B4691E; }
  .btn.primary { background: #B4691E; border-color: #B4691E; color: #FFFFFF; }
  .btn.primary:hover:not(:disabled) { background: #9A5516; }
  .btn:disabled { opacity: 0.45; cursor: default; }
  .dirty { font-size: 11px; color: #B45309; font-weight: 600; display: none; }
  .dirty.show { display: inline; }
  .status { font-size: 11px; color: #736C65; margin-left: auto; white-space: nowrap; overflow: hidden; text-overflow: ellipsis; max-width: 240px; }
  .stage { flex: 1; position: relative; min-height: 0; overflow: hidden; background: #FFFFFF; }
  #embedWrap, #offlineWrap { position: absolute; inset: 0; display: none; flex-direction: column; }
  #embedWrap.active, #offlineWrap.active { display: flex; }
  #drawioFrame { width: 100%%; height: 100%%; border: 0; background: #FFFFFF; }
  .loading-mask { position: absolute; inset: 0; background: rgba(250,248,244,0.92); display: flex; flex-direction: column; align-items: center; justify-content: center; gap: 10px; z-index: 5; }
  .loading-mask.hidden { display: none; }
  .spinner { width: 22px; height: 22px; border: 2.5px solid #E2DDD3; border-top-color: #B4691E; border-radius: 50%%; animation: spin 0.8s linear infinite; }
  @keyframes spin { to { transform: rotate(360deg); } }
  .canvas-viewport { flex: 1; position: relative; overflow: hidden; cursor: grab; background-color: #FAF8F4; background-image: radial-gradient(#D8D1C5 1px, transparent 1px); background-size: 20px 20px; }
  .canvas-viewport.dragging { cursor: grabbing; }
  .canvas-layer { position: absolute; left: 0; top: 0; transform-origin: 0 0; will-change: transform; }
  .page-tabs { height: 32px; padding: 0 10px; display: flex; align-items: center; gap: 4px; background: #F6F4EF; border-top: 1px solid #E2DDD3; overflow-x: auto; flex-shrink: 0; }
  .ptab { height: 24px; padding: 0 10px; border: 1px solid transparent; border-radius: 5px; background: transparent; color: #57534E; font-size: 11px; cursor: pointer; white-space: nowrap; }
  .ptab:hover { background: #E8E3DA; }
  .ptab.active { background: #FFFFFF; border-color: #CEC7B9; color: #8C4A12; font-weight: 600; }
  .zoom-controls { display: inline-flex; align-items: center; gap: 4px; }
  .zoom-val { min-width: 42px; text-align: center; font-family: "JetBrainsMono NF", Consolas, monospace; font-size: 11px; color: #57534E; }
  .toast { position: fixed; right: 16px; bottom: 44px; padding: 7px 12px; border-radius: 6px; background: #1C1917; color: #FFFFFF; font-size: 12px; opacity: 0; pointer-events: none; transition: opacity 0.2s; z-index: 20; }
  .toast.show { opacity: 1; }
  .node-label { width: 100%%; height: 100%%; display: flex; align-items: center; justify-content: center; text-align: center; padding: 3px 5px; word-break: break-word; overflow-wrap: anywhere; line-height: 1.3; user-select: text; -webkit-user-select: text; cursor: text; }
</style>
</head>
<body>
  <div class="tb">
    <span class="badge">Draw.io</span>
    <div class="seg">
      <button id="btnModeOffline" class="active">离线矢量 (可选字)</button>
      <button id="btnModeEmbed">在线编辑 (需外连)</button>
    </div>
    <span id="dirtyBadge" class="dirty">● 未保存</span>
    <button id="btnSave" class="btn primary" disabled style="display:none;">保存</button>
    <div id="offlineControls" class="zoom-controls">
      <button id="btnZoomOut" class="btn" title="缩小">−</button>
      <span id="zoomVal" class="zoom-val">100%%</span>
      <button id="btnZoomIn" class="btn" title="放大">+</button>
      <button id="btnFit" class="btn">适应窗口</button>
      <button id="btnExportSvg" class="btn">导出 SVG</button>
    </div>
    <span id="statusText" class="status">离线矢量渲染 · 默认不联网</span>
  </div>

  <div class="stage">
    <div id="embedWrap">
      <div id="embedLoading" class="loading-mask">
        <div class="spinner"></div>
        <div style="font-size:13px;color:#44403C;font-weight:500;">正在加载 Draw.io 矢量画布…</div>
        <button id="btnFastOffline" class="btn">立即切回离线矢量视图</button>
      </div>
      <iframe id="drawioFrame" allow="clipboard-read; clipboard-write"></iframe>
    </div>

    <div id="offlineWrap" class="active">
      <div id="viewport" class="canvas-viewport">
        <div id="canvasLayer" class="canvas-layer"></div>
      </div>
      <div id="pageTabs" class="page-tabs"></div>
    </div>
  </div>
  <div id="toast" class="toast"></div>

<script>
(function() {
  var EMBED_ORIGIN = 'https://embed.diagrams.net';
  var EMBED_URL = EMBED_ORIGIN + '/?embed=1&proto=json&configure=1&spin=1&libraries=1&ui=min&lang=zh';
  var currentXML = %s || '<mxGraphModel><root><mxCell id="0"/><mxCell id="1" parent="0"/></root></mxGraphModel>';
  var saveURL = %s;
  var startRedacted = %t;
  var mode = 'offline';
  var embedInited = false;
  var dirty = false;
  var saving = false;
  var fallbackTimer = null;

  var btnModeEmbed = document.getElementById('btnModeEmbed');
  var btnModeOffline = document.getElementById('btnModeOffline');
  var btnSave = document.getElementById('btnSave');
  var dirtyBadge = document.getElementById('dirtyBadge');
  var statusText = document.getElementById('statusText');
  var embedWrap = document.getElementById('embedWrap');
  var offlineWrap = document.getElementById('offlineWrap');
  var embedLoading = document.getElementById('embedLoading');
  var offlineControls = document.getElementById('offlineControls');
  var frame = document.getElementById('drawioFrame');
  var toastEl = document.getElementById('toast');

  function showToast(msg) {
    toastEl.textContent = msg;
    toastEl.classList.add('show');
    clearTimeout(showToast._t);
    showToast._t = setTimeout(function() { toastEl.classList.remove('show'); }, 2200);
  }

  function setDirty(v) {
    dirty = !!v;
    dirtyBadge.classList.toggle('show', dirty);
    btnSave.disabled = !dirty || saving || !saveURL;
  }

  async function saveToDisk() {
    if (!saveURL || !dirty || saving) return;
    saving = true;
    btnSave.disabled = true;
    btnSave.textContent = '保存中…';
    try {
      var res = await fetch(saveURL, {
        method: 'POST',
        headers: { 'Content-Type': 'application/xml; charset=utf-8' },
        body: currentXML
      });
      if (!res.ok) throw new Error('HTTP ' + res.status);
      setDirty(false);
      showToast('已保存到本地工作区并更新索引');
    } catch (e) {
      showToast('保存失败：' + (e && e.message ? e.message : e));
    } finally {
      saving = false;
      btnSave.textContent = '保存';
      btnSave.disabled = !dirty || !saveURL;
    }
  }

  btnSave.addEventListener('click', saveToDisk);
  window.addEventListener('keydown', function(e) {
    if ((e.ctrlKey || e.metaKey) && (e.key === 's' || e.key === 'S')) {
      e.preventDefault();
      if (dirty) saveToDisk();
    }
  }, true);

  function switchMode(next, reason) {
    mode = next;
    btnModeEmbed.classList.toggle('active', mode === 'embed');
    btnModeOffline.classList.toggle('active', mode === 'offline');
    embedWrap.classList.toggle('active', mode === 'embed');
    offlineWrap.classList.toggle('active', mode === 'offline');
    offlineControls.style.display = mode === 'offline' ? 'inline-flex' : 'none';
    btnSave.style.display = mode === 'embed' ? 'inline-flex' : 'none';
    if (mode === 'offline') {
      clearTimeout(fallbackTimer);
      statusText.textContent = reason || '离线矢量渲染 · 支持划词右键脱敏';
      renderOfflineDiagram(currentXML);
    } else {
      statusText.textContent = embedInited ? 'Draw.io 已就绪 · 支持直接编辑与 Ctrl+S 保存' : '正在连接 Draw.io 引擎…';
      if (!frame.src) {
        startEmbed();
      }
    }
  }

  function startEmbed() {
    embedInited = false;
    embedLoading.classList.remove('hidden');
    frame.src = EMBED_URL;
    clearTimeout(fallbackTimer);
    fallbackTimer = setTimeout(function() {
      if (!embedInited && mode === 'embed') {
        switchMode('offline', '网络受限，已自动切换至离线矢量视图');
      }
    }, 5500);
  }

  if (startRedacted) {
    btnModeEmbed.style.display = 'none';
  }
  btnModeEmbed.addEventListener('click', function() {
    if (startRedacted) return;
    switchMode('embed');
  });
  btnModeOffline.addEventListener('click', function() { switchMode('offline'); });
  document.getElementById('btnFastOffline').addEventListener('click', function() {
    switchMode('offline');
  });

  window.addEventListener('message', function(ev) {
    if (ev.origin !== EMBED_ORIGIN || ev.source !== frame.contentWindow) return;
    try {
      var msg = typeof ev.data === 'string' ? JSON.parse(ev.data) : ev.data;
      if (!msg || !msg.event) return;
      if (msg.event === 'configure') {
        frame.contentWindow.postMessage(JSON.stringify({
          action: 'configure',
          config: { defaultFonts: ['Noto Sans SC', 'Microsoft YaHei UI', 'Segoe UI', 'Inter'] }
        }), EMBED_ORIGIN);
        return;
      }
      if (msg.event === 'init') {
        embedInited = true;
        clearTimeout(fallbackTimer);
        embedLoading.classList.add('hidden');
        statusText.textContent = 'Draw.io 已就绪 · 支持直接编辑与 Ctrl+S 保存';
        frame.contentWindow.postMessage(JSON.stringify({
          action: 'load',
          autosave: 1,
          xml: currentXML
        }), EMBED_ORIGIN);
        return;
      }
      if (msg.event === 'autosave' || msg.event === 'save') {
        if (typeof msg.xml === 'string' && msg.xml && msg.xml !== currentXML) {
          currentXML = msg.xml;
          setDirty(true);
        }
        if (msg.event === 'save') {
          saveToDisk();
        }
      }
    } catch (_) {}
  });

  // ========== 100%% Offline Pure-JS <mxGraphModel> Vector SVG Renderer ==========
  var viewport = document.getElementById('viewport');
  var canvasLayer = document.getElementById('canvasLayer');
  var pageTabsEl = document.getElementById('pageTabs');
  var zoomValEl = document.getElementById('zoomVal');

  var parsedPages = [];
  var activePageIdx = 0;
  var panX = 24, panY = 24, scale = 1;
  var svgBounds = { w: 800, h: 600 };
  var dragging = false, dragSX = 0, dragSY = 0, dragPX = 0, dragPY = 0;

  function applyTransform() {
    canvasLayer.style.transform = 'translate(' + panX + 'px,' + panY + 'px) scale(' + scale + ')';
    zoomValEl.textContent = Math.round(scale * 100) + '%%';
  }

  function fitCanvas() {
    var vw = Math.max(viewport.clientWidth, 100);
    var vh = Math.max(viewport.clientHeight, 100);
    var pad = 36;
    var s = Math.min((vw - pad * 2) / Math.max(svgBounds.w, 1), (vh - pad * 2) / Math.max(svgBounds.h, 1), 1.35);
    scale = Math.max(0.12, s);
    panX = (vw - svgBounds.w * scale) / 2;
    panY = (vh - svgBounds.h * scale) / 2;
    applyTransform();
  }

  viewport.addEventListener('wheel', function(e) {
    e.preventDefault();
    var rect = viewport.getBoundingClientRect();
    var mx = e.clientX - rect.left;
    var my = e.clientY - rect.top;
    var factor = e.deltaY < 0 ? 1.12 : 0.89;
    var next = Math.min(4, Math.max(0.12, scale * factor));
    panX = mx - (mx - panX) * (next / scale);
    panY = my - (my - panY) * (next / scale);
    scale = next;
    applyTransform();
  }, { passive: false });

  viewport.addEventListener('mousedown', function(e) {
    if (e.button !== 0) return;
    if (e.target && e.target.closest && e.target.closest('.node-label')) return;
    dragging = true;
    dragSX = e.clientX; dragSY = e.clientY;
    dragPX = panX; dragPY = panY;
    viewport.classList.add('dragging');
  });
  window.addEventListener('mousemove', function(e) {
    if (!dragging) return;
    panX = dragPX + (e.clientX - dragSX);
    panY = dragPY + (e.clientY - dragSY);
    applyTransform();
  });
  window.addEventListener('mouseup', function() {
    if (!dragging) return;
    dragging = false;
    viewport.classList.remove('dragging');
  });

  document.getElementById('btnZoomIn').addEventListener('click', function() { scale = Math.min(4, scale * 1.2); applyTransform(); });
  document.getElementById('btnZoomOut').addEventListener('click', function() { scale = Math.max(0.12, scale / 1.2); applyTransform(); });
  document.getElementById('btnFit').addEventListener('click', fitCanvas);
  document.getElementById('btnExportSvg').addEventListener('click', function() {
    var svg = canvasLayer.querySelector('svg');
    if (!svg) return;
    var blob = new Blob([new XMLSerializer().serializeToString(svg)], { type: 'image/svg+xml;charset=utf-8' });
    var a = document.createElement('a');
    a.href = URL.createObjectURL(blob);
    a.download = 'diagram.svg';
    a.click();
    setTimeout(function() { URL.revokeObjectURL(a.href); }, 1000);
  });

  async function inflateRawBase64(b64) {
    var bin = atob(b64.replace(/\s+/g, ''));
    var bytes = new Uint8Array(bin.length);
    for (var i = 0; i < bin.length; i++) bytes[i] = bin.charCodeAt(i);
    var ds = new DecompressionStream('deflate-raw');
    var stream = new Blob([bytes]).stream().pipeThrough(ds);
    var text = await new Response(stream).text();
    try { return decodeURIComponent(text); } catch (_) { return text; }
  }

  function parseStyle(str) {
    var out = {};
    if (!str) return out;
    str.split(';').forEach(function(part) {
      if (!part) return;
      var eq = part.indexOf('=');
      if (eq < 0) out[part.trim()] = '1';
      else out[part.slice(0, eq).trim()] = part.slice(eq + 1).trim();
    });
    return out;
  }

  function isSafeURI(val) {
    var v = String(val || '').replace(/[\u0000-\u0020]+/g, '').toLowerCase();
    if (!v) return true;
    if (v.indexOf('javascript:') === 0 || v.indexOf('vbscript:') === 0 || v.indexOf('data:text/html') === 0 || v.indexOf('data:image/svg+xml') === 0) {
      return false;
    }
    return true;
  }

  function sanitizeLabelHTML(raw) {
    if (!raw) return '';
    var tpl = document.createElement('template');
    tpl.innerHTML = String(raw);
    var root = tpl.content;
    root.querySelectorAll('script,style,iframe,object,embed,svg,math,link,meta,base,form').forEach(function(el) { el.remove(); });
    var all = root.querySelectorAll('*');
    for (var i = 0; i < all.length; i++) {
      var el = all[i];
      var attrs = Array.from(el.attributes);
      for (var j = 0; j < attrs.length; j++) {
        var name = attrs[j].name.toLowerCase();
        var val = attrs[j].value;
        if (name.indexOf('on') === 0 || name === 'srcdoc') {
          el.removeAttribute(attrs[j].name);
          continue;
        }
        if ((name === 'href' || name === 'xlink:href' || name === 'src' || name === 'action' || name === 'formaction') && !isSafeURI(val)) {
          el.removeAttribute(attrs[j].name);
        }
      }
    }
    var div = document.createElement('div');
    div.appendChild(root);
    return div.innerHTML;
  }

  async function renderOfflineDiagram(xmlStr) {
    try {
      var parser = new DOMParser();
      var doc = parser.parseFromString(xmlStr, 'text/xml');
      // Handle .drawio.svg wrapper
      var svgRoot = doc.querySelector('svg[content]');
      if (svgRoot) {
        doc = parser.parseFromString(svgRoot.getAttribute('content') || '', 'text/xml');
      }
      var diagrams = Array.from(doc.querySelectorAll('diagram'));
      parsedPages = [];
      if (diagrams.length === 0) {
        var model = doc.querySelector('mxGraphModel');
        if (model) parsedPages.push({ name: '第 1 页', modelDoc: doc });
      } else {
        for (var i = 0; i < diagrams.length; i++) {
          var d = diagrams[i];
          var name = d.getAttribute('name') || ('第 ' + (i + 1) + ' 页');
          var inlineModel = d.querySelector('mxGraphModel');
          if (inlineModel) {
            parsedPages.push({ name: name, modelEl: inlineModel });
          } else {
            var encoded = (d.textContent || '').trim();
            if (encoded) {
              try {
                var inflated = await inflateRawBase64(encoded);
                var subDoc = parser.parseFromString(inflated, 'text/xml');
                var m = subDoc.querySelector('mxGraphModel');
                if (m) parsedPages.push({ name: name, modelEl: m });
              } catch (_) {}
            }
          }
        }
      }
      renderPageTabs();
      activePageIdx = Math.min(activePageIdx, Math.max(0, parsedPages.length - 1));
      drawOfflinePage(activePageIdx);
    } catch (err) {
      canvasLayer.textContent = '';
      var errDiv = document.createElement('div');
      errDiv.style.cssText = 'padding:36px;color:#736C65;';
      errDiv.textContent = '离线解析失败：' + (err && err.message ? err.message : String(err));
      canvasLayer.appendChild(errDiv);
    }
  }

  function renderPageTabs() {
    pageTabsEl.innerHTML = '';
    if (parsedPages.length <= 1) {
      pageTabsEl.style.display = 'none';
      return;
    }
    pageTabsEl.style.display = 'flex';
    parsedPages.forEach(function(p, idx) {
      var b = document.createElement('button');
      b.className = 'ptab' + (idx === activePageIdx ? ' active' : '');
      b.textContent = p.name;
      b.onclick = function() { activePageIdx = idx; renderPageTabs(); drawOfflinePage(idx); };
      pageTabsEl.appendChild(b);
    });
  }

  function drawOfflinePage(idx) {
    var page = parsedPages[idx];
    if (!page) {
      canvasLayer.innerHTML = '<div style="padding:40px;color:#736C65;">当前 Draw.io 文件中没有可渲染的画布节点</div>';
      return;
    }
    var rootEl = page.modelEl || (page.modelDoc && page.modelDoc.querySelector('mxGraphModel'));
    if (!rootEl) return;

    var cellsById = {};
    var vertices = [];
    var edges = [];

    var rawCells = Array.from(rootEl.querySelectorAll('mxCell'));
    rawCells.forEach(function(el) {
      var id = el.getAttribute('id') || '';
      var parent = el.getAttribute('parent') || '';
      var value = el.getAttribute('value') || '';
      // Check <object> / <UserObject> wrapper
      var pEl = el.parentElement;
      if (pEl && (pEl.tagName === 'object' || pEl.tagName === 'UserObject')) {
        if (!id) id = pEl.getAttribute('id') || '';
        if (!value) value = pEl.getAttribute('label') || '';
      }
      var style = parseStyle(el.getAttribute('style') || '');
      var geom = el.querySelector('mxGeometry');
      var x = geom ? parseFloat(geom.getAttribute('x') || '0') || 0 : 0;
      var y = geom ? parseFloat(geom.getAttribute('y') || '0') || 0 : 0;
      var w = geom ? parseFloat(geom.getAttribute('width') || '0') || 0 : 0;
      var h = geom ? parseFloat(geom.getAttribute('height') || '0') || 0 : 0;
      var relative = geom && geom.getAttribute('relative') === '1';

      var pts = [];
      if (geom) {
        var sp = geom.querySelector('mxPoint[as="sourcePoint"]');
        var tp = geom.querySelector('mxPoint[as="targetPoint"]');
        var arr = geom.querySelector('Array[as="points"]');
        if (sp) pts.source = { x: parseFloat(sp.getAttribute('x') || '0') || 0, y: parseFloat(sp.getAttribute('y') || '0') || 0 };
        if (tp) pts.target = { x: parseFloat(tp.getAttribute('x') || '0') || 0, y: parseFloat(tp.getAttribute('y') || '0') || 0 };
        if (arr) {
          Array.from(arr.querySelectorAll('mxPoint')).forEach(function(mp) {
            pts.push({ x: parseFloat(mp.getAttribute('x') || '0') || 0, y: parseFloat(mp.getAttribute('y') || '0') || 0 });
          });
        }
      }

      var item = {
        id: id, parent: parent, value: value, style: style,
        isVertex: el.getAttribute('vertex') === '1',
        isEdge: el.getAttribute('edge') === '1',
        source: el.getAttribute('source') || '',
        target: el.getAttribute('target') || '',
        x: x, y: y, w: w, h: h, relative: relative, pts: pts
      };
      if (id) cellsById[id] = item;
      if (item.isVertex) vertices.push(item);
      else if (item.isEdge) edges.push(item);
    });

    // Resolve absolute coordinates through parent hierarchy
    function absPos(cell, depth) {
      if (!cell || depth > 24) return { x: 0, y: 0 };
      if (cell._abs) return cell._abs;
      var p = cellsById[cell.parent];
      var ox = 0, oy = 0;
      if (p && p.isVertex) {
        var pa = absPos(p, depth + 1);
        ox = pa.x; oy = pa.y;
      }
      cell._abs = { x: ox + cell.x, y: oy + cell.y };
      return cell._abs;
    }

    var minX = Infinity, minY = Infinity, maxX = -Infinity, maxY = -Infinity;
    function expand(x, y) {
      if (!isFinite(x) || !isFinite(y)) return;
      if (x < minX) minX = x;
      if (y < minY) minY = y;
      if (x > maxX) maxX = x;
      if (y > maxY) maxY = y;
    }

    vertices.forEach(function(v) {
      var a = absPos(v, 0);
      if (v.w > 0 || v.h > 0) {
        expand(a.x, a.y);
        expand(a.x + v.w, a.y + v.h);
      }
    });
    edges.forEach(function(e) {
      if (e.pts.source) expand(e.pts.source.x, e.pts.source.y);
      if (e.pts.target) expand(e.pts.target.x, e.pts.target.y);
      e.pts.forEach(function(pt) { expand(pt.x, pt.y); });
    });

    if (!isFinite(minX)) { minX = 0; minY = 0; maxX = 800; maxY = 500; }
    var pad = 40;
    var vbX = minX - pad, vbY = minY - pad;
    var vbW = Math.max(200, (maxX - minX) + pad * 2);
    var vbH = Math.max(160, (maxY - minY) + pad * 2);
    svgBounds = { w: vbW, h: vbH };

    var ns = 'http://www.w3.org/2000/svg';
    var svg = document.createElementNS(ns, 'svg');
    svg.setAttribute('width', vbW);
    svg.setAttribute('height', vbH);
    svg.setAttribute('viewBox', vbX + ' ' + vbY + ' ' + vbW + ' ' + vbH);
    svg.style.display = 'block';
    svg.style.background = '#FFFFFF';
    svg.style.borderRadius = '8px';
    svg.style.boxShadow = '0 4px 20px rgba(28,25,23,0.08)';

    var defs = document.createElementNS(ns, 'defs');
    defs.innerHTML = '<marker id="fc-arrow" viewBox="0 0 10 10" refX="9" refY="5" markerWidth="7" markerHeight="7" orient="auto-start-reverse"><path d="M 0 1.5 L 10 5 L 0 8.5 z" fill="#64748B"/></marker>';
    svg.appendChild(defs);

    function elNS(tag, attrs) {
      var n = document.createElementNS(ns, tag);
      for (var k in attrs) if (attrs[k] !== undefined && attrs[k] !== null) n.setAttribute(k, String(attrs[k]));
      return n;
    }

    // 1. Render vertices (containers/swimlanes first, then normal nodes)
    vertices.forEach(function(v) {
      if (v.w <= 0 && v.h <= 0) return;
      var a = absPos(v, 0);
      var st = v.style;
      var isTextOnly = st.text === '1' && !st.fillColor && !st.strokeColor;
      var fill = st.fillColor === 'none' || isTextOnly ? 'none' : (st.fillColor || '#FFFFFF');
      var stroke = st.strokeColor === 'none' || isTextOnly ? 'none' : (st.strokeColor || '#64748B');
      var sw = parseFloat(st.strokeWidth || '1.2') || 1.2;
      var opacity = st.opacity ? (parseFloat(st.opacity) / 100) : 1;
      var dash = st.dashed === '1' ? '6,4' : null;
      var shape = st.shape || (st.ellipse ? 'ellipse' : st.rhombus ? 'rhombus' : st.swimlane ? 'swimlane' : '');

      var g = elNS('g', { opacity: opacity });
      if (shape === 'ellipse') {
        g.appendChild(elNS('ellipse', { cx: a.x + v.w/2, cy: a.y + v.h/2, rx: v.w/2, ry: v.h/2, fill: fill, stroke: stroke, 'stroke-width': sw, 'stroke-dasharray': dash }));
      } else if (shape === 'rhombus') {
        var cx = a.x + v.w/2, cy = a.y + v.h/2;
        g.appendChild(elNS('polygon', { points: cx+','+a.y+' '+(a.x+v.w)+','+cy+' '+cx+','+(a.y+v.h)+' '+a.x+','+cy, fill: fill, stroke: stroke, 'stroke-width': sw, 'stroke-dasharray': dash }));
      } else if (shape === 'cylinder' || shape === 'cylinder3') {
        var ry = Math.min(10, v.h * 0.18);
        var d = 'M '+a.x+' '+(a.y+ry)+' A '+(v.w/2)+' '+ry+' 0 0 1 '+(a.x+v.w)+' '+(a.y+ry)+' L '+(a.x+v.w)+' '+(a.y+v.h-ry)+' A '+(v.w/2)+' '+ry+' 0 0 1 '+a.x+' '+(a.y+v.h-ry)+' Z';
        g.appendChild(elNS('path', { d: d, fill: fill, stroke: stroke, 'stroke-width': sw }));
        g.appendChild(elNS('ellipse', { cx: a.x + v.w/2, cy: a.y + ry, rx: v.w/2, ry: ry, fill: fill, stroke: stroke, 'stroke-width': sw }));
      } else if (shape === 'swimlane') {
        var startSz = parseFloat(st.startSize || '26') || 26;
        g.appendChild(elNS('rect', { x: a.x, y: a.y, width: v.w, height: v.h, rx: st.rounded === '1' ? 6 : 2, fill: '#FAF8F4', stroke: stroke, 'stroke-width': sw, 'stroke-dasharray': dash }));
        g.appendChild(elNS('rect', { x: a.x, y: a.y, width: v.w, height: Math.min(startSz, v.h), rx: st.rounded === '1' ? 6 : 2, fill: fill === 'none' ? '#EFECE6' : fill, stroke: stroke, 'stroke-width': sw }));
      } else if (!isTextOnly) {
        var rx = st.rounded === '1' ? Math.min(8, v.h * 0.22) : 0;
        g.appendChild(elNS('rect', { x: a.x, y: a.y, width: v.w, height: v.h, rx: rx, fill: fill, stroke: stroke, 'stroke-width': sw, 'stroke-dasharray': dash }));
      }

      if (v.value) {
        var lh = shape === 'swimlane' ? Math.min(parseFloat(st.startSize || '26') || 26, v.h) : v.h;
        var fo = elNS('foreignObject', { x: a.x, y: a.y, width: Math.max(v.w, 24), height: Math.max(lh, 20) });
        var div = document.createElement('div');
        div.className = 'node-label';
        div.style.fontSize = (parseFloat(st.fontSize || '12') || 12) + 'px';
        div.style.color = st.fontColor || '#1C1917';
        if (st.fontStyle && (parseInt(st.fontStyle, 10) & 1)) div.style.fontWeight = '700';
        if (st.align === 'left') div.style.justifyContent = 'flex-start';
        if (st.align === 'right') div.style.justifyContent = 'flex-end';
        div.innerHTML = sanitizeLabelHTML(v.value);
        fo.appendChild(div);
        g.appendChild(fo);
      }
      svg.appendChild(g);
    });

    // 2. Render edges/arrows
    edges.forEach(function(e) {
      var sCell = cellsById[e.source];
      var tCell = cellsById[e.target];
      var p0 = e.pts.source;
      var p1 = e.pts.target;
      if (!p0 && sCell && sCell.isVertex) {
        var sa = absPos(sCell, 0);
        p0 = { x: sa.x + sCell.w / 2, y: sa.y + sCell.h / 2 };
      }
      if (!p1 && tCell && tCell.isVertex) {
        var ta = absPos(tCell, 0);
        p1 = { x: ta.x + tCell.w / 2, y: ta.y + tCell.h / 2 };
      }
      if (!p0 || !p1) return;

      // Clip endpoints cleanly to box perimeter when connected to vertices
      function clipToRect(from, to, cell) {
        if (!cell || !cell.isVertex || cell.w <= 0 || cell.h <= 0) return from;
        var a = absPos(cell, 0);
        var cx = a.x + cell.w / 2, cy = a.y + cell.h / 2;
        var dx = to.x - cx, dy = to.y - cy;
        if (Math.abs(dx) < 0.01 && Math.abs(dy) < 0.01) return from;
        var tx = dx !== 0 ? (cell.w / 2) / Math.abs(dx) : Infinity;
        var ty = dy !== 0 ? (cell.h / 2) / Math.abs(dy) : Infinity;
        var t = Math.min(tx, ty);
        return { x: cx + dx * t, y: cy + dy * t };
      }
      var firstTarget = e.pts.length > 0 ? e.pts[0] : p1;
      var lastSource = e.pts.length > 0 ? e.pts[e.pts.length - 1] : p0;
      if (sCell && sCell.isVertex) p0 = clipToRect(p0, firstTarget, sCell);
      if (tCell && tCell.isVertex) p1 = clipToRect(p1, lastSource, tCell);

      var allPts = [p0].concat(e.pts).concat([p1]);
      var dStr = 'M ' + allPts.map(function(pt) { return pt.x.toFixed(1) + ' ' + pt.y.toFixed(1); }).join(' L ');
      var stroke = e.style.strokeColor && e.style.strokeColor !== 'none' ? e.style.strokeColor : '#64748B';
      var sw = parseFloat(e.style.strokeWidth || '1.4') || 1.4;
      var dash = e.style.dashed === '1' ? '5,4' : null;
      var endArrow = e.style.endArrow !== 'none' ? 'url(#fc-arrow)' : null;
      svg.appendChild(elNS('path', { d: dStr, fill: 'none', stroke: stroke, 'stroke-width': sw, 'stroke-dasharray': dash, 'marker-end': endArrow }));

      if (e.value) {
        var mid = allPts[Math.floor(allPts.length / 2)];
        var prev = allPts[Math.max(0, Math.floor(allPts.length / 2) - 1)];
        var mx = (mid.x + prev.x) / 2, my = (mid.y + prev.y) / 2;
        var fo = elNS('foreignObject', { x: mx - 60, y: my - 12, width: 120, height: 24 });
        var div = document.createElement('div');
        div.className = 'node-label';
        div.style.fontSize = '11px';
        div.style.color = e.style.fontColor || '#44403C';
        div.style.background = 'rgba(255,255,255,0.88)';
        div.style.borderRadius = '3px';
        div.innerHTML = sanitizeLabelHTML(e.value);
        fo.appendChild(div);
        svg.appendChild(fo);
      }
    });

    canvasLayer.innerHTML = '';
    canvasLayer.appendChild(svg);
    requestAnimationFrame(fitCanvas);
  }

  // Always default to 100%% offline local vector rendering (zero unsolicited external requests).
  // Users can explicitly click "在线编辑 (需外连)" when viewing non-redacted diagrams.
  if (startRedacted) {
    switchMode('offline', '脱敏矢量视图 · 敏感词已本地替换为令牌，未外传第三方');
  } else {
    switchMode('offline', '离线矢量视图 · 默认不联网（可按需点击开启在线编辑）');
  }
})();
</script>
</body>
</html>`, safeTitle, xmlJSON, saveJSON, redacted)
}

// buildMermaidViewerHTML builds a 100% offline Mermaid viewer & optional inline editor
// powered by the embedded mermaid.min.js bundle with pan/zoom canvas and SVG export.
func buildMermaidViewerHTML(title, code, mermaidJSURL, saveURL string) string {
	safeTitle := html.EscapeString(title)
	codeJSON := safeInlineJSON(code)
	saveJSON := safeInlineJSON(saveURL)
	safeScriptURL := html.EscapeString(mermaidJSURL)

	return fmt.Sprintf(`<!DOCTYPE html>
<html lang="zh-CN">
<head>
<meta charset="UTF-8" />
<meta name="viewport" content="width=device-width, initial-scale=1.0" />
<title>%s</title>
<script src="%s"></script>
<style>
  * { box-sizing: border-box; }
  html, body { margin: 0; padding: 0; height: 100%%; overflow: hidden; background: #FAF8F4; color: #1C1917; font-family: "Noto Sans SC", "Microsoft YaHei UI", sans-serif; font-size: 12px; }
  body { display: flex; flex-direction: column; }
  .tb { height: 38px; padding: 0 12px; display: flex; align-items: center; gap: 7px; background: #EFECE6; border-bottom: 1px solid #E2DDD3; flex-shrink: 0; }
  .badge { font-size: 11px; font-weight: 600; color: #4F46E5; background: #EEF2FF; border: 1px solid #C7D2FE; padding: 2px 7px; border-radius: 4px; }
  .btn { height: 26px; padding: 0 10px; border-radius: 5px; border: 1px solid #CEC7B9; background: #FFFFFF; color: #1C1917; font-size: 12px; font-weight: 500; cursor: pointer; white-space: nowrap; }
  .btn:hover:not(:disabled) { background: #F2EFE9; border-color: #B4691E; }
  .btn.active { background: #FBF2E1; border-color: #E6C694; color: #8C4A12; font-weight: 600; }
  .btn.primary { background: #B4691E; border-color: #B4691E; color: #FFFFFF; }
  .btn:disabled { opacity: 0.45; cursor: default; }
  .zoom-val { min-width: 42px; text-align: center; font-family: "JetBrainsMono NF", Consolas, monospace; font-size: 11px; color: #57534E; }
  .editor-drawer { display: none; padding: 8px 12px; background: #F6F4EF; border-bottom: 1px solid #E2DDD3; flex-shrink: 0; }
  .editor-drawer.open { display: block; }
  textarea { width: 100%%; height: 140px; padding: 8px 10px; border: 1px solid #CEC7B9; border-radius: 6px; font-family: "JetBrainsMono NF", "Cascadia Mono", Consolas, monospace; font-size: 12px; line-height: 1.5; resize: vertical; background: #FFFFFF; color: #1C1917; outline: none; }
  textarea:focus { border-color: #B4691E; }
  .err { display: none; padding: 8px 14px; background: #FFF1F2; border-bottom: 1px solid #FECDD3; color: #BE123C; font-size: 12px; flex-shrink: 0; }
  .err.show { display: block; }
  .viewport { flex: 1; position: relative; overflow: hidden; cursor: grab; background-color: #FAF8F4; background-image: radial-gradient(#D8D1C5 1px, transparent 1px); background-size: 20px 20px; }
  .viewport.dragging { cursor: grabbing; }
  .layer { position: absolute; left: 0; top: 0; transform-origin: 0 0; padding: 28px; background: #FFFFFF; border-radius: 10px; box-shadow: 0 4px 20px rgba(28,25,23,0.07); border: 1px solid #E2DDD3; }
  .layer svg { display: block; max-width: none !important; }
  .toast { position: fixed; right: 16px; bottom: 20px; padding: 7px 12px; border-radius: 6px; background: #1C1917; color: #FFFFFF; font-size: 12px; opacity: 0; pointer-events: none; transition: opacity 0.2s; }
  .toast.show { opacity: 1; }
</style>
</head>
<body>
  <div class="tb">
    <span class="badge">Mermaid</span>
    <button id="btnEdit" class="btn">编辑源码</button>
    <button id="btnSave" class="btn primary" disabled style="display:none;">保存</button>
    <div style="margin-left:auto;display:flex;align-items:center;gap:4px;">
      <button id="btnOut" class="btn">−</button>
      <span id="zoomVal" class="zoom-val">100%%</span>
      <button id="btnIn" class="btn">+</button>
      <button id="btnFit" class="btn">适应窗口</button>
      <button id="btnSvg" class="btn">导出 SVG</button>
    </div>
  </div>
  <div id="drawer" class="editor-drawer">
    <textarea id="codeArea" spellcheck="false"></textarea>
  </div>
  <div id="errBox" class="err"></div>
  <div id="viewport" class="viewport">
    <div id="layer" class="layer"></div>
  </div>
  <div id="toast" class="toast"></div>
<script>
(function() {
  var initialCode = %s;
  var saveURL = %s;
  var code = initialCode;
  var dirty = false;
  var seq = 0;

  var drawer = document.getElementById('drawer');
  var btnEdit = document.getElementById('btnEdit');
  var btnSave = document.getElementById('btnSave');
  var codeArea = document.getElementById('codeArea');
  var errBox = document.getElementById('errBox');
  var viewport = document.getElementById('viewport');
  var layer = document.getElementById('layer');
  var zoomVal = document.getElementById('zoomVal');
  var toastEl = document.getElementById('toast');

  if (saveURL) btnSave.style.display = 'inline-flex';
  codeArea.value = code;

  function showToast(msg) {
    toastEl.textContent = msg;
    toastEl.classList.add('show');
    clearTimeout(showToast._t);
    showToast._t = setTimeout(function() { toastEl.classList.remove('show'); }, 2200);
  }

  var panX = 24, panY = 24, scale = 1;
  var dragging = false, sx = 0, sy = 0, px = 0, py = 0;
  function apply() {
    layer.style.transform = 'translate(' + panX + 'px,' + panY + 'px) scale(' + scale + ')';
    zoomVal.textContent = Math.round(scale * 100) + '%%';
  }
  function fit() {
    var vw = Math.max(viewport.clientWidth, 120);
    var vh = Math.max(viewport.clientHeight, 120);
    var lw = Math.max(layer.offsetWidth, 100);
    var lh = Math.max(layer.offsetHeight, 100);
    scale = Math.max(0.15, Math.min((vw - 48) / lw, (vh - 48) / lh, 1.35));
    panX = (vw - lw * scale) / 2;
    panY = (vh - lh * scale) / 2;
    apply();
  }

  viewport.addEventListener('wheel', function(e) {
    e.preventDefault();
    var rect = viewport.getBoundingClientRect();
    var mx = e.clientX - rect.left, my = e.clientY - rect.top;
    var next = Math.min(4, Math.max(0.15, scale * (e.deltaY < 0 ? 1.12 : 0.89)));
    panX = mx - (mx - panX) * (next / scale);
    panY = my - (my - panY) * (next / scale);
    scale = next;
    apply();
  }, { passive: false });
  viewport.addEventListener('mousedown', function(e) {
    if (e.button !== 0) return;
    if (e.target && e.target.closest && e.target.closest('text,tspan,span,p,foreignObject')) return;
    dragging = true; sx = e.clientX; sy = e.clientY; px = panX; py = panY;
    viewport.classList.add('dragging');
  });
  window.addEventListener('mousemove', function(e) { if (!dragging) return; panX = px + (e.clientX - sx); panY = py + (e.clientY - sy); apply(); });
  window.addEventListener('mouseup', function() { dragging = false; viewport.classList.remove('dragging'); });

  document.getElementById('btnIn').onclick = function() { scale = Math.min(4, scale * 1.2); apply(); };
  document.getElementById('btnOut').onclick = function() { scale = Math.max(0.15, scale / 1.2); apply(); };
  document.getElementById('btnFit').onclick = fit;
  document.getElementById('btnSvg').onclick = function() {
    var svg = layer.querySelector('svg');
    if (!svg) return;
    var blob = new Blob([svg.outerHTML], { type: 'image/svg+xml;charset=utf-8' });
    var a = document.createElement('a'); a.href = URL.createObjectURL(blob); a.download = 'mermaid.svg'; a.click();
    setTimeout(function() { URL.revokeObjectURL(a.href); }, 1000);
  };
  btnEdit.onclick = function() {
    var open = drawer.classList.toggle('open');
    btnEdit.classList.toggle('active', open);
    btnEdit.textContent = open ? '收起源码' : '编辑源码';
  };

  async function save() {
    if (!saveURL || !dirty) return;
    btnSave.disabled = true;
    try {
      var res = await fetch(saveURL, { method: 'POST', headers: { 'Content-Type': 'text/plain; charset=utf-8' }, body: code });
      if (!res.ok) throw new Error('HTTP ' + res.status);
      initialCode = code;
      dirty = false;
      btnSave.disabled = true;
      showToast('已保存 Mermaid 文件');
    } catch (e) {
      btnSave.disabled = false;
      showToast('保存失败：' + (e && e.message ? e.message : e));
    }
  }
  btnSave.onclick = save;
  window.addEventListener('keydown', function(e) {
    if ((e.ctrlKey || e.metaKey) && (e.key === 's' || e.key === 'S')) { e.preventDefault(); save(); }
  }, true);

  async function renderChart(src, autoFit) {
    errBox.classList.remove('show');
    if (!window.mermaid) {
      errBox.textContent = 'Mermaid 渲染引擎未加载';
      errBox.classList.add('show');
      return;
    }
    try {
      var res = await window.mermaid.render('fc-mmd-' + (++seq), src);
      layer.innerHTML = res.svg;
      if (autoFit) requestAnimationFrame(fit);
    } catch (err) {
      errBox.textContent = 'Mermaid 语法错误：' + (err && err.message ? err.message : err);
      errBox.classList.add('show');
    }
  }

  var deb = null;
  codeArea.addEventListener('input', function() {
    code = codeArea.value;
    dirty = code !== initialCode;
    btnSave.disabled = !dirty;
    clearTimeout(deb);
    deb = setTimeout(function() { renderChart(code, false); }, 250);
  });

  if (window.mermaid) {
    window.mermaid.initialize({ startOnLoad: false, securityLevel: 'strict', theme: 'default', fontFamily: '"Noto Sans SC", "Microsoft YaHei UI", sans-serif' });
  }
  renderChart(code, true);
})();
</script>
</body>
</html>`, safeTitle, safeScriptURL, codeJSON, saveJSON)
}

// buildExcalidrawViewerHTML builds an instant 100% offline Excalidraw SVG canvas
// with pan/zoom/text-selection + optional online excalidraw.com embed mode.
func buildExcalidrawViewerHTML(title, rawContent string, isSVG bool) string {
	safeTitle := html.EscapeString(title)
	if isSVG {
		rawContent = sanitizeRawSVG(rawContent)
	}
	rawJSON := safeInlineJSON(rawContent)

	return fmt.Sprintf(`<!DOCTYPE html>
<html lang="zh-CN">
<head>
<meta charset="UTF-8" />
<title>%s</title>
<style>
  * { box-sizing: border-box; }
  html, body { margin: 0; padding: 0; height: 100%%; overflow: hidden; background: #FAF8F4; color: #1C1917; font-family: "Noto Sans SC", "Microsoft YaHei UI", sans-serif; font-size: 12px; }
  body { display: flex; flex-direction: column; }
  .tb { height: 38px; padding: 0 12px; display: flex; align-items: center; gap: 8px; background: #EFECE6; border-bottom: 1px solid #E2DDD3; flex-shrink: 0; }
  .badge { font-size: 11px; font-weight: 600; color: #B45309; background: #FEF3C7; border: 1px solid #FDE68A; padding: 2px 7px; border-radius: 4px; }
  .seg { display: inline-flex; padding: 2px; background: #E5E0D6; border-radius: 6px; border: 1px solid #D6CFC3; }
  .seg button { border: 0; background: transparent; color: #57534E; font-size: 11px; font-weight: 500; padding: 3px 9px; border-radius: 4px; cursor: pointer; }
  .seg button.active { background: #FFFFFF; color: #8C4A12; font-weight: 600; }
  .btn { height: 26px; padding: 0 10px; border-radius: 5px; border: 1px solid #CEC7B9; background: #FFFFFF; color: #1C1917; font-size: 12px; cursor: pointer; }
  .btn:hover { background: #F2EFE9; border-color: #B4691E; }
  .zoom-val { min-width: 42px; text-align: center; font-family: Consolas, monospace; font-size: 11px; color: #57534E; }
  .stage { flex: 1; position: relative; min-height: 0; }
  .pane { position: absolute; inset: 0; display: none; }
  .pane.active { display: flex; }
  .viewport { flex: 1; position: relative; overflow: hidden; cursor: grab; background-color: #FAF8F4; background-image: radial-gradient(#D8D1C5 1px, transparent 1px); background-size: 20px 20px; }
  .viewport.dragging { cursor: grabbing; }
  .layer { position: absolute; left: 0; top: 0; transform-origin: 0 0; }
  iframe { width: 100%%; height: 100%%; border: 0; }
</style>
</head>
<body>
  <div class="tb">
    <span class="badge">Excalidraw</span>
    <div class="seg">
      <button id="mOff" class="active">离线手绘矢量</button>
      <button id="mOn">在线 Excalidraw</button>
    </div>
    <div id="zCtrl" style="margin-left:auto;display:flex;align-items:center;gap:4px;">
      <button id="bOut" class="btn">−</button>
      <span id="zVal" class="zoom-val">100%%</span>
      <button id="bIn" class="btn">+</button>
      <button id="bFit" class="btn">适应窗口</button>
    </div>
  </div>
  <div class="stage">
    <div id="pOff" class="pane active">
      <div id="vp" class="viewport"><div id="layer" class="layer"></div></div>
    </div>
    <div id="pOn" class="pane">
      <iframe id="eframe" sandbox="allow-scripts allow-same-origin allow-forms allow-popups"></iframe>
    </div>
  </div>
<script>
(function() {
  var raw = %s;
  var isSVG = %t;
  var vp = document.getElementById('vp');
  var layer = document.getElementById('layer');
  var zVal = document.getElementById('zVal');
  var pOff = document.getElementById('pOff');
  var pOn = document.getElementById('pOn');
  var eframe = document.getElementById('eframe');
  var panX = 24, panY = 24, scale = 1, bw = 800, bh = 500;
  var dragging = false, sx = 0, sy = 0, px = 0, py = 0;

  function apply() {
    layer.style.transform = 'translate(' + panX + 'px,' + panY + 'px) scale(' + scale + ')';
    zVal.textContent = Math.round(scale * 100) + '%%';
  }
  function fit() {
    var vw = Math.max(vp.clientWidth, 120), vh = Math.max(vp.clientHeight, 120);
    scale = Math.max(0.12, Math.min((vw - 64) / Math.max(bw, 1), (vh - 64) / Math.max(bh, 1), 1.4));
    panX = (vw - bw * scale) / 2;
    panY = (vh - bh * scale) / 2;
    apply();
  }
  vp.addEventListener('wheel', function(e) {
    e.preventDefault();
    var r = vp.getBoundingClientRect(), mx = e.clientX - r.left, my = e.clientY - r.top;
    var n = Math.min(4, Math.max(0.12, scale * (e.deltaY < 0 ? 1.12 : 0.89)));
    panX = mx - (mx - panX) * (n / scale); panY = my - (my - panY) * (n / scale); scale = n; apply();
  }, { passive: false });
  vp.addEventListener('mousedown', function(e) {
    if (e.button !== 0 || (e.target && e.target.tagName === 'text')) return;
    dragging = true; sx = e.clientX; sy = e.clientY; px = panX; py = panY; vp.classList.add('dragging');
  });
  window.addEventListener('mousemove', function(e) { if (!dragging) return; panX = px + (e.clientX - sx); panY = py + (e.clientY - sy); apply(); });
  window.addEventListener('mouseup', function() { dragging = false; vp.classList.remove('dragging'); });
  document.getElementById('bIn').onclick = function() { scale = Math.min(4, scale * 1.2); apply(); };
  document.getElementById('bOut').onclick = function() { scale = Math.max(0.12, scale / 1.2); apply(); };
  document.getElementById('bFit').onclick = fit;

  document.getElementById('mOff').onclick = function() {
    this.classList.add('active'); document.getElementById('mOn').classList.remove('active');
    pOff.classList.add('active'); pOn.classList.remove('active'); document.getElementById('zCtrl').style.display = 'flex';
  };
  document.getElementById('mOn').onclick = function() {
    this.classList.add('active'); document.getElementById('mOff').classList.remove('active');
    pOn.classList.add('active'); pOff.classList.remove('active'); document.getElementById('zCtrl').style.display = 'none';
    if (!eframe.src) eframe.src = 'https://excalidraw.com';
  };

  if (isSVG) {
    try {
      var docSVG = new DOMParser().parseFromString(String(raw || ''), 'image/svg+xml');
      var parsedSVG = docSVG.querySelector('svg');
      if (parsedSVG) {
        parsedSVG.querySelectorAll('script,iframe,object,embed,link,meta,base,foreignObject').forEach(function(el) { el.remove(); });
        var nodes = parsedSVG.querySelectorAll('*');
        for (var si = 0; si < nodes.length; si++) {
          var attrs = Array.from(nodes[si].attributes);
          for (var sj = 0; sj < attrs.length; sj++) {
            var an = attrs[sj].name.toLowerCase();
            var av = String(attrs[sj].value || '').replace(/[\u0000-\u0020]+/g, '').toLowerCase();
            if (an.indexOf('on') === 0 || ((an === 'href' || an === 'xlink:href' || an === 'src') && (av.indexOf('javascript:') === 0 || av.indexOf('vbscript:') === 0 || av.indexOf('data:text/html') === 0))) {
              nodes[si].removeAttribute(attrs[sj].name);
            }
          }
        }
        var imported = document.importNode(parsedSVG, true);
        layer.textContent = '';
        layer.appendChild(imported);
        bw = parseFloat(imported.getAttribute('width')) || 800;
        bh = parseFloat(imported.getAttribute('height')) || 500;
      }
    } catch (_) {}
    requestAnimationFrame(fit);
    return;
  }

  try {
    var data = JSON.parse(raw);
    var els = (data.elements || []).filter(function(el) { return !el.isDeleted; });
    var minX = Infinity, minY = Infinity, maxX = -Infinity, maxY = -Infinity;
    function exp(x, y) { if (x < minX) minX = x; if (y < minY) minY = y; if (x > maxX) maxX = x; if (y > maxY) maxY = y; }
    els.forEach(function(el) {
      exp(el.x, el.y); exp(el.x + (el.width || 0), el.y + (el.height || 0));
      if (Array.isArray(el.points)) el.points.forEach(function(p) { exp(el.x + p[0], el.y + p[1]); });
    });
    if (!isFinite(minX)) { minX = 0; minY = 0; maxX = 640; maxY = 400; }
    var pad = 40; bw = Math.max(200, maxX - minX + pad * 2); bh = Math.max(160, maxY - minY + pad * 2);
    var ns = 'http://www.w3.org/2000/svg';
    var svg = document.createElementNS(ns, 'svg');
    svg.setAttribute('width', bw); svg.setAttribute('height', bh);
    svg.setAttribute('viewBox', (minX - pad) + ' ' + (minY - pad) + ' ' + bw + ' ' + bh);
    svg.style.background = (data.appState && data.appState.viewBackgroundColor) || '#FFFFFF';
    svg.style.borderRadius = '8px'; svg.style.boxShadow = '0 4px 18px rgba(28,25,23,0.08)';
    svg.innerHTML = '<defs><marker id="ex-arr" viewBox="0 0 10 10" refX="9" refY="5" markerWidth="7" markerHeight="7" orient="auto-start-reverse"><path d="M 0 1.5 L 10 5 L 0 8.5 z" fill="context-stroke"/></marker></defs>';
    function add(tag, attrs) { var n = document.createElementNS(ns, tag); for (var k in attrs) if (attrs[k] != null) n.setAttribute(k, String(attrs[k])); return n; }

    els.forEach(function(el) {
      var fill = el.backgroundColor && el.backgroundColor !== 'transparent' ? el.backgroundColor : 'none';
      var stroke = el.strokeColor || '#1e1e1e';
      var sw = el.strokeWidth || 2;
      var op = el.opacity != null ? el.opacity / 100 : 1;
      var dash = el.strokeStyle === 'dashed' ? '8,5' : el.strokeStyle === 'dotted' ? '2,4' : null;
      var tf = el.angle ? 'rotate(' + (el.angle * 180 / Math.PI) + ' ' + (el.x + (el.width||0)/2) + ' ' + (el.y + (el.height||0)/2) + ')' : null;

      if (el.type === 'rectangle' || el.type === 'frame') {
        svg.appendChild(add('rect', { x: el.x, y: el.y, width: el.width, height: el.height, rx: el.roundness ? 8 : 0, fill: fill, stroke: stroke, 'stroke-width': sw, 'stroke-dasharray': dash, opacity: op, transform: tf }));
      } else if (el.type === 'ellipse') {
        svg.appendChild(add('ellipse', { cx: el.x + el.width/2, cy: el.y + el.height/2, rx: Math.abs(el.width)/2, ry: Math.abs(el.height)/2, fill: fill, stroke: stroke, 'stroke-width': sw, 'stroke-dasharray': dash, opacity: op, transform: tf }));
      } else if (el.type === 'diamond') {
        var cx = el.x + el.width/2, cy = el.y + el.height/2;
        svg.appendChild(add('polygon', { points: cx+','+el.y+' '+(el.x+el.width)+','+cy+' '+cx+','+(el.y+el.height)+' '+el.x+','+cy, fill: fill, stroke: stroke, 'stroke-width': sw, 'stroke-dasharray': dash, opacity: op, transform: tf }));
      } else if ((el.type === 'line' || el.type === 'arrow' || el.type === 'freedraw') && Array.isArray(el.points) && el.points.length > 0) {
        var d = 'M ' + el.points.map(function(p) { return (el.x + p[0]).toFixed(1) + ' ' + (el.y + p[1]).toFixed(1); }).join(' L ');
        svg.appendChild(add('path', { d: d, fill: 'none', stroke: stroke, 'stroke-width': sw, 'stroke-linecap': 'round', 'stroke-linejoin': 'round', 'stroke-dasharray': dash, opacity: op, 'marker-end': el.type === 'arrow' ? 'url(#ex-arr)' : null }));
      } else if (el.type === 'text' && el.text) {
        var fs = el.fontSize || 16;
        var lines = String(el.text).split('\n');
        var t = add('text', { x: el.x, y: el.y + fs, fill: stroke, 'font-size': fs, opacity: op, transform: tf, style: 'user-select:text;-webkit-user-select:text;' });
        lines.forEach(function(ln, idx) {
          var ts = add('tspan', { x: el.x, dy: idx === 0 ? 0 : fs * 1.25 });
          ts.textContent = ln;
          t.appendChild(ts);
        });
        svg.appendChild(t);
      }
    });
    layer.appendChild(svg);
    requestAnimationFrame(fit);
  } catch (e) {
    layer.textContent = '';
    var errEl = document.createElement('div');
    errEl.style.cssText = 'padding:36px;color:#736C65;';
    errEl.textContent = '无法解析 Excalidraw JSON：' + (e && e.message ? e.message : String(e));
    layer.appendChild(errEl);
  }
})();
</script>
</body>
</html>`, safeTitle, rawJSON, isSVG)
}

// buildXMindViewerHTML renders an interactive, 100% offline collapsible Mind Map canvas
// with multi-sheet tabs, live node search, smooth Bezier branches, pan/zoom, and selectable text.
func buildXMindViewerHTML(title string, sheets []wd.XMindRenderSheet, tokenMap map[string]string) string {
	safeTitle := html.EscapeString(title)
	sheetsJSON := safeInlineJSON(sheets)
	tokMapJSON := safeInlineJSON(tokenMap)
	isRedacted := len(tokenMap) > 0

	return fmt.Sprintf(`<!DOCTYPE html>
<html lang="zh-CN">
<head>
<meta charset="UTF-8" />
<title>%s</title>
<style>
  * { box-sizing: border-box; }
  html, body { margin: 0; padding: 0; height: 100%%; overflow: hidden; background: #FAF8F4; color: #1C1917; font-family: "Noto Sans SC", "Microsoft YaHei UI", sans-serif; font-size: 12px; }
  body { display: flex; flex-direction: column; }
  .tb { height: 40px; padding: 0 12px; display: flex; align-items: center; gap: 8px; background: #EFECE6; border-bottom: 1px solid #E2DDD3; flex-shrink: 0; }
  .badge { font-size: 11px; font-weight: 600; color: #047857; background: #D1FAE5; border: 1px solid #A7F3D0; padding: 2px 7px; border-radius: 4px; }
  .tabs { display: flex; gap: 4px; overflow-x: auto; max-width: 34%%; }
  .tab { height: 25px; padding: 0 9px; border: 1px solid #CEC7B9; border-radius: 5px; background: #FFFFFF; color: #44403C; font-size: 11px; cursor: pointer; white-space: nowrap; }
  .tab.active { background: #B4691E; border-color: #B4691E; color: #FFFFFF; font-weight: 600; }
  .search { height: 26px; width: 170px; padding: 0 9px; border: 1px solid #CEC7B9; border-radius: 5px; background: #FFFFFF; font-size: 12px; outline: none; }
  .search:focus { border-color: #B4691E; }
  .btn { height: 26px; padding: 0 9px; border-radius: 5px; border: 1px solid #CEC7B9; background: #FFFFFF; color: #1C1917; font-size: 12px; cursor: pointer; white-space: nowrap; }
  .btn:hover { background: #F2EFE9; border-color: #B4691E; }
  .zoom-val { min-width: 40px; text-align: center; font-family: Consolas, monospace; font-size: 11px; color: #57534E; }
  .vp { flex: 1; position: relative; overflow: hidden; cursor: grab; background-color: #FAF8F4; background-image: radial-gradient(#D8D1C5 1px, transparent 1px); background-size: 22px 22px; }
  .vp.dragging { cursor: grabbing; }
  .layer { position: absolute; left: 0; top: 0; transform-origin: 0 0; }
  .mm-node { position: absolute; border-radius: 8px; padding: 7px 13px; background: #FFFFFF; border: 1.5px solid #D6CFC3; box-shadow: 0 2px 6px rgba(28,25,23,0.06); user-select: text; -webkit-user-select: text; cursor: text; white-space: nowrap; font-size: 13px; line-height: 1.35; }
  .mm-node.root { background: #1C1917; color: #FFFFFF; border-color: #1C1917; font-weight: 700; font-size: 15px; padding: 10px 18px; border-radius: 10px; }
  .mm-node.lvl1 { font-weight: 600; font-size: 13px; }
  .mm-node.match { box-shadow: 0 0 0 3px #F59E0B, 0 4px 12px rgba(245,158,11,0.28); background: #FEF3C7 !important; color: #1C1917 !important; }
  .fc-tok { display: inline-flex; align-items: center; padding: 0 5px; margin: 0 1px; border-radius: 4px; background: #FFFBEB; border: 1px solid #F59E0B; color: #92400E; font-family: "JetBrainsMono NF", Consolas, monospace; font-size: 11px; font-weight: 600; cursor: pointer; }
  .fc-tok.revealed { background: #EEF2FF; border-color: #6366F1; color: #312E81; font-family: inherit; }
  .mm-toggle { position: absolute; right: -11px; top: 50%%; transform: translateY(-50%%); min-width: 20px; height: 20px; padding: 0 4px; border-radius: 10px; border: 1.5px solid #FFFFFF; color: #FFFFFF; font-size: 10px; font-weight: 700; display: flex; align-items: center; justify-content: center; cursor: pointer; user-select: none; box-shadow: 0 1px 4px rgba(0,0,0,0.18); }
</style>
</head>
<body>
  <div class="tb">
    <span class="badge">XMind 导图</span>
    <div id="tabs" class="tabs"></div>
    <input id="q" class="search" type="search" placeholder="定位导图节点…" />
    <button id="bExp" class="btn">全部展开</button>
    <button id="bCol" class="btn">收起到二级</button>
    <div style="margin-left:auto;display:flex;align-items:center;gap:4px;">
      <button id="bOut" class="btn">−</button>
      <span id="zVal" class="zoom-val">100%%</span>
      <button id="bIn" class="btn">+</button>
      <button id="bFit" class="btn">适应窗口</button>
    </div>
  </div>
  <div id="vp" class="vp"><div id="layer" class="layer"></div></div>
<script>
(function() {
  var sheets = %s || [];
  var tokenMap = %s || {};
  var isRedacted = %t;
  var tokRe = /(⟪[^⟪⟫\r\n]{1,64}⟫)/g;
  function fillNodeText(el, txt) {
    var s = String(txt || '');
    if (!isRedacted || s.indexOf('⟪') < 0) { el.textContent = s; return; }
    s.split(tokRe).forEach(function(p) {
      if (!p) return;
      if (p.charAt(0) === '⟪' && p.charAt(p.length - 1) === '⟫') {
        var sp = document.createElement('span');
        sp.className = 'fc-tok'; sp.textContent = p;
        var orig = tokenMap[p] || '';
        if (orig) {
          sp.title = '真实明文：' + orig + '（点击切换）';
          sp.onclick = function(ev) { ev.stopPropagation(); var r = sp.classList.toggle('revealed'); sp.textContent = r ? orig : p; };
        }
        el.appendChild(sp);
      } else {
        el.appendChild(document.createTextNode(p));
      }
    });
  }
  var COLORS = ['#B4691E', '#2563EB', '#047857', '#6D28D9', '#BE123C', '#0F766E', '#C2410C'];
  var activeSheet = 0;
  var collapsed = {};
  var vp = document.getElementById('vp');
  var layer = document.getElementById('layer');
  var tabsEl = document.getElementById('tabs');
  var qEl = document.getElementById('q');
  var zVal = document.getElementById('zVal');
  var panX = 40, panY = 40, scale = 1, cw = 800, ch = 500;
  var dragging = false, sx = 0, sy = 0, px = 0, py = 0;

  function apply() {
    layer.style.transform = 'translate(' + panX + 'px,' + panY + 'px) scale(' + scale + ')';
    zVal.textContent = Math.round(scale * 100) + '%%';
  }
  function fit() {
    var vw = Math.max(vp.clientWidth, 120), vh = Math.max(vp.clientHeight, 120);
    scale = Math.max(0.15, Math.min((vw - 64) / Math.max(cw, 1), (vh - 64) / Math.max(ch, 1), 1.25));
    panX = (vw - cw * scale) / 2;
    panY = (vh - ch * scale) / 2;
    apply();
  }
  vp.addEventListener('wheel', function(e) {
    e.preventDefault();
    var r = vp.getBoundingClientRect(), mx = e.clientX - r.left, my = e.clientY - r.top;
    var n = Math.min(3.5, Math.max(0.15, scale * (e.deltaY < 0 ? 1.12 : 0.89)));
    panX = mx - (mx - panX) * (n / scale); panY = my - (my - panY) * (n / scale); scale = n; apply();
  }, { passive: false });
  vp.addEventListener('mousedown', function(e) {
    if (e.button !== 0 || (e.target && e.target.closest && e.target.closest('.mm-node,.mm-toggle'))) return;
    dragging = true; sx = e.clientX; sy = e.clientY; px = panX; py = panY; vp.classList.add('dragging');
  });
  window.addEventListener('mousemove', function(e) { if (!dragging) return; panX = px + (e.clientX - sx); panY = py + (e.clientY - sy); apply(); });
  window.addEventListener('mouseup', function() { dragging = false; vp.classList.remove('dragging'); });

  document.getElementById('bIn').onclick = function() { scale = Math.min(3.5, scale * 1.2); apply(); };
  document.getElementById('bOut').onclick = function() { scale = Math.max(0.15, scale / 1.2); apply(); };
  document.getElementById('bFit').onclick = fit;
  document.getElementById('bExp').onclick = function() { collapsed = {}; render(true); };
  document.getElementById('bCol').onclick = function() {
    collapsed = {};
    var sh = sheets[activeSheet];
    if (sh && sh.root && sh.root.children) {
      sh.root.children.forEach(function(ch, i) {
        if (ch.children && ch.children.length) collapsed['0.' + i] = true;
      });
    }
    render(true);
  };
  qEl.addEventListener('input', function() { render(false); });

  function renderTabs() {
    tabsEl.innerHTML = '';
    sheets.forEach(function(sh, idx) {
      var b = document.createElement('button');
      b.className = 'tab' + (idx === activeSheet ? ' active' : '');
      b.textContent = sh.title || ('画布 ' + (idx + 1));
      b.onclick = function() { activeSheet = idx; collapsed = {}; renderTabs(); render(true); };
      tabsEl.appendChild(b);
    });
  }

  function estWidth(txt, depth) {
    var len = 0;
    for (var i = 0; i < txt.length; i++) len += txt.charCodeAt(i) > 255 ? 13.5 : 7.5;
    return Math.max(depth === 0 ? 110 : 72, Math.min(320, len + (depth === 0 ? 40 : 30)));
  }

  function render(autoFit) {
    layer.innerHTML = '';
    var sh = sheets[activeSheet];
    if (!sh || !sh.root) {
      layer.innerHTML = '<div style="padding:40px;color:#736C65;">无思维导图内容</div>';
      return;
    }
    var q = (qEl.value || '').trim().toLowerCase();
    var nodes = [], edges = [];
    var H_GAP = 54, V_GAP = 14, NODE_H = 34;

    function measure(n, path, depth, color) {
      var kids = n.children || [];
      var isCol = !!collapsed[path] && !q;
      var w = estWidth(n.title || '', depth);
      var h = depth === 0 ? 44 : NODE_H;
      var subH = h;
      var visKids = [];
      if (!isCol && kids.length > 0) {
        var total = 0;
        kids.forEach(function(c, i) {
          var bc = depth === 0 ? COLORS[i %% COLORS.length] : color;
          var m = measure(c, path + '.' + i, depth + 1, bc);
          visKids.push(m);
          total += m.subH;
        });
        total += (visKids.length - 1) * V_GAP;
        subH = Math.max(h, total);
      }
      return { node: n, path: path, depth: depth, color: color, w: w, h: h, subH: subH, kids: visKids, totalKids: kids.length, collapsed: isCol };
    }

    var tree = measure(sh.root, '0', 0, '#1C1917');
    var maxX = 0, maxY = 0;
    function place(m, x, topY) {
      var y = topY + (m.subH - m.h) / 2;
      m.x = x; m.y = y;
      if (x + m.w > maxX) maxX = x + m.w;
      if (y + m.h > maxY) maxY = y + m.h;
      nodes.push(m);
      var cy = topY;
      m.kids.forEach(function(km) {
        var kx = x + m.w + H_GAP;
        place(km, kx, cy);
        edges.push({ x1: x + m.w, y1: y + m.h / 2, x2: km.x, y2: km.y + km.h / 2, color: km.color });
        cy += km.subH + V_GAP;
      });
    }
    place(tree, 30, 30);
    cw = maxX + 60; ch = maxY + 60;

    var ns = 'http://www.w3.org/2000/svg';
    var svg = document.createElementNS(ns, 'svg');
    svg.setAttribute('width', cw); svg.setAttribute('height', ch);
    svg.style.position = 'absolute'; svg.style.left = '0'; svg.style.top = '0'; svg.style.pointerEvents = 'none';
    edges.forEach(function(e) {
      var mx = (e.x1 + e.x2) / 2;
      var p = document.createElementNS(ns, 'path');
      p.setAttribute('d', 'M ' + e.x1 + ' ' + e.y1 + ' C ' + mx + ' ' + e.y1 + ', ' + mx + ' ' + e.y2 + ', ' + e.x2 + ' ' + e.y2);
      p.setAttribute('fill', 'none'); p.setAttribute('stroke', e.color); p.setAttribute('stroke-width', '2'); p.setAttribute('opacity', '0.78');
      svg.appendChild(p);
    });
    layer.appendChild(svg);

    nodes.forEach(function(m) {
      var div = document.createElement('div');
      div.className = 'mm-node' + (m.depth === 0 ? ' root' : m.depth === 1 ? ' lvl1' : '');
      if (q && (m.node.title || '').toLowerCase().indexOf(q) >= 0) div.classList.add('match');
      div.style.left = m.x + 'px';
      div.style.top = m.y + 'px';
      if (m.depth === 1) { div.style.borderColor = m.color; div.style.color = m.color; }
      else if (m.depth > 1) { div.style.borderLeftWidth = '3px'; div.style.borderLeftColor = m.color; }
      fillNodeText(div, m.node.title || '');
      if (m.totalKids > 0 && m.depth > 0) {
        var tog = document.createElement('span');
        tog.className = 'mm-toggle';
        tog.style.background = m.color;
        tog.textContent = m.collapsed ? ('+' + m.totalKids) : '−';
        tog.onclick = function(ev) {
          ev.stopPropagation();
          collapsed[m.path] = !collapsed[m.path];
          render(false);
        };
        div.appendChild(tog);
      }
      layer.appendChild(div);
    });

    if (autoFit) requestAnimationFrame(fit);
  }

  renderTabs();
  render(true);
})();
</script>
</body>
</html>`, safeTitle, sheetsJSON, tokMapJSON, isRedacted)
}

// buildThreeViewerHTML renders a 100% offline Three.js 0.186 WebGL 3D/CAD viewer
// ported from Astrorder's ThreeViewer.tsx (STL, OBJ, GLTF, GLB, PBR RoomEnvironment,
// OrbitControls, wireframe, auto-rotate, animations, mesh/triangle telemetry).
func buildThreeViewerHTML(title, format, rawURL, threeJSURL string) string {
	safeTitle := html.EscapeString(title)
	fmtJSON := safeInlineJSON(strings.ToLower(strings.TrimPrefix(format, ".")))
	rawJSON := safeInlineJSON(rawURL)
	safeScriptURL := html.EscapeString(threeJSURL)

	return fmt.Sprintf(`<!DOCTYPE html>
<html lang="zh-CN">
<head>
<meta charset="UTF-8" />
<meta name="viewport" content="width=device-width, initial-scale=1.0" />
<title>%s</title>
<script src="%s"></script>
<style>
  * { box-sizing: border-box; }
  html, body { margin: 0; padding: 0; height: 100%%; overflow: hidden; background: #F4F2EC; color: #1C1917; font-family: "Noto Sans SC", "Microsoft YaHei UI", sans-serif; font-size: 12px; }
  body { display: flex; flex-direction: column; }
  .tb { height: 40px; padding: 0 12px; display: flex; align-items: center; gap: 6px; background: #EFECE6; border-bottom: 1px solid #E2DDD3; flex-shrink: 0; flex-wrap: nowrap; overflow-x: auto; }
  .badge { font-size: 11px; font-weight: 700; color: #6D28D9; background: #EDE9FE; border: 1px solid #DDD6FE; padding: 2px 7px; border-radius: 4px; }
  .stats { font-family: "JetBrainsMono NF", Consolas, monospace; font-size: 11px; color: #736C65; white-space: nowrap; }
  .btn { height: 26px; padding: 0 9px; border-radius: 5px; border: 1px solid #CEC7B9; background: #FFFFFF; color: #1C1917; font-size: 12px; cursor: pointer; white-space: nowrap; }
  .btn:hover { background: #F2EFE9; border-color: #B4691E; }
  .btn.active { background: #6D28D9; border-color: #6D28D9; color: #FFFFFF; }
  select { height: 26px; border: 1px solid #CEC7B9; border-radius: 5px; background: #FFFFFF; color: #1C1917; font-size: 12px; padding: 0 6px; }
  .stage { flex: 1; position: relative; min-height: 0; }
  #mount { position: absolute; inset: 0; }
  .overlay { position: absolute; inset: 0; display: flex; flex-direction: column; align-items: center; justify-content: center; gap: 10px; background: rgba(250,248,244,0.88); z-index: 4; }
  .overlay.hidden { display: none; }
  .spinner { width: 24px; height: 24px; border: 2.5px solid #DDD6FE; border-top-color: #6D28D9; border-radius: 50%%; animation: sp 0.8s linear infinite; }
  @keyframes sp { to { transform: rotate(360deg); } }
  .hint { position: absolute; left: 12px; bottom: 10px; padding: 4px 9px; border-radius: 5px; background: rgba(28,25,23,0.62); color: #F5F5F4; font-size: 11px; pointer-events: none; }
</style>
</head>
<body>
  <div class="tb">
    <span id="fmtBadge" class="badge">3D</span>
    <span id="stats" class="stats">正在解析模型…</span>
    <div style="margin-left:auto;display:flex;align-items:center;gap:5px;">
      <select id="animSel" style="display:none;"></select>
      <button id="btnAnim" class="btn" style="display:none;">暂停动画</button>
      <button id="btnRotate" class="btn active">自动旋转</button>
      <button id="btnWire" class="btn">线框</button>
      <button id="btnGrid" class="btn active">网格</button>
      <button id="btnBg" class="btn">暗色背景</button>
      <button id="btnReset" class="btn">重置视角</button>
    </div>
  </div>
  <div class="stage">
    <div id="mount"></div>
    <div id="overlay" class="overlay"><div class="spinner"></div><div id="ovText">正在加载 3D 模型…</div></div>
    <div class="hint">左键拖拽旋转 · 滚轮缩放 · 右键平移</div>
  </div>
<script>
(function() {
  var declaredFormat = %s;
  var rawURL = %s;
  var mount = document.getElementById('mount');
  var overlay = document.getElementById('overlay');
  var ovText = document.getElementById('ovText');
  var statsEl = document.getElementById('stats');
  var fmtBadge = document.getElementById('fmtBadge');
  var animSel = document.getElementById('animSel');
  var btnAnim = document.getElementById('btnAnim');
  var btnRotate = document.getElementById('btnRotate');
  var btnWire = document.getElementById('btnWire');
  var btnGrid = document.getElementById('btnGrid');
  var btnBg = document.getElementById('btnBg');
  var btnReset = document.getElementById('btnReset');

  if (!window.FancunThree) {
    ovText.textContent = '3D 引擎未就绪';
    return;
  }
  var FT = window.FancunThree;
  var THREE = FT.THREE;

  var darkStage = false, autoRotate = true, wireframe = false, showGrid = true, animPlaying = true;
  var scene = new THREE.Scene();
  scene.background = new THREE.Color(0xf4f2ec);
  var w = Math.max(mount.clientWidth || 500, 1), h = Math.max(mount.clientHeight || 400, 1);
  var camera = new THREE.PerspectiveCamera(45, w / h, 0.05, 500);
  camera.position.set(3.2, 2.4, 4.2);

  var renderer = new THREE.WebGLRenderer({ antialias: true, powerPreference: 'high-performance' });
  renderer.setPixelRatio(Math.min(window.devicePixelRatio || 1, 2));
  renderer.setSize(w, h);
  renderer.outputColorSpace = THREE.SRGBColorSpace;
  renderer.toneMapping = THREE.ACESFilmicToneMapping;
  renderer.toneMappingExposure = 1.05;
  mount.appendChild(renderer.domElement);

  var pmrem = new THREE.PMREMGenerator(renderer);
  var roomEnv = new FT.RoomEnvironment();
  var envRT = pmrem.fromScene(roomEnv, 0.04);
  scene.environment = envRT.texture;
  scene.environmentIntensity = 0.9;
  roomEnv.dispose(); pmrem.dispose();

  var controls = new FT.OrbitControls(camera, renderer.domElement);
  controls.enableDamping = true;
  controls.dampingFactor = 0.07;
  controls.autoRotate = autoRotate;
  controls.autoRotateSpeed = 1.3;

  var hemiLight = new THREE.HemisphereLight(0xffffff, 0xcbd5e1, 0.9);
  scene.add(hemiLight);
  var keyLight = new THREE.DirectionalLight(0xffffff, 1.15);
  keyLight.position.set(6, 10, 8);
  scene.add(keyLight);
  var fillLight = new THREE.DirectionalLight(0xa5b4fc, 0.45);
  fillLight.position.set(-6, 4, -6);
  scene.add(fillLight);

  var gridHelper = new THREE.GridHelper(10, 14, 0x94a3b8, 0xd6d3d1);
  scene.add(gridHelper);

  var modelRoot = null, defaultPos = null, defaultTarget = null;
  var mixer = null, clips = [], activeAction = null;

  function applyWire(root, on) {
    if (!root) return;
    root.traverse(function(node) {
      if (!node.isMesh) return;
      var mats = Array.isArray(node.material) ? node.material : (node.material ? [node.material] : []);
      mats.forEach(function(m) { if (m && 'wireframe' in m) m.wireframe = on; });
    });
  }

  function sniff(decl, buf) {
    if (buf.byteLength >= 4 && new DataView(buf).getUint32(0, true) === 0x46546c67) return 'glb';
    if (decl === 'stl' || !decl) {
      var head = new TextDecoder().decode(buf.slice(0, Math.min(buf.byteLength, 256))).trimStart();
      if (head.startsWith('{') && head.indexOf('"asset"') >= 0) return 'gltf';
    }
    return decl;
  }

  function fitModel(obj) {
    obj.updateMatrixWorld(true);
    var box = new THREE.Box3().setFromObject(obj);
    if (box.isEmpty()) return;
    var size = new THREE.Vector3(), center = new THREE.Vector3();
    box.getSize(size); box.getCenter(center);
    var maxDim = Math.max(size.x, size.y, size.z, 0.001);
    obj.scale.multiplyScalar(3.2 / maxDim);
    obj.updateMatrixWorld(true);
    var sb = new THREE.Box3().setFromObject(obj);
    var sc = new THREE.Vector3(), ss = new THREE.Vector3();
    sb.getCenter(sc); sb.getSize(ss);
    obj.position.x -= sc.x;
    obj.position.z -= sc.z;
    obj.position.y -= sb.min.y;
    obj.updateMatrixWorld(true);

    var target = new THREE.Vector3(0, ss.y * 0.45, 0);
    var radius = Math.max(ss.length() * 0.5, 0.8);
    var fovRad = THREE.MathUtils.degToRad(camera.fov);
    var dist = Math.max((radius / Math.sin(fovRad / 2)) * 1.15, 2.6);
    var pos = new THREE.Vector3(dist * 0.72, dist * 0.52, dist * 0.82);
    camera.near = Math.max(dist / 500, 0.01);
    camera.far = Math.max(dist * 40, 200);
    camera.position.copy(pos);
    camera.updateProjectionMatrix();
    controls.target.copy(target);
    controls.minDistance = Math.max(radius * 0.25, 0.2);
    controls.maxDistance = Math.max(dist * 8, 25);
    controls.update();
    defaultPos = pos.clone();
    defaultTarget = target.clone();
  }

  async function loadModel() {
    try {
      var res = await fetch(rawURL);
      if (!res.ok) throw new Error('HTTP ' + res.status);
      var buf = await res.arrayBuffer();
      if (!buf.byteLength) throw new Error('3D 模型文件为空');
      var fmt = sniff(declaredFormat, buf);
      fmtBadge.textContent = (fmt || '3D').toUpperCase();

      var obj = null;
      if (fmt === 'stl') {
        var geo = new FT.STLLoader().parse(buf);
        if (!geo.getAttribute('normal')) geo.computeVertexNormals();
        obj = new THREE.Mesh(geo, new THREE.MeshStandardMaterial({ color: 0x7c3aed, roughness: 0.35, metalness: 0.2 }));
      } else if (fmt === 'obj') {
        var grp = new FT.OBJLoader().parse(new TextDecoder().decode(buf));
        var fbMat = new THREE.MeshStandardMaterial({ color: 0x6366f1, roughness: 0.38, metalness: 0.16 });
        grp.traverse(function(n) {
          if (n.isMesh) {
            if (!n.geometry.getAttribute('normal')) n.geometry.computeVertexNormals();
            if (!n.material) n.material = fbMat;
          }
        });
        obj = grp;
      } else if (fmt === 'glb' || fmt === 'gltf') {
        var loader = new FT.GLTFLoader();
        var basePath = rawURL.slice(0, rawURL.lastIndexOf('/') + 1);
        var payload = fmt === 'gltf' ? new TextDecoder().decode(buf) : buf;
        var gltf = await new Promise(function(resolve, reject) { loader.parse(payload, basePath, resolve, reject); });
        obj = gltf.scene;
        clips = Array.isArray(gltf.animations) ? gltf.animations : [];
      } else {
        throw new Error('暂不支持的 3D 格式: ' + fmt);
      }

      modelRoot = obj;
      scene.add(obj);
      fitModel(obj);
      applyWire(obj, wireframe);

      var meshes = 0, tris = 0;
      obj.traverse(function(n) {
        if (!n.isMesh || !n.geometry) return;
        meshes++;
        var idx = n.geometry.getIndex();
        if (idx) tris += Math.round(idx.count / 3);
        else if (n.geometry.getAttribute('position')) tris += Math.round(n.geometry.getAttribute('position').count / 3);
      });
      statsEl.textContent = meshes + ' 网格 · ' + tris.toLocaleString() + ' 三角面' + (clips.length ? (' · ' + clips.length + ' 动画') : '');

      if (clips.length > 0) {
        mixer = new THREE.AnimationMixer(obj);
        animSel.innerHTML = '';
        clips.forEach(function(c, i) {
          var opt = document.createElement('option');
          opt.value = String(i);
          opt.textContent = (c.name && c.name.trim()) ? c.name : ('动画 ' + (i + 1));
          animSel.appendChild(opt);
        });
        animSel.style.display = 'inline-block';
        btnAnim.style.display = 'inline-block';
        playClip(0);
      }
      overlay.classList.add('hidden');
    } catch (e) {
      ovText.textContent = '3D 模型加载失败：' + (e && e.message ? e.message : e);
      overlay.querySelector('.spinner').style.display = 'none';
    }
  }

  function playClip(idx) {
    if (!mixer || !clips[idx]) return;
    mixer.stopAllAction();
    activeAction = mixer.clipAction(clips[idx]);
    activeAction.reset();
    activeAction.paused = !animPlaying;
    activeAction.play();
  }
  animSel.onchange = function() { playClip(parseInt(animSel.value, 10) || 0); };
  btnAnim.onclick = function() {
    animPlaying = !animPlaying;
    if (activeAction) activeAction.paused = !animPlaying;
    btnAnim.textContent = animPlaying ? '暂停动画' : '播放动画';
  };
  btnRotate.onclick = function() { autoRotate = !autoRotate; controls.autoRotate = autoRotate; btnRotate.classList.toggle('active', autoRotate); };
  btnWire.onclick = function() { wireframe = !wireframe; applyWire(modelRoot, wireframe); btnWire.classList.toggle('active', wireframe); };
  btnGrid.onclick = function() { showGrid = !showGrid; gridHelper.visible = showGrid; btnGrid.classList.toggle('active', showGrid); };
  btnBg.onclick = function() {
    darkStage = !darkStage;
    scene.background = new THREE.Color(darkStage ? 0x14161c : 0xf4f2ec);
    btnBg.textContent = darkStage ? '亮色背景' : '暗色背景';
  };
  btnReset.onclick = function() {
    if (defaultPos && defaultTarget) { camera.position.copy(defaultPos); controls.target.copy(defaultTarget); controls.update(); }
  };

  new ResizeObserver(function(entries) {
    var r = entries[0] && entries[0].contentRect;
    if (!r) return;
    var nw = Math.max(Math.floor(r.width), 1), nh = Math.max(Math.floor(r.height), 1);
    camera.aspect = nw / nh; camera.updateProjectionMatrix(); renderer.setSize(nw, nh);
  }).observe(mount);

  var clock = new THREE.Clock();
  function tick() {
    requestAnimationFrame(tick);
    var dt = Math.min(clock.getDelta(), 0.1);
    if (mixer && animPlaying) mixer.update(dt);
    controls.update();
    renderer.render(scene, camera);
  }
  tick();
  loadModel();
})();
</script>
</body>
</html>`, safeTitle, safeScriptURL, fmtJSON, rawJSON)
}

// buildMarkdownRichHTML renders Markdown with live offline Mermaid diagram rendering,
// clean GitHub-inspired editorial typography, tables, and full text selection for redaction.
func buildMarkdownRichHTML(title, mdText, mermaidJSURL string, tokenMap map[string]string) string {
	safeTitle := html.EscapeString(title)
	mdJSON := safeInlineJSON(mdText)
	tokMapJSON := safeInlineJSON(tokenMap)
	isRedacted := len(tokenMap) > 0
	safeScriptURL := html.EscapeString(mermaidJSURL)

	return fmt.Sprintf(`<!DOCTYPE html>
<html lang="zh-CN">
<head>
<meta charset="UTF-8" />
<title>%s</title>
<script src="%s"></script>
<style>
  * { box-sizing: border-box; }
  html, body { margin: 0; padding: 0; background: #FFFFFF; color: #1C1917; font-family: "Noto Sans SC", "Microsoft YaHei UI", "Segoe UI Variable Text", sans-serif; font-size: 14px; line-height: 1.72; }
  article { max-width: 900px; margin: 0 auto; padding: 24px 32px 60px; user-select: text; -webkit-user-select: text; }
  h1, h2, h3, h4 { color: #1C1917; margin: 1.3em 0 0.55em; line-height: 1.35; }
  h1 { font-size: 22px; padding-bottom: 8px; border-bottom: 1px solid #E2DDD3; }
  h2 { font-size: 18px; padding-bottom: 6px; border-bottom: 1px solid #EFECE6; }
  h3 { font-size: 15px; }
  p { margin: 0.65em 0; }
  code { font-family: "JetBrainsMono NF", "Cascadia Mono", Consolas, monospace; font-size: 12.5px; background: #F2EFE9; padding: 2px 5px; border-radius: 4px; color: #8C4A12; }
  pre { background: #FAF8F4; border: 1px solid #E2DDD3; border-radius: 8px; padding: 12px 14px; overflow-x: auto; }
  pre code { background: none; padding: 0; color: #1C1917; }
  blockquote { margin: 0.8em 0; padding: 6px 14px; border-left: 3.5px solid #B4691E; background: #FDF6EA; color: #44403C; border-radius: 0 6px 6px 0; }
  table { border-collapse: collapse; width: 100%%; margin: 1em 0; font-size: 13px; }
  th, td { border: 1px solid #E2DDD3; padding: 7px 10px; text-align: left; }
  th { background: #F6F4EF; font-weight: 600; }
  ul, ol { padding-left: 1.6em; margin: 0.5em 0; }
  li { margin: 0.25em 0; }
  hr { border: 0; border-top: 1px solid #E2DDD3; margin: 1.4em 0; }
  .mmd-card { margin: 14px 0; padding: 16px; background: #FAF8F4; border: 1px solid #E2DDD3; border-radius: 10px; overflow-x: auto; text-align: center; }
  .mmd-card svg { max-width: 100%%; height: auto; }
  .fc-tok { display: inline-flex; align-items: center; padding: 0 6px; margin: 0 1px; border-radius: 4px; background: #FFFBEB; border: 1px solid #F59E0B; color: #92400E; font-family: "JetBrainsMono NF", Consolas, monospace; font-size: 12px; font-weight: 600; cursor: pointer; vertical-align: baseline; }
  .fc-tok:hover { background: #FEF3C7; }
  .fc-tok.revealed { background: #EEF2FF; border-color: #6366F1; color: #312E81; font-family: inherit; }
</style>
</head>
<body>
  <article id="root"></article>
<script>
(function() {
  var md = %s || '';
  var tokenMap = %s || {};
  var isRedacted = %t;
  function esc(s) {
    return String(s || '')
      .replace(/&/g, '&amp;')
      .replace(/</g, '&lt;')
      .replace(/>/g, '&gt;')
      .replace(/"/g, '&quot;')
      .replace(/'/g, '&#39;');
  }
  function inline(s) {
    s = esc(s);
    s = s.replace(/` + "`([^`]+)`" + `/g, '<code>$1</code>');
    s = s.replace(/\*\*([^*]+)\*\*/g, '<strong>$1</strong>');
    s = s.replace(/\*([^*]+)\*/g, '<em>$1</em>');
    s = s.replace(/\[([^\]]+)\]\((https?:\/\/[^\s"'<>)]+)\)/g, '<a href="$2" target="_blank" rel="noopener noreferrer" style="color:#B4691E;">$1</a>');
    return s;
  }

  var lines = md.replace(/\r\n/g, '\n').split('\n');
  var out = [], mmdBlocks = [];
  var i = 0;
  while (i < lines.length) {
    var ln = lines[i];
    if (/^\s*` + "```" + `/.test(ln)) {
      var lang = ln.replace(/^\s*` + "```" + `/, '').trim().toLowerCase();
      var buf = []; i++;
      while (i < lines.length && !/^\s*` + "```" + `\s*$/.test(lines[i])) { buf.push(lines[i]); i++; }
      i++;
      if (lang === 'mermaid') {
        var idx = mmdBlocks.length;
        mmdBlocks.push(buf.join('\n'));
        out.push('<div class="mmd-card" id="mmd-' + idx + '">正在渲染 Mermaid 图表…</div>');
      } else {
        out.push('<pre><code>' + esc(buf.join('\n')) + '</code></pre>');
      }
      continue;
    }
    var hm = ln.match(/^(#{1,4})\s+(.+)/);
    if (hm) { out.push('<h' + hm[1].length + '>' + inline(hm[2]) + '</h' + hm[1].length + '>'); i++; continue; }
    if (/^\s*([-*_])\s*\1\s*\1\s*$/.test(ln)) { out.push('<hr/>'); i++; continue; }
    if (ln.indexOf('|') >= 0 && i + 1 < lines.length && /^\s*\|?[\s:-]+\|[\s|:-]+$/.test(lines[i+1])) {
      var parseRow = function(r) { return r.trim().replace(/^\|/,'').replace(/\|$/,'').split('|').map(function(c){ return c.trim(); }); };
      var hdr = parseRow(ln); i += 2;
      var body = [];
      while (i < lines.length && lines[i].indexOf('|') >= 0 && lines[i].trim() !== '') { body.push(parseRow(lines[i])); i++; }
      out.push('<table><thead><tr>' + hdr.map(function(c){return '<th>'+inline(c)+'</th>';}).join('') + '</tr></thead><tbody>' + body.map(function(r){ return '<tr>'+r.map(function(c){return '<td>'+inline(c)+'</td>';}).join('')+'</tr>'; }).join('') + '</tbody></table>');
      continue;
    }
    if (/^\s*>\s?/.test(ln)) {
      var bq = [];
      while (i < lines.length && /^\s*>\s?/.test(lines[i])) { bq.push(inline(lines[i].replace(/^\s*>\s?/, ''))); i++; }
      out.push('<blockquote>' + bq.join('<br/>') + '</blockquote>');
      continue;
    }
    if (/^\s*[-*+]\s+/.test(ln)) {
      var ul = [];
      while (i < lines.length && /^\s*[-*+]\s+/.test(lines[i])) { ul.push('<li>' + inline(lines[i].replace(/^\s*[-*+]\s+/, '')) + '</li>'); i++; }
      out.push('<ul>' + ul.join('') + '</ul>');
      continue;
    }
    if (/^\s*\d+\.\s+/.test(ln)) {
      var ol = [];
      while (i < lines.length && /^\s*\d+\.\s+/.test(lines[i])) { ol.push('<li>' + inline(lines[i].replace(/^\s*\d+\.\s+/, '')) + '</li>'); i++; }
      out.push('<ol>' + ol.join('') + '</ol>');
      continue;
    }
    if (ln.trim() === '') { i++; continue; }
    out.push('<p>' + inline(ln) + '</p>');
    i++;
  }
  document.getElementById('root').innerHTML = out.join('\n');

  if (isRedacted) {
    var tokRe = /(⟪[^⟪⟫\r\n]{1,64}⟫)/g;
    var walker = document.createTreeWalker(document.getElementById('root'), NodeFilter.SHOW_TEXT, null);
    var textNodes = [];
    var cur;
    while ((cur = walker.nextNode())) {
      if (cur.nodeValue && cur.nodeValue.indexOf('⟪') >= 0) textNodes.push(cur);
    }
    textNodes.forEach(function(tn) {
      var frag = document.createDocumentFragment();
      tn.nodeValue.split(tokRe).forEach(function(p) {
        if (!p) return;
        if (p.charAt(0) === '⟪' && p.charAt(p.length - 1) === '⟫') {
          var sp = document.createElement('span');
          sp.className = 'fc-tok'; sp.textContent = p;
          var orig = tokenMap[p] || '';
          if (orig) {
            sp.title = '真实明文：' + orig + '（点击切换）';
            sp.onclick = function() { var r = sp.classList.toggle('revealed'); sp.textContent = r ? orig : p; };
          }
          frag.appendChild(sp);
        } else {
          frag.appendChild(document.createTextNode(p));
        }
      });
      if (tn.parentNode) tn.parentNode.replaceChild(frag, tn);
    });
  }

  if (window.mermaid && mmdBlocks.length > 0) {
    window.mermaid.initialize({ startOnLoad: false, securityLevel: 'strict', theme: 'default', fontFamily: '"Noto Sans SC", "Microsoft YaHei UI", sans-serif' });
    (async function() {
      for (var k = 0; k < mmdBlocks.length; k++) {
        var host = document.getElementById('mmd-' + k);
        try {
          var res = await window.mermaid.render('fc-md-mmd-' + k, mmdBlocks[k]);
          host.innerHTML = res.svg;
        } catch (err) {
          host.innerHTML = '<pre><code>' + esc(mmdBlocks[k]) + '</code></pre>';
        }
      }
    })();
  }
})();
</script>
</body>
</html>`, safeTitle, safeScriptURL, mdJSON, tokMapJSON, isRedacted)
}

// injectRedactedHTMLTokenHighlighter appends a lightweight local highlighter snippet
// to redacted HTML pages so ⟪ORG_001⟫ tokens glow in amber and click-toggle plaintext.
func injectRedactedHTMLTokenHighlighter(rawHTML string, tokenMap map[string]string) string {
	if !strings.Contains(rawHTML, "⟪") {
		return rawHTML
	}
	snippet := fmt.Sprintf(`<style>
.fc-tok{display:inline-flex;align-items:center;padding:0 5px;margin:0 1px;border-radius:4px;background:#FFFBEB;border:1px solid #F59E0B;color:#92400E;font-family:"JetBrainsMono NF",Consolas,monospace;font-size:.9em;font-weight:600;cursor:pointer;}
.fc-tok:hover{background:#FEF3C7;}
.fc-tok.revealed{background:#EEF2FF;border-color:#6366F1;color:#312E81;font-family:inherit;}
</style><script>(function(){var m=%s||{};var re=/(⟪[^⟪⟫\r\n]{1,64}⟫)/g;function run(){if(!document.body)return;var w=document.createTreeWalker(document.body,NodeFilter.SHOW_TEXT,null),nodes=[],n;while((n=w.nextNode())){var p=n.parentNode;if(!p||p.tagName==='SCRIPT'||p.tagName==='STYLE'||p.tagName==='TEXTAREA')continue;if(n.nodeValue&&n.nodeValue.indexOf('⟪')>=0)nodes.push(n);}nodes.forEach(function(tn){var f=document.createDocumentFragment();tn.nodeValue.split(re).forEach(function(seg){if(!seg)return;if(seg.charAt(0)==='⟪'&&seg.charAt(seg.length-1)==='⟫'){var sp=document.createElement('span');sp.className='fc-tok';sp.textContent=seg;var orig=m[seg]||'';if(orig){sp.title='真实明文：'+orig+'（点击切换）';sp.onclick=function(e){e.stopPropagation();var r=sp.classList.toggle('revealed');sp.textContent=r?orig:seg;};}f.appendChild(sp);}else{f.appendChild(document.createTextNode(seg));}});if(tn.parentNode)tn.parentNode.replaceChild(f,tn);});}if(document.readyState==='loading')document.addEventListener('DOMContentLoaded',run);else run();})();</script>`, safeInlineJSON(tokenMap))
	lower := strings.ToLower(rawHTML)
	if idx := strings.LastIndex(lower, "</body>"); idx >= 0 {
		return rawHTML[:idx] + snippet + rawHTML[idx:]
	}
	return rawHTML + snippet
}

// buildJSONTreeHTML builds an interactive collapsible JSON tree viewer with instant search
// and one-click JSONPath copy.
func buildJSONTreeHTML(title, rawJSON string) string {
	safeTitle := html.EscapeString(title)
	payloadJSON := safeInlineJSON(rawJSON)

	return fmt.Sprintf(`<!DOCTYPE html>
<html lang="zh-CN">
<head>
<meta charset="UTF-8" />
<title>%s</title>
<style>
  * { box-sizing: border-box; }
  html, body { margin: 0; padding: 0; height: 100%%; overflow: hidden; background: #FFFFFF; color: #1C1917; font-family: "Noto Sans SC", "Microsoft YaHei UI", sans-serif; font-size: 12px; }
  body { display: flex; flex-direction: column; }
  .tb { height: 38px; padding: 0 12px; display: flex; align-items: center; gap: 8px; background: #EFECE6; border-bottom: 1px solid #E2DDD3; flex-shrink: 0; }
  .badge { font-size: 11px; font-weight: 700; color: #8C4A12; background: #FDF6EA; border: 1px solid #E6C694; padding: 2px 7px; border-radius: 4px; }
  .search { height: 26px; width: 220px; padding: 0 9px; border: 1px solid #CEC7B9; border-radius: 5px; background: #FFFFFF; font-size: 12px; outline: none; }
  .search:focus { border-color: #B4691E; }
  .btn { height: 26px; padding: 0 9px; border-radius: 5px; border: 1px solid #CEC7B9; background: #FFFFFF; color: #1C1917; font-size: 12px; cursor: pointer; }
  .btn:hover { background: #F2EFE9; border-color: #B4691E; }
  .wrap { flex: 1; overflow: auto; padding: 14px 18px; font-family: "JetBrainsMono NF", "Cascadia Mono", Consolas, monospace; font-size: 12.5px; line-height: 1.65; user-select: text; -webkit-user-select: text; }
  .node { margin-left: 18px; border-left: 1px dashed #E2DDD3; padding-left: 8px; }
  .row { display: flex; align-items: baseline; gap: 4px; padding: 1px 4px; border-radius: 4px; }
  .row:hover { background: #FAF8F4; }
  .row.hit { background: #FEF08A; }
  .tog { display: inline-block; width: 14px; color: #736C65; cursor: pointer; user-select: none; text-align: center; }
  .k { color: #8C4A12; font-weight: 600; }
  .s { color: #047857; }
  .n { color: #2563EB; }
  .b { color: #7C3AED; font-weight: 600; }
  .null { color: #9CA3AF; font-style: italic; }
  .meta { color: #736C65; font-size: 11px; }
</style>
</head>
<body>
  <div class="tb">
    <span class="badge">JSON 结构树</span>
    <input id="q" class="search" type="search" placeholder="筛选键名或字段值…" />
    <button id="bExp" class="btn">全部展开</button>
    <button id="bCol" class="btn">全部收起</button>
    <span id="stat" class="meta" style="margin-left:auto;"></span>
  </div>
  <div id="wrap" class="wrap"></div>
<script>
(function() {
  var raw = %s;
  var wrap = document.getElementById('wrap');
  var qEl = document.getElementById('q');
  var stat = document.getElementById('stat');
  var parsed = null;
  try { parsed = JSON.parse(raw); } catch (e) {
    wrap.textContent = '';
    var pErr = document.createElement('pre');
    pErr.style.color = '#BE123C';
    pErr.textContent = 'JSON 解析失败：' + (e && e.message ? e.message : String(e));
    var pRaw = document.createElement('pre');
    pRaw.textContent = String(raw || '');
    wrap.appendChild(pErr);
    wrap.appendChild(pRaw);
    return;
  }

  function build(val, key, depth, expandAll, q) {
    var box = document.createElement('div');
    if (depth > 0) box.className = 'node';
    var isArr = Array.isArray(val);
    var isObj = val !== null && typeof val === 'object';
    var row = document.createElement('div');
    row.className = 'row';
    var hit = q && ((key !== null && String(key).toLowerCase().indexOf(q) >= 0) || (!isObj && String(val).toLowerCase().indexOf(q) >= 0));
    if (hit) row.classList.add('hit');

    if (isObj) {
      var entries = isArr ? val.map(function(v, i){ return [i, v]; }) : Object.keys(val).map(function(k){ return [k, val[k]]; });
      var open = expandAll === true ? true : expandAll === false ? (depth === 0) : (depth < 2 || !!q);
      var tog = document.createElement('span');
      tog.className = 'tog';
      tog.textContent = entries.length ? (open ? '▾' : '▸') : '·';
      row.appendChild(tog);
      if (key !== null) {
        var ke = document.createElement('span'); ke.className = 'k'; ke.textContent = JSON.stringify(String(key)) + ':'; row.appendChild(ke);
      }
      var br = document.createElement('span'); br.className = 'meta';
      br.textContent = isArr ? ('[' + entries.length + ' 项]') : ('{' + entries.length + ' 键}');
      row.appendChild(br);
      box.appendChild(row);

      var kids = document.createElement('div');
      kids.style.display = open ? 'block' : 'none';
      var rendered = false;
      function fill() {
        if (rendered) return;
        rendered = true;
        var limit = Math.min(entries.length, 500);
        for (var i = 0; i < limit; i++) kids.appendChild(build(entries[i][1], entries[i][0], depth + 1, expandAll, q));
        if (entries.length > limit) {
          var more = document.createElement('div'); more.className = 'node meta'; more.textContent = '… 其余 ' + (entries.length - limit) + ' 项已省略';
          kids.appendChild(more);
        }
      }
      if (open) fill();
      tog.onclick = function() {
        open = !open;
        if (open) fill();
        kids.style.display = open ? 'block' : 'none';
        tog.textContent = open ? '▾' : '▸';
      };
      box.appendChild(kids);
    } else {
      var sp = document.createElement('span'); sp.className = 'tog'; sp.textContent = ''; row.appendChild(sp);
      if (key !== null) {
        var ke = document.createElement('span'); ke.className = 'k'; ke.textContent = JSON.stringify(String(key)) + ':'; row.appendChild(ke);
      }
      var ve = document.createElement('span');
      if (val === null) { ve.className = 'null'; ve.textContent = 'null'; }
      else if (typeof val === 'string') { ve.className = 's'; ve.textContent = JSON.stringify(val); }
      else if (typeof val === 'number') { ve.className = 'n'; ve.textContent = String(val); }
      else if (typeof val === 'boolean') { ve.className = 'b'; ve.textContent = String(val); }
      else { ve.textContent = String(val); }
      row.appendChild(ve);
      box.appendChild(row);
    }
    return box;
  }

  function render(expandAll) {
    wrap.innerHTML = '';
    var q = (qEl.value || '').trim().toLowerCase();
    wrap.appendChild(build(parsed, null, 0, expandAll, q));
    stat.textContent = raw.length.toLocaleString() + ' 字符';
  }
  document.getElementById('bExp').onclick = function() { render(true); };
  document.getElementById('bCol').onclick = function() { render(false); };
  qEl.addEventListener('input', function() { render(null); });
  render(null);
})();
</script>
</body>
</html>`, safeTitle, payloadJSON)
}

// buildOfficeRichHTML builds an instant, fully offline high-fidelity HTML reader for
// .docx and .pptx documents with clickable amber token pills, outline navigation,
// zoom controls, and 1-click local plaintext reveal.
func buildOfficeRichHTML(title string, doc wd.RichOfficeDoc, tokenMap map[string]string, isRedacted bool) string {
	safeTitle := html.EscapeString(title)
	tokMapJSON := safeInlineJSON(tokenMap)
	tocJSON := safeInlineJSON(doc.TOC)
	kindLabel := "Word 极速排版"
	bodyClass := "kind-word"
	if doc.Kind == "ppt" {
		kindLabel = "PPT 极速排版"
		bodyClass = "kind-ppt"
	}
	if isRedacted {
		if doc.Kind == "ppt" {
			kindLabel = "PPT 极速脱敏排版"
		} else {
			kindLabel = "Word 极速脱敏排版"
		}
	}
	metaParts := []string{}
	if doc.SlideCount > 0 {
		metaParts = append(metaParts, fmt.Sprintf("%d 页幻灯片", doc.SlideCount))
	}
	if doc.ImageCount > 0 {
		metaParts = append(metaParts, fmt.Sprintf("%d 张插图", doc.ImageCount))
	}
	if isRedacted {
		metaParts = append(metaParts, fmt.Sprintf("已脱敏 %d 处", doc.HitCount))
	}
	metaBadge := html.EscapeString(strings.Join(metaParts, " · "))

	return fmt.Sprintf(`<!DOCTYPE html>
<html lang="zh-CN">
<head>
<meta charset="UTF-8" />
<title>%s</title>
<style>
  * { box-sizing: border-box; }
  html, body { margin: 0; padding: 0; height: 100%%; overflow: hidden; background: #F4F2ED; color: #1C1917; font-family: "Noto Sans SC", "Microsoft YaHei UI", -apple-system, BlinkMacSystemFont, sans-serif; }
  body { display: flex; flex-direction: column; }
  .bar {
    height: 38px; flex: 0 0 auto; display: flex; align-items: center; gap: 8px;
    padding: 0 14px; background: #FAF9F6; border-bottom: 1px solid #E5E0D8;
    font-size: 12px; color: #57534E; user-select: none;
  }
  .pill {
    display: inline-flex; align-items: center; height: 22px; padding: 0 8px; border-radius: 4px;
    background: #FFFBEB; border: 1px solid #F3D19E; color: #92400E; font-size: 11px; font-weight: 600;
  }
  .meta { color: #78716C; font-size: 11px; white-space: nowrap; overflow: hidden; text-overflow: ellipsis; }
  .spacer { flex: 1; }
  .btn {
    height: 24px; padding: 0 9px; border-radius: 5px; border: 1px solid #DED8CE;
    background: #FFFFFF; color: #292524; font-size: 11px; font-weight: 500; cursor: pointer;
    display: inline-flex; align-items: center; gap: 4px;
  }
  .btn:hover { background: #F5F3EE; border-color: #C7BEB0; }
  .btn.active { background: #EEF2FF; border-color: #818CF8; color: #312E81; }
  .zoom { min-width: 40px; text-align: center; font-family: "JetBrainsMono NF", Consolas, monospace; font-size: 11px; color: #57534E; }
  .shell { flex: 1; min-height: 0; display: flex; overflow: hidden; }
  .toc {
    width: 228px; flex: 0 0 228px; overflow-y: auto; background: #FAF9F6;
    border-right: 1px solid #E5E0D8; padding: 12px 10px;
  }
  .toc.hidden { display: none; }
  .toc-title { font-size: 11px; font-weight: 600; color: #78716C; padding: 0 8px 8px; letter-spacing: .04em; }
  .toc-item {
    display: block; padding: 5px 8px; border-radius: 5px; font-size: 12px; color: #44403C;
    text-decoration: none; line-height: 1.4; white-space: nowrap; overflow: hidden; text-overflow: ellipsis;
  }
  .toc-item:hover { background: #EFECE6; color: #1C1917; }
  .toc-l2 { padding-left: 18px; font-size: 11.5px; color: #57534E; }
  .toc-l3 { padding-left: 28px; font-size: 11px; color: #78716C; }
  .toc-l4, .toc-l5, .toc-l6 { padding-left: 36px; font-size: 11px; color: #78716C; }
  .stage { flex: 1; min-width: 0; overflow-y: auto; padding: 24px 28px 56px; scroll-behavior: smooth; }
  .paper {
    max-width: 860px; margin: 0 auto; background: #FFFFFF; border: 1px solid #E5E0D8;
    border-radius: 8px; box-shadow: 0 2px 12px rgba(28,25,23,0.05);
    padding: 40px 50px 52px; font-size: 14px; line-height: 1.78; color: #1C1917;
    word-break: break-word;
  }
  .kind-ppt .paper {
    max-width: 920px; background: transparent; border: none; box-shadow: none; padding: 0;
  }
  .paper h1 { font-size: 1.65em; font-weight: 700; margin: 0.9em 0 0.45em; padding-bottom: 6px; border-bottom: 1px solid #ECE7DF; color: #141210; line-height: 1.35; }
  .paper h2 { font-size: 1.35em; font-weight: 700; margin: 1.1em 0 0.4em; color: #1C1917; line-height: 1.4; }
  .paper h3 { font-size: 1.14em; font-weight: 600; margin: 0.95em 0 0.35em; color: #292524; line-height: 1.45; }
  .paper h4, .paper h5, .paper h6 { font-size: 1.02em; font-weight: 600; margin: 0.8em 0 0.3em; color: #44403C; }
  .paper p { margin: 0.42em 0; }
  .paper p.fc-empty { margin: 0.35em 0; height: 6px; }
  .paper ul.fc-list, .paper ol.fc-list { margin: 0.45em 0 0.65em; padding-left: 24px; }
  .paper li { margin: 0.25em 0; }
  .paper code {
    font-family: "JetBrainsMono NF", Consolas, monospace; font-size: 0.9em;
    background: #F5F2EC; padding: 1px 5px; border-radius: 3px; color: #7C2D12;
  }
  .paper a.fc-link { color: #1D4ED8; text-decoration: underline; }
  .paper hr.fc-rule { border: none; border-top: 1px solid #E5E0D8; margin: 16px 0; }
  .paper hr.fc-page-break { border: none; border-top: 1px dashed #D6CFC3; margin: 26px 0; }
  .fc-tbl-wrap { width: 100%%; overflow-x: auto; margin: 14px 0; }
  table.fc-tbl { width: 100%%; border-collapse: collapse; font-size: 13px; line-height: 1.55; }
  table.fc-tbl th, table.fc-tbl td {
    border: 1px solid #DCD6CC; padding: 6px 10px; vertical-align: top; text-align: left;
  }
  table.fc-tbl th { background: #F7F5F0; font-weight: 600; color: #1C1917; }
  table.fc-tbl td p, table.fc-tbl th p { margin: 0.18em 0; }
  .fc-img { max-width: 100%%; height: auto; display: inline-block; margin: 8px 4px; border-radius: 4px; border: 1px solid #ECE7DF; }
  .fc-img-ph {
    display: inline-block; padding: 2px 8px; border-radius: 4px; background: #F5F3EE;
    border: 1px dashed #C7BEB0; color: #78716C; font-size: 12px;
  }
  .fc-slide {
    background: #FFFFFF; border: 1px solid #E5E0D8; border-radius: 10px;
    box-shadow: 0 2px 10px rgba(28,25,23,0.06); margin-bottom: 22px; overflow: hidden;
  }
  .fc-slide-hd {
    padding: 7px 16px; background: #FAF9F6; border-bottom: 1px solid #ECE7DF;
    font-size: 11px; font-weight: 600; color: #78716C; display: flex; justify-content: space-between;
  }
  .fc-slide-bd { padding: 26px 34px 30px; min-height: 200px; }
  .fc-slide-title { font-size: 1.45em !important; border: none !important; margin: 0 0 14px !important; color: #141210; }
  .fc-slide-sub { font-size: 1.08em; color: #57534E; margin: 0 0 14px; }
  .fc-slide-p { margin: 0.42em 0; }
  .fc-slide-fig { margin: 12px 0; text-align: center; }
  .fc-slide-empty { color: #A8A29E; font-style: italic; }
  .fc-slide-notes {
    padding: 10px 18px; background: #FAF8F3; border-top: 1px dashed #E5E0D8;
    font-size: 12px; color: #57534E; line-height: 1.6;
  }
  .fc-tok {
    display: inline-flex; align-items: center; padding: 0 5px; margin: 0 1px; border-radius: 4px;
    background: #FFFBEB; border: 1px solid #F59E0B; color: #92400E;
    font-family: "JetBrainsMono NF", Consolas, monospace; font-size: 0.88em; font-weight: 600;
    cursor: pointer; vertical-align: baseline; transition: background .12s;
  }
  .fc-tok:hover { background: #FEF3C7; }
  .fc-tok.revealed { background: #EEF2FF; border-color: #6366F1; color: #312E81; font-family: inherit; }
  @media (max-width: 780px) {
    .toc { display: none; }
    .paper { padding: 24px 20px 36px; }
  }
</style>
</head>
<body class="%s">
  <div class="bar">
    <button id="bToc" class="btn" style="display:none;">目录</button>
    <span class="pill">%s</span>
    <span class="meta">%s</span>
    <span class="spacer"></span>
    <button id="bRevealAll" class="btn" style="display:none;">展开全部原文</button>
    <button id="bZOut" class="btn">A−</button>
    <span id="zLbl" class="zoom">100%%</span>
    <button id="bZIn" class="btn">A+</button>
  </div>
  <div class="shell">
    <aside id="toc" class="toc hidden"></aside>
    <main class="stage">
      <article id="paper" class="paper">%s</article>
    </main>
  </div>
<script>
(function() {
  var tokenMap = %s || {};
  var tocItems = %s || [];
  var isRedacted = %t;
  var tokRe = /(⟪[^⟪⟫\r\n]{1,64}⟫)/g;
  var paper = document.getElementById('paper');
  var tocEl = document.getElementById('toc');
  var bToc = document.getElementById('bToc');
  var bReveal = document.getElementById('bRevealAll');
  var zLbl = document.getElementById('zLbl');
  var zoomPct = 100;
  var allRevealed = false;
  var pills = [];

  if (tocItems.length > 0) {
    bToc.style.display = 'inline-flex';
    var h = document.createElement('div');
    h.className = 'toc-title';
    h.textContent = '文档目录 (' + tocItems.length + ')';
    tocEl.appendChild(h);
    tocItems.forEach(function(it) {
      var a = document.createElement('a');
      a.className = 'toc-item toc-l' + Math.min(Math.max(it.level || 1, 1), 6);
      a.href = '#' + it.id;
      a.textContent = it.title || it.id;
      a.title = it.title || '';
      tocEl.appendChild(a);
    });
    if (tocItems.length >= 2 && window.innerWidth >= 900) {
      tocEl.classList.remove('hidden');
      bToc.classList.add('active');
    }
    bToc.onclick = function() {
      var hidden = tocEl.classList.toggle('hidden');
      bToc.classList.toggle('active', !hidden);
    };
  }

  function tokenBase(tok) {
    var m = /^⟪([A-Z]+_\d{3,})(?:_\d{2,})?⟫$/.exec(tok);
    if (m) return m[1];
    var sm = /^⟪([^⟪⟫_\r\n]+)_\d{2,}⟫$/.exec(tok);
    return sm ? sm[1] : '';
  }

  if (isRedacted) {
    var walker = document.createTreeWalker(paper, NodeFilter.SHOW_TEXT, null);
    var nodes = [];
    var n;
    while ((n = walker.nextNode())) {
      if (n.nodeValue && n.nodeValue.indexOf('⟪') >= 0) nodes.push(n);
    }
    nodes.forEach(function(tn) {
      var frag = document.createDocumentFragment();
      tn.nodeValue.split(tokRe).forEach(function(seg) {
        if (!seg) return;
        if (seg.charAt(0) === '⟪' && seg.charAt(seg.length - 1) === '⟫') {
          var sp = document.createElement('span');
          sp.className = 'fc-tok';
          sp.textContent = seg;
          sp.dataset.tok = seg;
          var orig = tokenMap[seg] || '';
          if (orig) {
            sp.dataset.orig = orig;
            var base = tokenBase(seg);
            var isAlias = /^⟪[A-Z]+_\d{3,}_\d{2,}⟫$/.test(seg) || /^⟪[^⟪⟫_\r\n]+_\d{2,}⟫$/.test(seg);
            sp.title = (isAlias && base ? ('同组实体 [' + base + '] · ') : '') + '真实明文：' + orig + '（点击切换）';
            sp.onclick = function(ev) {
              ev.stopPropagation();
              var r = sp.classList.toggle('revealed');
              sp.textContent = r ? orig : seg;
            };
            pills.push(sp);
          }
          frag.appendChild(sp);
        } else {
          frag.appendChild(document.createTextNode(seg));
        }
      });
      if (tn.parentNode) tn.parentNode.replaceChild(frag, tn);
    });
    if (pills.length > 0) {
      bReveal.style.display = 'inline-flex';
      bReveal.onclick = function() {
        allRevealed = !allRevealed;
        pills.forEach(function(sp) {
          sp.classList.toggle('revealed', allRevealed);
          sp.textContent = allRevealed ? sp.dataset.orig : sp.dataset.tok;
        });
        bReveal.classList.toggle('active', allRevealed);
        bReveal.textContent = allRevealed ? '恢复脱敏显示' : '展开全部原文';
      };
    }
  }

  function applyZoom() {
    paper.style.fontSize = (14 * zoomPct / 100).toFixed(1) + 'px';
    zLbl.textContent = zoomPct + '%%';
  }
  document.getElementById('bZOut').onclick = function() { if (zoomPct > 70) { zoomPct -= 10; applyZoom(); } };
  document.getElementById('bZIn').onclick = function() { if (zoomPct < 160) { zoomPct += 10; applyZoom(); } };
})();
</script>
</body>
</html>`, safeTitle, bodyClass, html.EscapeString(kindLabel), metaBadge, doc.BodyHTML, tokMapJSON, tocJSON, isRedacted)
}
