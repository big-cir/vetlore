// vetlore local page: plain DOM, no framework, no build step.
const $ = (tag, attrs = {}, ...kids) => {
  const el = document.createElement(tag);
  for (const [k, v] of Object.entries(attrs)) {
    if (k.startsWith('on')) el.addEventListener(k.slice(2), v);
    else if (v !== undefined && v !== null && v !== false) el.setAttribute(k, v === true ? '' : v);
  }
  for (const k of kids.flat(Infinity)) if (k !== null && k !== undefined && k !== false) el.append(k.nodeType ? k : String(k));
  return el;
};
const api = async (path, body) => {
  const res = await fetch(path, body ? { method: 'POST', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify(body) } : {});
  if (!res.ok) throw new Error(await res.text());
  return res.json();
};
const app = document.getElementById('app');
const show = (...kids) => { app.replaceChildren(...kids.flat(Infinity).filter(k => k !== null && k !== undefined && k !== false)); };
const statusTag = s => $('span', { class: 'tag ' + s }, { pass: 'PASS', fail: 'FAIL', error: 'TOOL ERROR' }[s] || s);

async function route() {
  const [, kind, ...rest] = location.hash.split('/');
  const name = rest.join('/');
  try {
    if (kind === 'plan') await planPage(decodeURIComponent(name));
    else if (kind === 'run') await runPage(decodeURIComponent(name));
    else await indexPage();
  } catch (e) { show($('p', { class: 'err' }, e.message)); }
}
addEventListener('hashchange', route);
route();

async function indexPage() {
  const d = await api('/api/index');
  show(
    $('h1', {}, 'Plans'),
    $('p', { class: 'muted' }, 'Review the checklist an AI drafted from a PRD before it runs.'),
    $('table', {}, $('tr', {}, $('th', {}, 'Plan'), $('th', {}, 'Items'), $('th', {}, 'Reviewed')),
      (d.plans || []).map(p => $('tr', {}, $('td', {}, $('a', { href: '#/plan/' + encodeURIComponent(p.name) }, p.name)),
        $('td', {}, p.checks), $('td', {}, `${p.reviewed} / ${p.checks}`)))),
    $('h1', { style: 'margin-top:32px' }, 'Runs'),
    $('p', { class: 'muted' }, 'The verdict is mechanical. Record what you think it means.'),
    $('table', {}, $('tr', {}, $('th', {}, 'Run'), $('th', {}, 'Item'), $('th', {}, 'Result'), $('th', {}, 'Your decision')),
      (d.runs || []).map(r => $('tr', {}, $('td', {}, $('a', { href: '#/run/' + r.name }, r.name)),
        $('td', {}, `${r.check} ${r.title}`), $('td', {}, (r.statuses || []).map(statusTag)), $('td', {}, r.decision || '—')))),
  );
}

// ---- plan review

async function planPage(name) {
  const d = await api('/api/plan/' + encodeURIComponent(name));
  show(
    $('p', {}, $('a', { href: '#/' }, '← all')),
    $('h1', {}, name),
    $('details', { open: true }, $('summary', {}, 'Requirements and questions from the AI'), $('pre', {}, d.requirements || '(none)')),
    Object.entries(d.reports || {}).map(([f, t]) => $('details', {}, $('summary', {}, f), $('pre', {}, t))),
    $('h2', {}, 'Checklist'),
    d.items.map(it => itemCard(name, it)),
  );
}

function itemCard(plan, it) {
  const c = it.check;
  const card = $('div', { class: 'card' + (it.dropped ? ' dropped' : '') });
  const reason = $('input', { type: 'text', placeholder: 'Reason (why adopt, edit or drop)', value: it.review?.reason || '' });
  const msg = $('span');
  const editor = $('textarea', { hidden: true }, it.yaml);
  let file = it.file;
  let current = it.review?.decision || '';
  const buttons = {};
  const send = async decision => {
    if (decision === 'edit' && editor.hidden) { editor.hidden = false; editor.focus(); msg.replaceChildren('Edit the YAML, then press Save edit.'); return; }
    try {
      const r = await api(`/api/plan/${encodeURIComponent(plan)}/review`, { id: c.ID, file, decision, reason: reason.value, yaml: editor.value });
      file = r.file; current = decision;
      card.classList.toggle('dropped', decision === 'drop');
      if (decision === 'edit') editor.hidden = true;
      for (const [k, b] of Object.entries(buttons)) b.classList.toggle('on', k === current);
      buttons.edit.textContent = 'Edit';
      msg.replaceChildren($('span', { class: 'saved' }, 'saved'));
    } catch (e) { msg.replaceChildren($('span', { class: 'err' }, e.message)); }
  };
  for (const [k, label] of [['adopt', 'Adopt'], ['edit', 'Edit'], ['drop', 'Drop']]) {
    buttons[k] = $('button', { class: k === current ? 'on' : '', onclick: () => {
      if (k === 'edit' && !editor.hidden) return send('edit');
      if (k === 'edit') buttons.edit.textContent = 'Save edit';
      send(k);
    } }, label);
  }
  const rules = (c.Rules || []).map(r => {
    const what = r.Request ? `${r.Request.Method} ${r.Request.Path}${r.Request.Body ? ` (body has ${r.Request.Body})` : ''}` : r.Log ? `notice log "${r.Log}"` : r.Visible ? `screen shows "${r.Visible}"` : r.Hidden ? `screen does not show "${r.Hidden}"` : `screen flow ${r.Screen}`;
    return $('tr', {}, $('td', {}, r.Name), $('td', {}, what), $('td', {}, r.Count || '—'),
      $('td', {}, $('span', { class: 'tag ' + (r.Origin || '') }, r.Origin || '?')), $('td', { class: 'muted' }, r.Why || ''));
  });
  const steps = (c.Steps || []).map(s => {
    const what = s.Shell ? `shell ${s.Shell}` : s.UI ? `flow ${s.UI}` : s.Wait ? `wait ${s.Wait}` : s.Watch ? 'watch starts' : s.Todo ? `todo: ${s.Todo}` : '';
    return $('li', { class: s.Todo ? 'todo' : '' }, (s.Name ? s.Name + ' — ' : '') + what);
  });
  card.append(
    $('div', { class: 'row' }, $('strong', {}, `${c.ID} ${c.Title}`), it.dropped ? $('span', { class: 'tag' }, 'dropped') : null),
    $('dl', {}, $('dt', {}, 'Given'), $('dd', {}, c.Given), $('dt', {}, 'Do'), $('dd', {}, c.Do),
      $('dt', {}, 'Expect'), $('dd', {}, c.Expect), $('dt', {}, 'Basis'), $('dd', { class: 'muted' }, c.Basis)),
    $('table', {}, $('tr', {}, $('th', {}, 'Rule'), $('th', {}, 'Counts'), $('th', {}, 'Expected'), $('th', {}, 'Origin'), $('th', {}, 'Why')), rules),
    steps.length ? $('details', {}, $('summary', {}, `Steps (${steps.length})`), $('ol', { class: 'steps' }, steps)) : null,
    editor,
    $('div', { class: 'row', style: 'margin-top:10px' }, buttons.adopt, buttons.edit, buttons.drop, reason, msg),
  );
  return card;
}

// ---- run result

async function runPage(name) {
  const d = await api('/api/run/' + name);
  const s = d.summary, ex = d.explanation;
  const file = f => '/files/runs/' + name + '/' + f;
  const ruleNames = (s.results?.[0]?.rules || []).map(r => r.name);
  show(
    $('p', {}, $('a', { href: '#/' }, '← all')),
    $('h1', {}, `${s.check} ${s.title}`),
    $('p', { class: 'muted' }, `server ${s.serverRef || '-'} (${(s.serverCommit || '').trim()}) · app ${s.appRef || '-'} (${(s.appCommit || '').trim()})`),
    $('table', {}, $('tr', {}, $('th', {}, 'Repeat'), $('th', {}, 'Result'), ruleNames.map(n => $('th', {}, n))),
      (s.results || []).map(r => $('tr', {}, $('td', {}, r.repeat), $('td', {}, statusTag(r.status)),
        (r.rules || []).map(x => $('td', { style: x.pass ? '' : 'color:var(--fail)' }, `${x.actual} (${x.expected})`)),
        r.error ? $('td', { class: 'err' }, r.error.split('\n')[0]) : null))),
    $('h2', {}, 'Screen at the end of each repeat'),
    $('div', { class: 'shots' }, Object.entries(d.repeats || {}).sort().map(([rep, files]) =>
      files.includes('screen-end.png') ? $('figure', {}, $('a', { href: file(rep + '/screen-end.png'), target: '_blank' }, $('img', { src: file(rep + '/screen-end.png'), alt: rep })), $('figcaption', { class: 'muted' }, rep)) : null)),
    ex ? explanation(ex) : null,
    decisionForm(name, d.decision),
    $('details', {}, $('summary', {}, 'Evidence files'), Object.entries(d.repeats || {}).sort().map(([rep, files]) =>
      $('p', {}, $('strong', {}, rep + ': '), files.map(f => [$('a', { href: file(rep + '/' + f), target: '_blank' }, f), ' '])))),
    $('details', {}, $('summary', {}, 'report.md'), $('pre', {}, d.report)),
  );
}

function explanation(ex) {
  return $('div', { class: 'card' },
    $('div', { class: 'row' }, $('strong', {}, 'Why it may have failed'), $('span', { class: 'tag assumption' }, 'AI guess, not part of the verdict')),
    $('p', {}, ex.summary),
    $('p', { class: 'muted' }, `Likely cause: ${ex.cause} · ${ex.confidence} confidence`),
    $('p', {}, $('strong', {}, 'Look first: '), ex.next),
    $('ul', {}, (ex.evidence || []).map(e => $('li', {}, $('code', {}, e.file), ' — ', e.what)),
      (ex.code || []).map(e => $('li', {}, $('code', {}, e.file), ' — ', e.what))));
}

function decisionForm(name, d) {
  const opts = [['agree', 'Result is right'], ['app', 'App is wrong'], ['server', 'Server is wrong'], ['check', 'Checklist is wrong'], ['tool', 'Tool problem']];
  let current = d?.decision || '';
  const reason = $('input', { type: 'text', placeholder: 'Reason', value: d?.reason || '' });
  const msg = $('span');
  const buttons = opts.map(([k, label]) => $('button', { class: k === current ? 'on' : '', 'data-k': k, onclick: () => { current = k; buttons.forEach(b => b.classList.toggle('on', b.dataset.k === k)); } }, label));
  const save = $('button', { onclick: async () => {
    try { await api(`/api/decision/${name}`, { decision: current, reason: reason.value }); msg.replaceChildren($('span', { class: 'saved' }, 'saved')); }
    catch (e) { msg.replaceChildren($('span', { class: 'err' }, e.message)); }
  } }, 'Save');
  return $('div', { class: 'card' }, $('strong', {}, 'Your decision'),
    $('div', { class: 'row', style: 'margin-top:8px' }, buttons),
    $('div', { class: 'row', style: 'margin-top:8px' }, reason, save, msg));
}
