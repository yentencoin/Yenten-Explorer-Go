(function () {
  try {
    if (localStorage.getItem('ytn-theme') === 'dark') {
      document.documentElement.setAttribute('data-theme', 'dark');
    }
  } catch (e) {}
})();
