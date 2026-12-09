//go:build remarkablebridge

package main

// remarkableBridgePageHTML is the bridge's reMarkable page. API calls use
// /remarkable/api/… (the hub proxies /remarkable/… over MQTT).
const remarkableBridgePageHTML = `<!DOCTYPE html>
<html lang="en">
<head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width,initial-scale=1">
<base href="/remarkable/">
<title>reMarkable</title>
<style>
*{box-sizing:border-box}
body{font-family:system-ui,-apple-system,sans-serif;margin:0;padding:1rem 1.25rem;background:#f8f9fa;color:#222}
h3{margin:0 0 .5rem}
p.hint{color:#666;font-size:.85rem;margin:.25rem 0 1rem}
.card{background:#fff;border:1px solid #ddd;border-radius:8px;padding:1rem;margin-bottom:1rem}
.row{display:flex;align-items:center;gap:.6rem;padding:.5rem .25rem;border-bottom:1px solid #eee;flex-wrap:wrap}
.row:last-child{border-bottom:none}
.name{font-weight:500}
.host{color:#888;font-size:.85rem}
.badge{font-size:.75rem;padding:.1rem .45rem;border-radius:4px}
.online{background:#d4edda;color:#155724}.offline{background:#eee;color:#666}
.actions{margin-left:auto;display:flex;gap:.4rem}
.result{flex-basis:100%;font-size:.85rem}
.ok{color:#155724}.error{color:#dc3545}
.empty{color:#888;font-size:.9rem}
select{padding:.35rem .5rem;border:1px solid #ccc;border-radius:4px;font-size:.9rem;max-width:100%}
input{padding:.35rem .5rem;border:1px solid #ccc;border-radius:4px;font-size:.9rem}
button{padding:.35rem .7rem;border:1px solid #ccc;border-radius:4px;background:#fff;cursor:pointer;font-size:.85rem}
button.primary{background:#0d6efd;border-color:#0d6efd;color:#fff}
form{display:flex;gap:.5rem;flex-wrap:wrap;align-items:center}
</style>
</head>
<body>
<h3>reMarkable Paper Pro</h3>
<p class="hint">Photos sent to a tablet replace its power-off screen. The tablet needs rm-print installed,
and the SSH key chosen below in the tablet's <code>/home/root/.ssh/authorized_keys</code>.
A tablet only shows as online while it is awake on Wi-Fi.</p>
<div class="card">
  <form onsubmit="saveKey(event)">
    <label for="key">SSH key</label>
    <select id="key"><option value="">Loading…</option></select>
    <button class="primary" type="submit">Use this key</button>
  </form>
  <p class="hint" id="key-hint" style="margin:.5rem 0 0"></p>
  <p id="key-result" class="result"></p>
</div>
<div class="card"><div id="list"><p class="empty">Loading…</p></div></div>
<div class="card">
  <form onsubmit="addTablet(event)">
    <input id="name" placeholder="Name (optional)">
    <input id="host" placeholder="remarkable.lan">
    <button class="primary" type="submit">Add tablet</button>
  </form>
  <p id="add-error" class="error"></p>
</div>
<script>
async function load(){
  const el=document.getElementById('list');
  try{
    const r=await fetch('/remarkable/api/tablets');
    if(!r.ok) throw new Error(await r.text());
    const j=await r.json();
    document.getElementById('host').placeholder=j.default_host;
    const ts=j.tablets||[];
    if(!ts.length){ el.innerHTML='<p class="empty">No tablets yet. Add one below.</p>'; return; }
    el.innerHTML=ts.map(t=>{
      const id=escAttr(t.id);
      return '<div class="row" id="row-'+id+'">'+
        '<span class="name">'+escHtml(t.name)+'</span>'+
        '<span class="host">'+escHtml(t.host)+'</span>'+
        '<span class="badge '+(t.online?'online">online':'offline">offline')+'</span>'+
        '<span class="actions">'+
          '<button data-id="'+id+'" onclick="checkTablet(this)">Check SSH</button>'+
          '<button data-id="'+id+'" onclick="removeTablet(this)">Remove</button>'+
        '</span>'+
        '<span class="result" id="res-'+id+'"></span>'+
        '</div>';
    }).join('');
  }catch(e){
    el.innerHTML='<p class="error">Failed to load tablets: '+escHtml(e.message)+'</p>';
  }
}
async function addTablet(ev){
  ev.preventDefault();
  const err=document.getElementById('add-error');
  err.textContent='';
  try{
    const r=await fetch('/remarkable/api/tablets',{method:'POST',headers:{'Content-Type':'application/json'},
      body:JSON.stringify({name:document.getElementById('name').value,host:document.getElementById('host').value})});
    if(!r.ok) throw new Error(await r.text());
    document.getElementById('name').value='';
    document.getElementById('host').value='';
    load();
  }catch(e){ err.textContent=e.message; }
}
async function checkTablet(btn){
  const id=btn.dataset.id, res=document.getElementById('res-'+id);
  btn.disabled=true; res.className='result'; res.textContent='Checking…';
  try{
    const r=await fetch('/remarkable/api/tablets/'+encodeURIComponent(id)+'/check',{method:'POST'});
    if(!r.ok) throw new Error(await r.text());
    const j=await r.json();
    res.className='result '+(j.ok?'ok':'error');
    res.textContent=j.ok?'SSH works and rm-print\'s screens folder is there.':j.error;
  }catch(e){ res.className='result error'; res.textContent=e.message; }
  finally{ btn.disabled=false; }
}
async function removeTablet(btn){
  if(!confirm('Remove this tablet from Joyous? (The tablet keeps the image it shows.)')) return;
  try{
    const r=await fetch('/remarkable/api/tablets/'+encodeURIComponent(btn.dataset.id),{method:'DELETE'});
    if(!r.ok) throw new Error(await r.text());
    load();
  }catch(e){ alert('Remove failed: '+e.message); }
}
let keyList=[];
async function loadKeys(){
  const sel=document.getElementById('key');
  try{
    const r=await fetch('/remarkable/api/settings');
    if(!r.ok) throw new Error(await r.text());
    const j=await r.json();
    keyList=j.keys||[];
    const cur=j.ssh_identity||'';
    let opts='<option value="">ssh\'s defaults (~/.ssh/id_*, agent)</option>';
    keyList.forEach(k=>{
      const rsa=k.type==='ssh-rsa';
      opts+='<option value="'+escAttr(k.path)+'">'+escHtml(k.name+' ('+keyTypeLabel(k.type)+')'+(rsa?' – the tablet may refuse RSA':''))+'</option>';
    });
    if(cur&&!keyList.some(k=>k.path===cur)) opts+='<option value="'+escAttr(cur)+'">'+escHtml(cur)+'</option>';
    sel.innerHTML=opts;
    sel.value=cur;
    sel.onchange=keyHint;
    keyHint();
  }catch(e){
    sel.innerHTML='<option value="">(could not list keys)</option>';
    document.getElementById('key-result').className='result error';
    document.getElementById('key-result').textContent=e.message;
  }
}
function keyTypeLabel(t){ return t.replace(/^ssh-/,'').replace(/^ecdsa-sha2-/,'ecdsa ').toUpperCase(); }
function keyHint(){
  const v=document.getElementById('key').value, k=keyList.find(k=>k.path===v);
  document.getElementById('key-hint').innerHTML=k?
    'Add <code>'+escHtml(k.path)+'.pub</code>'+(k.comment?' ('+escHtml(k.comment)+')':'')+' to the tablet. The tablet\'s SSH server (dropbear) refuses RSA keys, so use ed25519.':
    'ssh tries this user\'s default keys. Choose a key to make the bridge use exactly that one.';
}
async function saveKey(ev){
  ev.preventDefault();
  const res=document.getElementById('key-result');
  res.className='result'; res.textContent='Saving…';
  try{
    const r=await fetch('/remarkable/api/settings',{method:'PUT',headers:{'Content-Type':'application/json'},
      body:JSON.stringify({ssh_identity:document.getElementById('key').value})});
    if(!r.ok) throw new Error(await r.text());
    res.className='result ok'; res.textContent='Saved. Checks and sends use it from now on: press Check SSH to try it.';
  }catch(e){ res.className='result error'; res.textContent=e.message; }
}
function escHtml(s){ return String(s).replace(/&/g,'&amp;').replace(/</g,'&lt;').replace(/>/g,'&gt;'); }
function escAttr(s){ return String(s).replace(/&/g,'&amp;').replace(/"/g,'&quot;').replace(/'/g,'&#39;'); }
loadKeys();
load();
</script>
</body>
</html>
`
