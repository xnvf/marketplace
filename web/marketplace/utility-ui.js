(function(){
  function markActiveClick(ev){
    var target=ev.target&&ev.target.closest&&ev.target.closest('button,.btn,.nav-item,.menu-item,.nav-btn,.pool-tab,.tab,.ops-tab,a');
    if(!target||window.matchMedia&&window.matchMedia('(prefers-reduced-motion: reduce)').matches)return;
    target.classList.add('ui-pressing');
    setTimeout(function(){target.classList.remove('ui-pressing')},160);
  }
  document.addEventListener('click',markActiveClick,true);
})();
