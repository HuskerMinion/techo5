package setup

import "io"

// The page's one script of its own, written once at the foot of a page. Nothing on the page needs it:
// every form posts and comes back the same without it, which is what a browser with script turned off
// gets.

// busy marks a form whose answer takes a while, with what to say beside its button while it is on its
// way (say is the words' key, one of the busy ones below): joining a network holds the request for up to a minute, and a page that only sat there got its
// button pressed again. It is an attribute on the form's own tag and nothing else, so the form is the
// same form without the script.
func busy(say string) string {
	return ` data-busy="` + trAttr(say) + `"`
}

// What the forms that take a while say: the keys of the words, which busy reads in the page's language.
const (
	busyWifi      = "web_script_busy_wifi"
	busyTailscale = "web_script_busy_tailscale"
	busySound     = "web_script_busy_sound"
	busyPack      = "web_script_busy_pack"
	busyInstall   = "web_script_busy_install"
	busyCheck     = "web_script_busy_check"
	busyReolink   = "web_script_busy_reolink"
	busyImmich    = "web_script_busy_immich"
	busyLook      = "web_script_busy_look"
	busyTrainer   = "web_script_busy_trainer"
	busyRestore   = "web_script_busy_restore"
	busyLibrary   = "web_script_busy_library"
)

// pageScript is the script. On the submit of a form marked busy it puts the form's words beside the
// button that was pressed, and then turns that button off: after the form's fields have been gathered,
// since a button turned off before then would not send its own name with them. A page come back to by
// the browser's Back button is shown as it was left, so the buttons are turned on again there.
//
// It also gives the Show box beside a secret (secret.go) its use: ticked, the field is shown as it is
// typed. The boxes are drawn hidden and brought out here, so there is none where it would do nothing.
// A field being shown is put back before its form is sent, so that the browser, which remembers what
// was typed into an ordinary field to offer it again, is not handed a password as one.
//
// And it puts a refused form back as it was typed (stash.go): the form that saves what the kept one
// did, and whose hidden fields (which alarm, which page) match it, gets its fields' values again. A box
// that was not ticked is not sent, so a box missing from what was kept is not ticked. A secret, a file
// and a hidden field are never touched: secrets are not kept, and the hidden fields are the page's.
//
// It brings out the Close button on an opened add-on catalog row (addonCloseButton), which shuts the
// row again.
//
// On an available add-on's install form (addons.go), it moves the warning and its box into a modal
// dialog opened by Install, so the catalog reads as a list rather than repeated warnings. Ticking the
// box closes the dialog and submits the form; Cancel or Escape closes it with the box unticked. Where
// the browser has no dialog modal support, or script is off, the warning stays inline in the form.
//
// In the swipe rotation list (screen.go), it handles the Up and Down buttons in place so reordering
// does not reload the page; without script those buttons submit the form and save the new order.
func pageScript(w io.Writer) {
	_, _ = io.WriteString(w, `<script>
(function(){
 var d=document.getElementById('refill');if(!d)return;
 var k;try{k=JSON.parse(d.textContent)}catch(e){return}
 var v=k.fields||{},form=null;
 document.querySelectorAll('form').forEach(function(f){
  if(form)return;
  var w=f.querySelector('input[type=hidden][name=what]');if(!w||w.value!==k.what)return;
  var same=true;
  f.querySelectorAll('input[type=hidden]').forEach(function(h){
   if(h.name&&h.name!=='token'&&h.name!=='what'&&v[h.name]&&v[h.name].indexOf(h.value)<0)same=false;
  });
  if(same)form=f;
 });
 if(!form)return;
 var n={};
 Array.prototype.forEach.call(form.elements,function(e){
  var t=(e.type||'').toLowerCase();
  if(!e.name||t==='hidden'||t==='password'||t==='file'||t==='submit'||t==='button'||e.tagName==='BUTTON')return;
  var x=v[e.name];
  if(t==='checkbox'||t==='radio'){e.checked=!!x&&x.indexOf(e.value)>=0;return}
  if(!x)return;
  if(e.tagName==='SELECT'&&e.multiple){Array.prototype.forEach.call(e.options,function(o){o.selected=x.indexOf(o.value)>=0});return}
  var i=n[e.name]||0;n[e.name]=i+1;
  if(i<x.length)e.value=x[i];
 });
})();
document.querySelectorAll('button.addon-close').forEach(function(b){
 var row=b.closest&&b.closest('details');if(!row)return;
 b.hidden=false;
 b.addEventListener('click',function(){
  row.open=false;
  var s=row.querySelector('summary');if(s&&s.scrollIntoView)s.scrollIntoView({block:'nearest'});
 });
});
(function(){
 var warns=document.querySelectorAll('form .addon-warn');
 if(!warns.length||!window.HTMLDialogElement||!HTMLDialogElement.prototype.showModal)return;
 warns.forEach(function(warn){
  var f=warn.closest?warn.closest('form'):warn.parentNode;
  if(!f||f.tagName!=='FORM')return;
  var box=warn.querySelector('input[type=checkbox][name=understood]');
  var btn=f.querySelector('button[type=submit]');
  if(!box||!btn)return;
  var dlg=document.createElement('dialog');
  dlg.className='addon-dlg';
  warn.parentNode.insertBefore(dlg,warn);
  dlg.appendChild(warn);
  var act=document.createElement('p');
  act.className='btns';
  var cancel=document.createElement('button');
  cancel.type='button';
  cancel.className='quiet';
  cancel.textContent=warn.getAttribute('data-cancel')||'';
  act.appendChild(cancel);
  dlg.appendChild(act);
  var go=false;
  btn.addEventListener('click',function(e){
   e.preventDefault();
   go=false;
   box.checked=false;
   dlg.showModal();
  });
  box.addEventListener('change',function(){
   if(!box.checked)return;
   go=true;
   dlg.close();
   if(f.requestSubmit)f.requestSubmit();else f.submit();
  });
  cancel.addEventListener('click',function(){
   box.checked=false;
   dlg.close();
  });
  dlg.addEventListener('close',function(){
   if(!go)box.checked=false;
  });
 });
})();
document.querySelectorAll('ul.swipe-list').forEach(function(list){
 function sync(){
  var rows=list.querySelectorAll('li.swipe-row');
  rows.forEach(function(r,i){
   var u=r.querySelector('button.swipe-up'),d=r.querySelector('button.swipe-down');
   if(u)u.disabled=i===0;
   if(d)d.disabled=i===rows.length-1;
  });
 }
 list.addEventListener('click',function(e){
  var b=e.target&&e.target.closest&&e.target.closest('button.swipe-up,button.swipe-down');
  if(!b||b.disabled)return;
  var r=b.closest('li.swipe-row');if(!r)return;
  e.preventDefault();
  if(b.classList.contains('swipe-up')){
   var p=r.previousElementSibling;
   if(p)list.insertBefore(r,p);
  }else{
   var n=r.nextElementSibling;
   if(n)list.insertBefore(n,r);
  }
  sync();
  if(!b.disabled)b.focus();
  else{
   var alt=r.querySelector(b.classList.contains('swipe-up')?'button.swipe-down':'button.swipe-up');
   if(alt&&!alt.disabled)alt.focus();
  }
 });
});
function secretOf(c){return document.getElementById(c.getAttribute('data-show'))}
document.querySelectorAll('input[data-show]').forEach(function(c){
 var i=secretOf(c);if(!i)return;
 c.checked=false;c.parentNode.hidden=false;
 c.addEventListener('change',function(){i.type=c.checked?'text':'password'});
});
document.addEventListener('submit',function(e){
 var f=e.target;
 if(f.querySelectorAll)f.querySelectorAll('input[data-show]').forEach(function(c){
  var i=secretOf(c);if(i)i.type='password';c.checked=false;
 });
 var say=f.getAttribute&&f.getAttribute('data-busy');
 if(!say||e.defaultPrevented)return;
 var b=e.submitter||f.querySelector('button[type=submit]');
 if(!b||b.disabled)return;
 var s=document.createElement('span');
 s.className='note busy';s.setAttribute('role','status');s.textContent=say;
 b.insertAdjacentElement('afterend',s);
 setTimeout(function(){b.disabled=true},0);
});
window.addEventListener('pageshow',function(){
 document.querySelectorAll('span.busy').forEach(function(s){
  var b=s.previousElementSibling;if(b)b.disabled=false;s.remove();
 });
});
</script>`)
}
