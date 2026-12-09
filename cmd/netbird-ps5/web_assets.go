package main

const webHTML = `<!doctype html>
<html lang="en"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1">
<title>NetBird PS5</title><link rel="stylesheet" href="/style.css"></head><body>
<main><h1>NetBird PS5</h1><p id="message" role="status">Loading status…</p>
<section><h2>Connection</h2><pre id="status"></pre></section>
<section><h2>TCP forwarding rules</h2><p>Rules are JSON. Changes apply to new connections; existing connections continue.</p><textarea id="rules" rows="9" spellcheck="false"></textarea><button id="save-rules">Validate and apply rules</button></section>
<section><h2>Notifications</h2><label><input id="notifications" type="checkbox"> Enable notifications</label><label>Connection loss delay <input id="loss-after" type="text" placeholder="20s"></label><button id="save-notifications">Save notification settings</button><p>Native launcher notifications use changes after the next launch.</p></section>
<section><h2>UDP forwarding</h2><pre id="udp-rules"></pre><p>Edit UDP rules in config.json and restart the service.</p></section>
<section><h2>Diagnostic log</h2><button id="refresh-logs">Refresh safe log tail</button><pre id="logs"></pre></section>
</main><script src="/app.js" defer></script></body></html>`

const webCSS = `:root{color-scheme:dark;font:16px system-ui,sans-serif}body{margin:0;background:#111827;color:#f3f4f6}main{max-width:920px;margin:auto;padding:24px}section{background:#1f2937;border-radius:10px;padding:18px;margin:18px 0}h1,h2{margin-top:0}pre{white-space:pre-wrap;overflow-wrap:anywhere}textarea{display:block;width:100%;box-sizing:border-box;background:#111827;color:#fff;border:1px solid #6b7280;border-radius:6px;padding:10px}input[type=text]{background:#111827;color:#fff;border:1px solid #6b7280;padding:7px;margin:8px}button{background:#2563eb;color:#fff;border:0;border-radius:6px;padding:9px 14px;margin-top:10px;cursor:pointer}button:hover{background:#1d4ed8}#message{min-height:1.3em}`

const webJS = `const byId = id => document.getElementById(id);
async function api(path, options) {
  const response = await fetch(path, {cache:'no-store', ...options});
  if (!response.ok) throw new Error((await response.text()).trim() || ('HTTP ' + response.status));
  return response.json();
}
function message(text) { byId('message').textContent = text; }
async function refreshStatus() {
  try {
    const s = await api('/api/status');
    const lines = [
      'PID: ' + s.pid + ' · Uptime: ' + s.uptime_seconds + 's · Web connections: ' + s.web_connections,
      'Management: ' + (s.management_connected ? 'connected' : 'disconnected'),
      'Signalling: ' + (s.signal_connected ? 'connected' : 'disconnected'),
      'Assigned IP: ' + (s.assigned_ip || 'unavailable'),
      '', 'Peers:'];
    for (const p of s.peers) lines.push('  ' + p.name + ' ' + p.ip + ' · ' + (p.connected ? 'connected' : 'offline') + (p.relayed ? ' · relayed' : ''));
    lines.push('', 'Forwarding:');
    for (const f of s.forwards) lines.push('  ' + f.protocol + ' ' + f.name + ' · active ' + f.active + ' · connections/sessions ' + f.connections + ' · rejected ' + f.rejected + ' · to local ' + f.bytes_to_local + ' B · to peer ' + f.bytes_to_peer + ' B');
    byId('status').textContent = lines.join('\n');
  } catch (error) { message('Status unavailable: ' + error.message); }
}
async function refreshConfig() {
  try {
    const c = await api('/api/config');
    byId('rules').value = JSON.stringify({tcp_forwards:c.tcp_forwards || [],echo:c.echo || {enabled:false}},null,2);
    byId('udp-rules').textContent = JSON.stringify(c.udp_forwards || [],null,2);
    byId('notifications').checked = c.notifications;
    byId('loss-after').value = c.notification_loss_after;
    message('Connected. Web changes are validated before application.');
  } catch (error) { message('Configuration unavailable: ' + error.message); }
}
async function post(path, body) {
  return api(path,{method:'POST',headers:{'Content-Type':'application/json','X-NetBird-Request':'1'},body:JSON.stringify(body)});
}
byId('save-rules').addEventListener('click',async () => {
  try { await post('/api/rules',JSON.parse(byId('rules').value)); message('Forwarding rules applied.'); await refreshConfig(); await refreshStatus(); }
  catch(error) { message('Rules rejected: ' + error.message); }
});
byId('save-notifications').addEventListener('click',async () => {
  try { await post('/api/notifications',{notifications:byId('notifications').checked,notification_loss_after:byId('loss-after').value}); message('Notification settings applied.'); await refreshConfig(); }
  catch(error) { message('Notification settings rejected: ' + error.message); }
});
byId('refresh-logs').addEventListener('click',async () => {
  try { byId('logs').textContent = (await api('/api/logs')).text; }
  catch(error) { message('Logs unavailable: ' + error.message); }
});
refreshStatus(); refreshConfig(); setInterval(refreshStatus,5000);`
