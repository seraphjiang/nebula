// Theme switch for the prototypes only: ?theme=dark|light, otherwise the OS preference; the button toggles.
(function(){var p=new URLSearchParams(location.search).get('theme');if(p)document.documentElement.dataset.theme=p;
document.addEventListener('click',function(e){var b=e.target.closest('[data-toggle-theme]');if(b){var d=document.documentElement;d.dataset.theme=d.dataset.theme==='dark'?'light':'dark';}});})();
