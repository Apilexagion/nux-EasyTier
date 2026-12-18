'use strict';
'require view';
'require poll';
const codes = { 10: '输入无效：请检查网络配置格式；节点备注最多 128 个字符且不能换行。', 11: '配置已被其他操作修改，请刷新页面后再保存。', 12: '配置写入失败，请检查路由器存储空间。', 14: '服务启动失败，原配置已恢复。', 15: '服务启动失败且自动回滚失败，请检查路由器配置。', 16: '无法读取当前配置；存在此页面尚不支持的 EasyTier 选项。', 403: '登录已失效，请重新登录路由器。' };
async function post(action, config) {
    const body = new URLSearchParams({ token: L.env.token });
    if (config) body.set('config', JSON.stringify(config));
    const response = await fetch(L.url('admin', 'easytier', action), { method: 'POST', credentials: 'same-origin', cache: 'no-store', body });
    if (response.status === 403) throw new Error(codes[403]);
    if (!response.ok || !(response.headers.get('content-type') || '').includes('application/json')) throw new Error('无法访问路由器，请检查连接或重新登录。');
    const result = await response.json();
    if (result.code !== 0 && result.code !== 13) {
        if (action === 'notes') throw new Error('无法读取路由器上的备注数据。');
        if (action === 'note') throw new Error(({ 10: '备注最多 128 个字符且不能换行。', 11: '备注正在被其他操作修改，请稍后重试。', 12: '备注写入失败，请检查路由器存储空间。', 16: '备注文件格式异常，未覆盖原有数据。' })[result.code] || '备注操作未完成，请稍后重试。');
        throw new Error(result.code === 17 ? '暂时无法读取内网节点，请确认 EasyTier 正在运行。' : codes[result.code] || '操作未完成，请检查服务状态。');
    }
    return result;
}
function btn(label, style, click) { return E('button', { type: 'button', 'class': 'btn cbi-button ' + style, click }, [label]); }
return view.extend({
    handleSaveApply: null, handleSave: null, handleReset: null,
    load: function() { return Promise.all([post('state'), post('nodes').catch(e => ({ error: e.message })), post('notes').catch(e => ({ error: e.message, notes: {} }))]).then(([state, nodes, notes]) => Object.assign(state, { nodeState: nodes, noteState: notes })).catch(e => ({ error: e.message })); },
    render: function(state) {
        const root = E('div', { id: 'easytier-mini' });
        if (state.error) return E('div', {}, [E('h2', {}, ['EasyTier Mini']), E('p', { 'class': 'alert-message error' }, [state.error])]);
        const notice = E('div', { role: 'status', 'aria-live': 'polite' });
        const status = E('div', { 'class': 'et-status' });
        const nodeStatus = E('p', { 'class': 'et-node-status', role: 'status', 'aria-live': 'polite' });
        const nodeNoteStatus = E('p', { 'class': 'et-note-status', role: 'status', 'aria-live': 'polite' });
        const nodeTable = E('table', { 'class': 'table et-nodes' });
        const nodeSection = E('div', { 'class': 'cbi-section et-node-section' }, [E('h3', {}, ['内网节点']), nodeStatus, nodeNoteStatus, E('div', { 'class': 'et-scroll' }, [nodeTable])]);
        const form = E('div', { 'class': 'cbi-section' });
        const instance = E('input', { type: 'text', maxlength: 64, autocomplete: 'off', spellcheck: 'false' });
        const network = E('input', { type: 'text', maxlength: 128, autocomplete: 'off', spellcheck: 'false' });
        const secret = E('input', { type: 'password', maxlength: 512, autocomplete: 'new-password' });
        const dhcp = E('input', { type: 'checkbox' });
        const ipv4 = E('input', { type: 'text', maxlength: 32, placeholder: '10.0.0.1/24', autocomplete: 'off' });
        const peers = E('textarea', { rows: 4, spellcheck: 'false', autocapitalize: 'none', autocomplete: 'off' });
        const cloudAddresses = E('textarea', { rows: 3, spellcheck: 'false', autocapitalize: 'none', autocomplete: 'off', placeholder: 'tcp://et.example.com:11010\nudp://et.example.com:11010' });
        const listeners = E('textarea', { rows: 2, spellcheck: 'false', autocapitalize: 'none', autocomplete: 'off', placeholder: 'tcp://0.0.0.0:11010\nudp://0.0.0.0:11010' });
        const field = (label, control, hint) => E('div', { 'class': 'et-field' }, [E('label', {}, [label]), control, ...(hint ? [E('small', {}, [hint])] : [])]);
        function renderStatus(s) {
            status.replaceChildren(...[
                ['服务', s.running ? '运行中' : '已停止'], ['开机启动', s.enabled ? '已启用' : '未启用'], ['虚拟网卡 tun0', s.tun_ipv4 || '暂无 IPv4 地址']
            ].map(([label, value]) => E('div', {}, [E('small', {}, [label]), E('strong', {}, [value])])));
        }
        function formatBytes(raw) {
            if (raw === '' || raw == null) return '—';
            let value = Number(raw), unit = 0;
            const units = ['B', 'KiB', 'MiB', 'GiB', 'TiB'];
            while (value >= 1024 && unit < units.length - 1) { value /= 1024; unit++; }
            return value.toFixed(unit ? 1 : 0) + ' ' + units[unit];
        }
        let nodeNotes = state.noteState && state.noteState.notes || {};
        let lastNodeResult = state.nodeState || { nodes: [] };
        if (state.noteState && state.noteState.error) nodeNoteStatus.textContent = '备注读取失败：' + state.noteState.error;
        async function editNodeNote(peerKey) {
            const oldNote = nodeNotes[peerKey] || '';
            const value = window.prompt('为该节点填写备注（最多 128 个字符；留空清除）', oldNote);
            if (value === null) return;
            const note = value.trim();
            try {
                await post('note', { peer_id: peerKey, note });
                if (note) nodeNotes[peerKey] = note; else delete nodeNotes[peerKey];
                nodeNoteStatus.textContent = note ? '备注已保存到路由器。' : '备注已清除。';
                renderNodes(lastNodeResult);
            } catch (e) { nodeNoteStatus.textContent = '备注保存失败：' + e.message; }
        }
        function renderNodes(result) {
            if (result.error) {
                nodeStatus.textContent = result.error + (nodeTable.rows.length > 1 ? ' 下方保留上次结果。' : '');
                return;
            }
            lastNodeResult = result;
            const nodes = result.nodes || [];
            nodeStatus.textContent = nodes.length + ' 个节点 · 初始节点/云节点地址仅本机可见 · 每 10 秒刷新 · ' + new Date().toLocaleTimeString();
            const listValue = (n, key, empty, remote) => Array.isArray(n[key]) ? (n[key].length ? n[key].map(String) : [empty]) : [n.connection === 'local' ? '本机配置不可读' : remote];
            const initialNodes = n => listValue(n, 'initial_nodes', '无', '远端不可读取');
            const cloudNodes = n => listValue(n, 'cloud_addresses', '未配置', '远端不可读取');
            const header = E('tr', { 'class': 'tr table-titles' }, ['虚拟 IPv4', '节点名称', '备注', '初始节点', '云节点地址', '隧道', '延迟', '丢包', '接收 / 发送', '版本', '连接方式'].map(label => E('th', { 'class': 'th' }, [label])));
            nodeTable.replaceChildren(header, ...nodes.map(n => {
                const peerKey = String(n.peer_key || n.peer_id);
                const note = nodeNotes[peerKey] || '';
                const nameCell = E('div', { 'class': 'et-node-name' }, [
                    E('span', { 'class': 'et-node-name-original' }, [n.hostname || String(n.peer_id)]),
                    ...(note ? [E('span', { 'class': 'et-node-note', title: note }, [note])] : [])
                ]);
                const trafficCell = E('div', { 'class': 'et-traffic-cell' }, [
                    E('div', { 'class': 'et-traffic-line' }, ['↓ ' + formatBytes(n.rx_bytes)]),
                    E('div', { 'class': 'et-traffic-line' }, ['↑ ' + formatBytes(n.tx_bytes)])
                ]);
                return E('tr', { 'class': 'tr' }, [
                    n.ipv4 || '—', nameCell, btn(note ? '编辑' : '添加', 'cbi-button-neutral', () => editNodeNote(peerKey)), initialNodes(n), cloudNodes(n),
                    (n.protocols || []).join(', ') || '—', n.latency_ms == null ? '—' : n.latency_ms.toFixed(2) + ' ms',
                    n.loss_rate == null ? '—' : (n.loss_rate * 100).toFixed(1) + '%', trafficCell, n.version || '—',
                    ({ local: '本机', direct: '直连', relay: '中转' })[n.connection] || '—'
                ].map((value, index) => E('td', { 'class': 'td' }, index === 3 || index === 4 ? value.map(line => E('div', { 'class': 'et-node-address' }, [line])) : [value])));
            }));
        }
        async function refreshNodes() { try { renderNodes(await post('nodes')); } catch(e) { renderNodes({ error: e.message }); } }
        function notify(text, error) { notice.className = text ? 'alert-message ' + (error ? 'error' : 'success') : ''; notice.textContent = text; }
        function populate(s) { instance.value = s.instance_name || ''; network.value = s.network_name || ''; dhcp.checked = !!s.dhcp; ipv4.disabled = dhcp.checked; ipv4.value = s.ipv4 || ''; ipv4.placeholder = dhcp.checked ? 'DHCP 已启用' : '必填，例如 10.0.0.1/24'; secret.value = ''; secret.placeholder = s.has_secret ? '已配置，留空保留' : '请输入网络密钥'; listeners.value = (s.listeners || []).join('\n'); cloudAddresses.value = (s.cloud_addresses || []).join('\n'); peers.value = (s.peers || []).join('\n'); renderStatus(s); }
        async function refresh() { refreshButton.disabled = true; try { const latest = await post('state'); if (latest.version === state.version) { state = latest; renderStatus(latest); notify('状态已刷新。'); } else { state = latest; populate(latest); notify('配置已被其他操作修改，页面已更新，请核对后重试。', true); } await refreshNodes(); } catch(e) { notify(e.message, true); } finally { refreshButton.disabled = false; } }
        dhcp.addEventListener('change', () => { ipv4.disabled = dhcp.checked; });
        const refreshButton = btn('刷新状态', 'cbi-button-neutral', refresh);
        const saveButton = btn('保存并重启', 'cbi-button-apply important', async function() {
            const values = { version: state.version, instance_name: instance.value.trim(), network_name: network.value.trim(), network_secret: secret.value, dhcp: dhcp.checked, ipv4: dhcp.checked ? '' : ipv4.value.trim(), listeners: listeners.value.split(/\r?\n/).map(x => x.trim()).filter(Boolean), cloud_addresses: cloudAddresses.value.split(/\r?\n/).map(x => x.trim()).filter(Boolean), peers: peers.value.split(/\r?\n/).map(x => x.trim()).filter(Boolean) };
            root.querySelectorAll('button,input,textarea').forEach(x => x.disabled = true);
            try { const result = await post('apply', values); secret.value = ''; state = await post('state'); populate(state); notify(result.code === 13 ? '配置没有变化，服务保持原状。' : '配置已保存，EasyTier 已重启。'); }
            catch(e) { notify(e.message, true); }
            finally { root.querySelectorAll('button,input,textarea').forEach(x => x.disabled = false); ipv4.disabled = dhcp.checked; }
        });
        function serviceAction(action) { return async function() { try { await post(action); renderStatus(await post('state')); notify(action === 'start' ? 'EasyTier 已启动。' : 'EasyTier 已停止。'); } catch(e) { notify(e.message, true); } }; }
        form.append(
            E('h3', {}, ['网络配置']),
            field('节点名称', instance), field('网络名称', network), field('网络密钥', secret, '密钥仅写入路由器；读取配置时不会返回浏览器，留空表示保留现有密钥。'),
            field('虚拟地址分配', E('div', {}, [dhcp, E('span', {}, [' 使用 DHCP 获取 EasyTier IPv4 地址'])])),
            field('固定 IPv4', ipv4, '格式示例：10.0.0.1/24；与 DHCP 二选一。'),
            field('监听地址（每行一个）', listeners, '作为入口节点时填写 TCP/UDP 监听地址，例如 tcp://0.0.0.0:11010；通配地址同时监听 IPv6。'),
            field('云节点地址（每行一个）', cloudAddresses, '对外公布的入口地址，例如 tcp://et.nux.l.cd:11010、udp://et.nux.l.cd:11010；会写入 mapped_listeners，用于让其他设备发现本机云节点。'),
            field('Peer 地址（每行一个）', peers, '填写要连接的其他节点。独立入口节点可留空；不要填写指向本机的域名。'),
            E('div', { 'class': 'et-actions' }, [saveButton, btn('启动', 'cbi-button-add', serviceAction('start')), btn('停止', 'cbi-button-remove', serviceAction('stop'))]), notice
        );
        root.append(E('style', {}, [`#easytier-mini .et-head,#easytier-mini .et-actions{display:flex;gap:10px;align-items:center;flex-wrap:wrap}#easytier-mini .et-head{justify-content:space-between}#easytier-mini .et-status{display:grid;grid-template-columns:repeat(3,minmax(0,1fr));gap:16px;padding:18px 0}#easytier-mini .et-status small{display:block;opacity:.75;margin-bottom:5px}#easytier-mini .et-status strong{overflow-wrap:anywhere}#easytier-mini .et-field{display:grid;grid-template-columns:minmax(160px,1fr) minmax(240px,2fr);align-items:center;gap:10px;margin:14px 0}#easytier-mini .et-field>small{grid-column:2;opacity:.75}#easytier-mini input[type=text],#easytier-mini input[type=password],#easytier-mini textarea{width:100%;box-sizing:border-box}#easytier-mini .et-actions{margin-top:20px}#easytier-mini [role=status]:not(:empty){margin-top:16px}@media(max-width:650px){#easytier-mini .et-status{grid-template-columns:1fr 1fr}#easytier-mini .et-field{grid-template-columns:1fr;gap:5px}#easytier-mini .et-field>small{grid-column:1}}`]), E('div', { 'class': 'et-head' }, [E('h2', {}, ['EasyTier Mini']), refreshButton]), status, form);
        root.insertBefore(nodeSection, form);
        nodeSection.append(E('style', {}, ['#easytier-mini .et-scroll{overflow-x:auto}#easytier-mini .et-nodes{min-width:1400px}#easytier-mini .et-node-address{display:block;white-space:nowrap}#easytier-mini .et-node-address+.et-node-address{margin-top:3px}#easytier-mini .et-node-name-original{display:block}#easytier-mini .et-node-note{display:block;max-width:240px;overflow-wrap:anywhere;opacity:.72;font-size:.92em;margin-top:2px}#easytier-mini .et-traffic-line{display:block;white-space:nowrap}#easytier-mini .et-traffic-line+.et-traffic-line{margin-top:3px}#easytier-mini .et-note-status{opacity:.75;margin:4px 0}#easytier-mini .et-node-status{opacity:.75}#easytier-mini .et-node-section{padding-bottom:16px}']));
        populate(state); renderNodes(state.nodeState || { nodes: [] }); poll.add(refreshNodes, 10); return root;
    }
});
