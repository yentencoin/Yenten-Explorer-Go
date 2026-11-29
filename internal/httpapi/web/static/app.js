(function () {
  var root = document.documentElement;
  var KEY = 'ytn-theme';

  function applyTheme(t) {
    if (t === 'dark') { root.setAttribute('data-theme', 'dark'); }
    else { root.removeAttribute('data-theme'); }
  }

  var toggle = document.getElementById('theme-toggle');
  if (toggle) {
    toggle.addEventListener('click', function () {
      var dark = root.getAttribute('data-theme') === 'dark';
      var next = dark ? 'light' : 'dark';
      try { localStorage.setItem(KEY, next); } catch (e) {}
      applyTheme(next);
    });
  }

  var navToggle = document.getElementById('nav-toggle');
  var nav = document.getElementById('main-nav');
  if (navToggle && nav) {
    navToggle.addEventListener('click', function () {
      nav.classList.toggle('open');
    });
  }

  // Copy-to-clipboard for hashes/addresses marked .copyable.
  document.addEventListener('click', function (e) {
    var el = e.target.closest ? e.target.closest('.copyable') : null;
    if (!el) return;
    var text = el.getAttribute('data-copy') || el.textContent.trim();
    var done = function () {
      el.classList.add('copied');
      var old = el.getAttribute('title');
      el.setAttribute('title', 'Copied!');
      setTimeout(function () {
        el.classList.remove('copied');
        if (old) { el.setAttribute('title', old); } else { el.removeAttribute('title'); }
      }, 1200);
    };
    if (navigator.clipboard && navigator.clipboard.writeText) {
      navigator.clipboard.writeText(text).then(done).catch(function () {});
    } else {
      var ta = document.createElement('textarea');
      ta.value = text;
      ta.style.position = 'fixed';
      ta.style.opacity = '0';
      document.body.appendChild(ta);
      ta.select();
      try { document.execCommand('copy'); } catch (err) {}
      document.body.removeChild(ta);
      done();
    }
  });
})();
