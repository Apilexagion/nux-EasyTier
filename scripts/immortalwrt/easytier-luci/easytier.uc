// All commands and argument vectors are fixed. Configuration is sent through stdin.
import { popen } from 'fs';
const helper = '/usr/lib/easytier-mini/configctl';
const init = '/etc/init.d/easytier-mini';
function reply(data) { http.header('Cache-Control', 'no-store'); http.prepare_content('application/json; charset=UTF-8'); http.write_json(data); }
function allowed() { if (ctx.authuser == 'root' && !dispatched.readonly) return true; http.status(403, 'Forbidden'); reply({ code: 403 }); return false; }
function run(command) { const f = popen(command + ' 2>/dev/null', 'r'); if (!f) return null; const out = f.read('all'); return f.close() == 0 ? trim(out ?? '') : null; }
return {
    state: function() { if (!allowed()) return; const output = run(helper + ' read'); if (!output) return reply({ code: 16 }); const cfg = json(output); if (type(cfg) != 'object') return reply({ code: 16 }); cfg.code = 0; reply(cfg); },
    nodes: function() { if (!allowed()) return; const output = run(helper + ' nodes'); if (!output) return reply({ code: 17 }); const result = json(output); if (type(result) != 'object' || type(result.nodes) != 'array') return reply({ code: 17 }); result.code = 0; reply(result); },
    notes: function() { if (!allowed()) return; const output = run(helper + ' notes'); if (!output) return reply({ code: 12 }); const result = json(output); if (type(result) != 'object' || type(result.notes) != 'object') return reply({ code: 12 }); result.code = 0; reply(result); },
    note: function() { if (!allowed()) return; const value = http.formvalue('config'); if (type(value) != 'string' || length(value) < 2 || length(value) > 16384) return reply({ code: 10 }); const f = popen(helper + ' note >/dev/null 2>&1', 'w'); if (!f) return reply({ code: 12 }); const n = f.write(value); const result = f.close(); reply({ code: n == length(value) ? result : 12 }); },
    apply: function() { if (!allowed()) return; const value = http.formvalue('config'); if (type(value) != 'string' || length(value) < 2 || length(value) > 16384) return reply({ code: 10 }); const f = popen(helper + ' apply >/dev/null 2>&1', 'w'); if (!f) return reply({ code: 12 }); const n = f.write(value); const result = f.close(); reply({ code: n == length(value) ? result : 12 }); },
    start: function() { if (!allowed()) return; reply({ code: run(init + ' start') == null ? 12 : 0 }); },
    stop: function() { if (!allowed()) return; reply({ code: run(init + ' stop') == null ? 12 : 0 }); }
};
