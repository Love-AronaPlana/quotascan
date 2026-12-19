// Applies the saved theme before the page paints, so there is no flash of
// the wrong color scheme. Loaded synchronously in <head> by every page.
(function () {
  var KEY = 'qs-theme';
  var LABEL = { auto: '主题：跟随系统', light: '主题：浅色', dark: '主题：深色' };
  var mode = 'auto';
  try {
    var stored = window.localStorage.getItem(KEY);
    if (stored === 'light' || stored === 'dark') mode = stored;
  } catch (e) { /* storage is unavailable in private mode */ }
  var mq = window.matchMedia('(prefers-color-scheme: dark)');

  function paintToggles() {
    var nodes = document.querySelectorAll('[data-theme-toggle]');
    for (var i = 0; i < nodes.length; i++) {
      // Inside #root the React application owns the attributes.
      if (nodes[i].closest('#root')) continue;
      nodes[i].setAttribute('data-theme-mode', mode);
      nodes[i].setAttribute('aria-label', LABEL[mode] + '，点击切换');
      nodes[i].setAttribute('title', LABEL[mode]);
    }
  }

  function apply() {
    var resolved = mode === 'auto' ? (mq.matches ? 'dark' : 'light') : mode;
    document.documentElement.setAttribute('data-theme', resolved);
    document.documentElement.setAttribute('data-theme-mode', mode);
    paintToggles();
  }

  function cycle() {
    mode = mode === 'auto' ? 'light' : mode === 'light' ? 'dark' : 'auto';
    try { window.localStorage.setItem(KEY, mode); } catch (e) { /* ignore */ }
    apply();
    return mode;
  }

  apply();
  if (mq.addEventListener) mq.addEventListener('change', apply);

  // The server-rendered pages have no bundle, so their toggle is wired here.
  document.addEventListener('DOMContentLoaded', function () {
    paintToggles();
    var nodes = document.querySelectorAll('[data-theme-toggle]');
    for (var i = 0; i < nodes.length; i++) {
      if (nodes[i].closest('#root')) continue;
      nodes[i].addEventListener('click', cycle);
    }
  });

  window.__qsTheme = {
    cycle: cycle,
    mode: function () { return mode; },
    label: function () { return LABEL[mode]; },
  };
})();
