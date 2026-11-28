// Sources: HR feeds (CSV, SQL, HR system APIs, manual entry). The config form is generated from GET /api/source-types:
// field types string | password | int | bool | text | select (options), and show_if hides a field unless another
// field has one of the listed values.

import { api } from '../api.js';
import {
  h, clear, replaceContent, pageHeader, pill, dataTable, listItems, act, confirmDialog, toast,
  errorBox, loading, field, inputText, inputNumber, inputArea, inputCheck, inputSelect, formModal, openModal,
  mutBtn, truncCell, chip, fmtTime, csvToList, listToCsv, isObject, notice,
  historyLink,
} from '../ui.js';
import { invalidateSourceCache } from '../components.js';

const MASK = '********';

// options.termination_date_format: "auto", a common Go layout, or a custom one.
const TERMINATION_FORMATS = [
  ['auto', 'Automatic'],
  ['2006-01-02', 'YYYY-MM-DD'],
  ['01/02/2006', 'MM/DD/YYYY'],
  ['02/01/2006', 'DD/MM/YYYY'],
  ['02.01.2006', 'DD.MM.YYYY'],
  ['2006-01-02T15:04:05Z07:00', 'Date and time (RFC 3339)'],
  ['custom', 'Custom layout…'],
];

export async function render(root, ctx) {
  const isAdmin = ctx.can('admin');
  const listEl = h('div', null, loading());
  let types = [];
  try {
    types = listItems(await api.get('/source-types'));
  }
  catch (e) {
    root.append(errorBox(e));
  }

  root.append(
    pageHeader('Sources', isAdmin ? mutBtn('New source', { class: 'btn-primary', 'data-test': 'new-source', onclick: () => openEditor(null) }) : null),
    listEl);

  async function load() {
    let items;
    try {
      items = listItems(await api.get('/sources', { limit: 500 }));
    }
    catch (e) {
      replaceContent(listEl, errorBox(e));
      return;
    }
    const columns = [
      { label: 'Name', render: (s) => h('strong', null, s.name) },
      { label: 'Type', render: (s) => (types.find((t) => t.type === s.type) || {}).label || s.type },
      { label: 'Enabled', render: (s) => pill(s.enabled ? 'enabled' : 'disabled') },
      { label: 'Last sync', render: (s) => fmtTime(s.last_sync_at) },
      { label: 'Last status', render: (s) => (s.last_status ? pill(s.last_status) : '') },
      { label: 'Last error', render: (s) => (s.last_error ? truncCell(s.last_error, 80) : '') },
    ];
    columns.push({
      label: 'Actions',
      className: 'col-actions',
      render: (s) => h('div', { class: 'row-actions' },
        isAdmin ? mutBtn('Edit', { class: 'btn-sm', 'data-test': 'edit-source', onclick: () => openEditor(s) }) : null,
        isAdmin ? mutBtn('Test', { class: 'btn-sm', 'data-test': 'test-source', onclick: (e) => testSource(s, e.currentTarget) }) : null,
        historyLink('source', s.id),
        isAdmin ? mutBtn('Delete', { class: 'btn-sm btn-danger', 'data-test': 'delete-source', onclick: (e) => remove(s, e.currentTarget) }) : null),
    });
    replaceContent(listEl, dataTable(columns, items, {
      caption: 'Sources',
      empty: 'No sources yet. Add an HR source to start syncing people.',
    }));
  }

  async function remove(s, button) {
    const ok = await confirmDialog({
      title: 'Delete source',
      message: `Delete the source "${s.name}"? Identities that came from it are kept in the database, but no new data will be fetched from it.`,
      confirmLabel: 'Delete',
      danger: true,
    });
    if (!ok) {
      return;
    }
    await act(button, async () => {
      await api.del(`/sources/${encodeURIComponent(s.id)}`);
      invalidateSourceCache();
      toast('Source deleted.', 'ok');
      await load();
    });
  }

  async function testSource(s, button) {
    await act(button, async () => {
      const res = await api.post(`/sources/${encodeURIComponent(s.id)}/test`, {});
      showTestResult(s, res || {});
      await load();
    });
  }

  function showTestResult(s, res) {
    const sample = Array.isArray(res.sample) ? res.sample : [];
    const attrs = Array.isArray(res.attributes) ? res.attributes : [];
    const cols = [];
    for (const row of sample) {
      if (isObject(row)) {
        for (const k of Object.keys(row)) {
          if (!cols.includes(k)) {
            cols.push(k);
          }
        }
      }
    }
    const ok = res.ok !== false && !res.error;
    const modal = openModal({
      title: `Test result: ${s.name}`,
      wide: true,
      content: h('div', { class: 'source-test', 'data-test': 'test-result' },
        h('p', null, pill(ok ? 'ok' : 'error', ok ? 'Connection OK' : 'Failed'), ' ',
          ok ? h('span', null, h('strong', null, String(res.count === undefined ? sample.length : res.count)), ' record(s) fetched') : null),
        res.error ? notice('error', res.error) : null,
        attrs.length ? h('div', null, h('h3', null, 'Discovered attributes'), h('div', { class: 'chips' }, attrs.map((a) => chip(a)))) : null,
        sample.length
          ? h('div', null, h('h3', null, `Sample (first ${sample.length})`),
            dataTable(cols.map((c) => ({ label: c, render: (r) => truncCell(isObject(r) ? r[c] : '', 40) })), sample, { caption: 'Sample records' }))
          : null),
      footer: [h('span', { class: 'spacer' }), h('button', { type: 'button', class: 'btn btn-primary', 'data-test': 'test-close', onclick: () => modal.close() }, 'Close')],
    });
  }

  function configControl(def, config, onChange) {
    const label = def.label || def.name;
    const common = { 'data-field': def.name };
    let control;
    let help = def.help || '';
    switch (def.type) {
      case 'bool':
        return h('div', { class: 'field' }, inputCheck(config, def.name, label, common), help ? h('p', { class: 'help' }, help) : null);
      case 'select':
        control = inputSelect(config, def.name, (def.options || []).map((o) => ({ value: o, label: o })), {
          ...common, required: Boolean(def.required), onchange: () => onChange(def.name),
        });
        break;
      case 'int':
        control = inputNumber(config, def.name, { ...common, required: Boolean(def.required), step: '1' });
        break;
      case 'password':
        control = inputText(config, def.name, { ...common, type: 'password', autocomplete: 'new-password', required: Boolean(def.required) });
        help = `${help ? `${help} ` : ''}A stored secret is shown as ${MASK}; leave it unchanged to keep the stored value.`;
        break;
      case 'text':
        control = inputArea(config, def.name, { ...common, rows: '5', required: Boolean(def.required), class: 'mono' });
        break;
      default:
        control = inputText(config, def.name, { ...common, required: Boolean(def.required) });
    }
    return field(label, control, { help, required: Boolean(def.required) });
  }

  function openEditor(existing) {
    const model = {
      name: existing ? existing.name : '',
      type: existing ? existing.type : (types[0] ? types[0].type : ''),
      enabled: existing ? Boolean(existing.enabled) : true,
    };
    const opts = (existing && existing.options) || {};
    const optModel = {
      external_id_field: opts.external_id_field || '',
      status_field: opts.status_field || '',
      terminated_values: listToCsv(opts.terminated_values),
      missing_means_terminated: Boolean(opts.missing_means_terminated),
      missing_grace_runs: opts.missing_grace_runs === undefined ? 3 : opts.missing_grace_runs,
      termination_date_field: opts.termination_date_field || '',
      termination_date_format: opts.termination_date_format || 'auto',
      termination_after_days: opts.termination_after_days === undefined ? 0 : opts.termination_after_days,
    };
    const knownFormat = TERMINATION_FORMATS.some(([v]) => v === optModel.termination_date_format);
    const fmtModel = { choice: knownFormat ? optModel.termination_date_format : 'custom', custom: knownFormat ? '' : optModel.termination_date_format };
    let config = existing ? { ...(existing.config || {}) } : {};
    const cfgBox = h('div', { class: 'stack-sm source-config', 'data-test': 'source-config' });
    // A manual source fixes these options on the server (ExternalID / Status / Terminated), so they are hidden for it.
    const idOpts = h('fieldset', { class: 'group' },
      h('legend', null, 'Identity options'),
      h('div', { class: 'grid grid-2' },
        field('External ID field', inputText(optModel, 'external_id_field', { placeholder: 'EmployeeId', 'data-test': 'opt-extid' }), { help: 'The source field that uniquely identifies a person. It is stored in the AD ID attribute (e.g. employeeID).' }),
        field('Status field', inputText(optModel, 'status_field', { placeholder: 'Status' }), { help: 'Optional. Source field that says whether the person is still employed.' })),
      field('Terminated values', inputText(optModel, 'terminated_values', { placeholder: 'T, Terminated' }), { help: 'Comma-separated status values that mean "has left". Matching people are disabled, then deleted after the grace period.' }),
      inputCheck(optModel, 'missing_means_terminated', 'Treat people missing from the feed as terminated'),
      field('Missing grace runs', inputNumber(optModel, 'missing_grace_runs', { min: '0', step: '1' }), { help: 'How many consecutive runs a person may be absent before they count as terminated. Protects against partial feeds.' }));

    // Termination date: works for every source type (a manual source also keeps its own end date field).
    const fieldList = `term-fields-${Math.random().toString(36).slice(2, 8)}`;
    const fieldOptions = h('datalist', { id: fieldList });
    const termField = inputText(optModel, 'termination_date_field', {
      placeholder: 'TerminationDate', list: fieldList, 'data-test': 'opt-term-field',
      onfocus: () => loadFieldNames(),
    });
    const customFmt = inputText(fmtModel, 'custom', { placeholder: '2006-01-02 (Go layout)', 'data-test': 'opt-term-custom', class: 'mono', hidden: fmtModel.choice !== 'custom' });
    const fmtSel = inputSelect(fmtModel, 'choice', TERMINATION_FORMATS.map(([value, label]) => ({ value, label })), {
      'data-test': 'opt-term-format',
      onchange: () => { customFmt.hidden = fmtModel.choice !== 'custom'; },
    });
    let fieldsLoaded = false;
    async function loadFieldNames() {
      if (fieldsLoaded || !existing) {
        return;
      }
      fieldsLoaded = true;
      try {
        const res = await api.post(`/mapper/sources/${encodeURIComponent(existing.id)}/fields`, {});
        for (const f of (res && Array.isArray(res.fields) ? res.fields : [])) {
          fieldOptions.appendChild(h('option', { value: f.name }, Array.isArray(f.samples) && f.samples.length ? `e.g. ${f.samples.join(', ')}` : ''));
        }
      }
      catch (e) {
        // the field list is only a convenience; typing a name works without it
      }
    }
    const termOpts = h('fieldset', { class: 'group source-termination', 'data-test': 'source-termination' },
      h('legend', null, 'Leaving date (optional)'),
      h('p', { class: 'help' }, 'When the source has a termination or last-working-day date, people count as having left once it has passed, even if their status still says active. A future date does nothing yet; the person shows "Leaving on" that date.'),
      fieldOptions,
      field('Termination date field', termField, { help: existing ? 'The source field with the date. Focus the box to see the fields the source returns.' : 'The source field with the date (save and edit the source to pick from its fields).' }),
      h('div', { class: 'field-row' },
        field('Date format', h('div', { class: 'stack-sm' }, fmtSel, customFmt), { help: 'Automatic understands YYYY-MM-DD, date-times, MM/DD/YYYY, DD.MM.YYYY and Excel day numbers. Dates are local to the schedule time zone.' }),
        field('Days after the date', inputNumber(optModel, 'termination_after_days', { min: '0', step: '1', 'data-test': 'opt-term-days' }), { help: '0 = the day after the date. 7 = a week after it.' })));

    function drawConfig() {
      clear(cfgBox);
      const def = types.find((t) => t.type === model.type);
      if (!def) {
        cfgBox.appendChild(h('p', { class: 'muted' }, 'Unknown source type.'));
        return;
      }
      const manual = model.type === 'manual';
      if (idOpts) {
        idOpts.hidden = manual;
      }
      if (manual) {
        cfgBox.appendChild(notice('info', 'People in a manual source are typed in under ', h('a', { href: '#/manual' }, 'Add person'), '. "form_fields" defines that form, one field per line: Name | Label | flags (required, date, email, select: A; B; C, default: value). The employee ID is generated from the prefix, and the person counts as left the day after the end date field.'));
      }
      // Fields with show_if are shown only while the field they depend on has one of the listed values (their values
      // are kept either way; the server ignores what does not apply).
      const dependents = [];
      const applyVisibility = () => {
        for (const { node, cond } of dependents) {
          node.hidden = !(cond.values || []).includes(String(config[cond.field] === undefined ? '' : config[cond.field]));
        }
      };
      for (const f of def.fields || []) {
        if (config[f.name] === undefined && f.default !== undefined && f.default !== null) {
          config[f.name] = f.default;
        }
        const node = configControl(f, config, applyVisibility);
        if (f.show_if && f.show_if.field) {
          dependents.push({ node, cond: f.show_if });
        }
        cfgBox.appendChild(node);
      }
      applyVisibility();
    }

    function buildBody() {
      const cfg = {};
      for (const [k, v] of Object.entries(config)) {
        if (v === '' || v === undefined || v === null) {
          continue;
        }
        cfg[k] = v;
      }
      if (model.type === 'manual') {
        optModel.external_id_field = 'ExternalID';
        optModel.status_field = 'Status';
        optModel.terminated_values = 'Terminated';
        optModel.missing_means_terminated = false;
      }
      return {
        name: model.name.trim(),
        type: model.type,
        enabled: Boolean(model.enabled),
        options: {
          external_id_field: optModel.external_id_field.trim(),
          status_field: optModel.status_field.trim(),
          terminated_values: csvToList(optModel.terminated_values),
          missing_means_terminated: Boolean(optModel.missing_means_terminated),
          missing_grace_runs: Number(optModel.missing_grace_runs) || 0,
          termination_date_field: String(optModel.termination_date_field || '').trim(),
          termination_date_format: fmtModel.choice === 'custom' ? String(fmtModel.custom || '').trim() : fmtModel.choice,
          termination_after_days: Number(optModel.termination_after_days) || 0,
        },
        config: cfg,
      };
    }

    const typeSel = inputSelect(model, 'type', types.map((t) => ({ value: t.type, label: t.label || t.type })), {
      disabled: Boolean(existing),
      'data-test': 'source-type',
      onchange: () => { config = {}; drawConfig(); },
    });
    drawConfig();

    // Tests what is in the form now, without saving it (masked secrets of a saved source come from the store).
    const testBtn = h('button', {
      type: 'button',
      class: 'btn',
      title: 'Fetch once with the settings in this form, without saving them',
      'data-test': 'source-test-form',
      onclick: (e) => act(e.currentTarget, async () => {
        const res = await api.post('/sources/test', { ...(existing ? { id: existing.id } : {}), ...buildBody() });
        showTestResult({ name: model.name || 'unsaved source' }, res || {});
      }),
    }, 'Test these settings');

    const content = [
      field('Name', inputText(model, 'name', { required: true, 'data-test': 'source-name' }), { required: true }),
      field('Type', typeSel, { required: true }),
      inputCheck(model, 'enabled', 'Enabled'),
      h('fieldset', { class: 'group' }, h('legend', null, 'Connection'), cfgBox),
      idOpts,
      termOpts,
    ];

    formModal({
      title: existing ? `Edit source: ${existing.name}` : 'New source',
      content,
      wide: true,
      submitLabel: existing ? 'Save source' : 'Create source',
      extraFooter: testBtn,
      onSubmit: async () => {
        const body = buildBody();
        if (existing) {
          await api.put(`/sources/${encodeURIComponent(existing.id)}`, { ...existing, ...body });
        }
        else {
          await api.post('/sources', body);
        }
        invalidateSourceCache();
        toast(existing ? 'Source saved.' : 'Source created. Use Test to check the connection.', 'ok');
        await load();
        return true;
      },
    });
  }

  await load();
}
