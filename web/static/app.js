// Hookcast — small client-side glue.
// Handles: theme persistence, theme toggle, htmx-driven toasts.
(function () {
  if (window.__hookcastInit) return;
  window.__hookcastInit = true;

  const THEME_KEY = 'hookcast-theme';

  function applyTheme(t) {
    document.documentElement.setAttribute('data-theme', t === 'light' ? 'light' : 'dark');
  }

  function initThemeToggle() {
    const btn = document.getElementById('theme-toggle');
    if (!btn) return;
    btn.addEventListener('click', function () {
      const current = document.documentElement.getAttribute('data-theme') || 'dark';
      const next = current === 'dark' ? 'light' : 'dark';
      try { localStorage.setItem(THEME_KEY, next); } catch (e) {}
      applyTheme(next);
    });
  }

  function initBootTheme() {
    let saved = null;
    try { saved = localStorage.getItem(THEME_KEY); } catch (e) {}
    applyTheme(saved || 'dark');
  }

  function toast(message, kind) {
    const container = document.getElementById('toasts');
    if (!container) return;
    const el = document.createElement('div');
    el.className = 'toast' + (kind ? ' toast-' + kind : '');
    el.textContent = message;
    container.appendChild(el);
    setTimeout(function () {
      el.style.transition = 'opacity 200ms ease';
      el.style.opacity = '0';
      setTimeout(function () { el.remove(); }, 220);
    }, 3500);
  }

  function initCopyButtons() {
    document.addEventListener('click', function (evt) {
      const btn = evt.target.closest('.copy-btn');
      if (!btn) return;
      const text = btn.getAttribute('data-copy');
      if (!text) return;
      const done = function () {
        const original = btn.textContent;
        btn.textContent = 'copied';
        btn.classList.add('copied');
        setTimeout(function () {
          btn.textContent = original;
          btn.classList.remove('copied');
        }, 1500);
      };
      const fallback = function () {
        const ta = document.createElement('textarea');
        ta.value = text;
        ta.setAttribute('readonly', '');
        ta.style.position = 'absolute';
        ta.style.left = '-9999px';
        document.body.appendChild(ta);
        ta.select();
        try { document.execCommand('copy'); } catch (e) {}
        document.body.removeChild(ta);
        done();
      };
      if (navigator.clipboard && navigator.clipboard.writeText) {
        navigator.clipboard.writeText(text).then(done).catch(fallback);
      } else {
        fallback();
      }
    });
  }

  // Before HTMX swaps a buffer table, save scroll position and which entries
  // are expanded. After the swap settles, restore both so the page stays put.
  function initBufferStatePreservation() {
    var openKeys = new Set();
    var savedScrollY = null;

    document.addEventListener('htmx:beforeSwap', function (evt) {
      var target = evt.detail && evt.detail.target;
      if (!target || target.id !== 'buffer-table') return;
      savedScrollY = window.scrollY;
      openKeys = new Set();
      target.querySelectorAll('details[open][data-key]').forEach(function (el) {
        openKeys.add(el.getAttribute('data-key'));
      });
    });

    document.addEventListener('htmx:afterSettle', function (evt) {
      var target = evt.detail && evt.detail.target;
      if (!target || target.id !== 'buffer-table') return;
      if (openKeys.size > 0) {
        target.querySelectorAll('details[data-key]').forEach(function (el) {
          if (openKeys.has(el.getAttribute('data-key'))) {
            el.setAttribute('open', '');
          }
        });
        openKeys = new Set();
      }
      if (savedScrollY !== null) {
        window.scrollTo(0, savedScrollY);
        savedScrollY = null;
      }
    });
  }

  function init() {
    initBootTheme();
    initThemeToggle();
    initCopyButtons();
    initBufferStatePreservation();
  }

  if (document.readyState === 'loading') {
    document.addEventListener('DOMContentLoaded', init);
  } else {
    init();
  }

  document.body && document.body.addEventListener('htmx:responseError', function (evt) {
    toast('Request failed: ' + (evt.detail.xhr && evt.detail.xhr.status), 'error');
  });

  window.hookcastToast = toast;
})();
