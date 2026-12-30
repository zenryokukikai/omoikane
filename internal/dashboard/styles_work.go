package dashboard

// stylesWork: the /work pages — board, project and task.
const stylesWork = `/* ---- work ---- */
.work-list { list-style: none; padding: 0; margin: 0; }
.work-task { display: flex; gap: 0.6rem; align-items: baseline; padding: 0.55rem 0; border-bottom: 1px solid var(--hairline); }
.work-task-main { flex: 1; min-width: 0; overflow-wrap: anywhere; }
.work-task-main > a { font-weight: 600; color: var(--fg); text-decoration: none; }
.work-task-main > a:hover { color: var(--accent); text-decoration: underline; }
.work-note { font-size: 0.92rem; white-space: pre-wrap; }
.work-meta { font-size: 0.82rem; color: var(--muted); }
.work-st {
  flex: none; font-size: 0.78rem; padding: 0.1rem 0.55rem; border-radius: 999px;
  background: var(--badge-bg); color: var(--muted); white-space: nowrap;
}
.work-st-needs_decision, .work-st-blocked { background: #83451F; color: #fff; }
.work-st-doing, .work-st-done { background: #3E5A40; color: #fff; }
.work-card { background: var(--surface); border: 1px solid var(--border); border-radius: 8px; padding: 1rem 1.2rem; margin: 0 0 1rem; }
.work-card h3 { margin: 0; font-size: 1.1rem; overflow-wrap: anywhere; }
.work-card h3 a { color: var(--fg); text-decoration: none; }
.work-card h3 a:hover { color: var(--accent); text-decoration: underline; }
.work-goal { margin: 0.2rem 0 0.4rem; font-size: 0.92rem; white-space: pre-wrap; overflow-wrap: anywhere; }
.work-count { display: flex; gap: 0.8rem; align-items: center; font-size: 0.9rem; margin: 0.4rem 0; }
.work-count progress { flex: 1; max-width: 16rem; height: 0.5rem; accent-color: #3E5A40; }
.work-last { margin-top: 0.6rem; font-size: 0.9rem; overflow-wrap: anywhere; }
.work-report { padding: 0.7rem 0; border-bottom: 1px solid var(--hairline); overflow-wrap: anywhere; }
.work-form { display: flex; flex-direction: column; gap: 0.7rem; margin: 0.8rem 0; }
.work-form label { display: flex; flex-direction: column; gap: 0.2rem; font-size: 0.88rem; color: var(--muted); }
.work-form input, .work-form select, .work-form textarea {
  font: inherit; color: var(--fg); width: 100%; min-width: 0; padding: 0.5rem 0.7rem;
  border: 1px solid var(--border); border-radius: 8px; background: var(--surface);
}
.work-fold { margin: 0.8rem 0; }
.work-fold > summary { cursor: pointer; color: var(--accent); font-weight: 600; }
.work-tabs { display: flex; gap: 1.2rem; border-bottom: 1px solid var(--border); margin: 0 0 1rem; }
.work-tabs a { padding: 0.5rem 0; color: var(--muted); text-decoration: none; }
.work-tabs a[aria-current] { color: var(--fg); font-weight: 600; box-shadow: inset 0 -2px 0 var(--accent); }
.work-prog { display: grid; grid-template-columns: max-content minmax(0, 1fr); gap: 0.25rem 0.8rem; margin: 0.3rem 0; font-size: 0.92rem; }
.work-prog dt { color: var(--muted); max-width: 6.5rem; }
.work-prog dd { margin: 0; overflow-wrap: anywhere; }
.work-prog dd > p { margin: 0 0 0.3rem; }
.work-prog-top { font-size: 1rem; gap: 0.6rem 1rem; margin: 1rem 0; }
.work-kpis { display: grid; grid-template-columns: repeat(auto-fit, minmax(max(6.4rem, 22%), 1fr)); gap: 0.6rem; margin: 0 0 1.2rem; }
.work-kpi { background: var(--surface); border: 1px solid var(--border); border-radius: 8px; padding: 0.6rem 0.8rem; color: var(--fg); text-decoration: none; }
.work-kpi:hover { background: var(--hover); }
.work-kpi b { display: block; font-size: 1.6rem; line-height: 1.2; font-variant-numeric: tabular-nums; }
.work-kpi span { font-size: 0.8rem; color: var(--muted); }
.work-kpi .work-past { display: block; font-variant-numeric: tabular-nums; }
.work-kpi-warn b { color: #83451F; }
.work-filter { display: flex; flex-wrap: wrap; gap: 0.6rem; margin: 0 0 1rem; }
.work-filter label { display: flex; flex-direction: column; gap: 0.2rem; font-size: 0.8rem; color: var(--muted); flex: 1 1 8rem; max-width: 16rem; }
.work-filter select { font: inherit; font-size: 1rem; color: var(--fg); width: 100%; padding: 0.45rem 0.6rem; border: 1px solid var(--border); border-radius: 8px; background: var(--surface); }
.work-charts { display: grid; align-items: start; grid-template-columns: repeat(auto-fit, minmax(min(100%, 19rem), 1fr)); gap: 1rem; margin: 0.8rem 0; }
.work-chart { margin: 0; min-width: 0; background: var(--surface); border: 1px solid var(--border); border-radius: 8px; padding: 0.8rem 1rem; }
.work-chart h3 { margin: 0 0 0.4rem; font-size: 0.95rem; }
.work-chart figcaption { font-size: 0.95rem; font-weight: 600; margin-bottom: 0.4rem; overflow-wrap: anywhere; }
.work-chart figcaption .work-meta { display: block; font-weight: 400; }
.work-chart svg { display: block; width: 100%; height: auto; }
.work-chart text { font-size: 11px; fill: var(--muted); }
.work-bar-row { display: block; padding: 0.45rem 0; color: var(--fg); text-decoration: none; }
.work-bar-row:hover .work-bar-name { text-decoration: underline; }
.work-bar-name { margin-right: 0.6rem; overflow-wrap: anywhere; }
.work-bar { display: flex; gap: 1px; height: 0.7rem; border-radius: 4px; overflow: hidden; margin-top: 0.25rem; }
.work-legend { font-size: 0.82rem; color: var(--muted); margin: 0; }
.work-legend span { display: inline-block; width: 0.7rem; height: 0.7rem; border-radius: 2px; margin-left: 0.6rem; }
.work-seg-done { background: #3E5A40; }
.work-seg-doing { background: #C9973F; }
.work-seg-stopped { background: #A8452A; }
.work-seg-todo { background: #CFC7B8; }
.work-scroll { overflow-x: auto; }
.work-table { width: 100%; border-collapse: collapse; font-size: 0.9rem; }
.work-table th, .work-table td { text-align: left; padding: 0.5rem 0.7rem 0.5rem 0; border-bottom: 1px solid var(--hairline); white-space: nowrap; }
.work-table td:first-child { white-space: normal; min-width: 12rem; }
.work-table th { cursor: pointer; color: var(--muted); font-weight: 600; }
.work-table th[aria-sort="ascending"]::after { content: " ▲"; }
.work-table th[aria-sort="descending"]::after { content: " ▼"; }
.work-options { border: 0; margin: 0; padding: 0; min-width: 0; display: flex; flex-direction: column; gap: 0.7rem; }
.work-headline { margin: 0 0 0.6rem; font-weight: 600; }
.work-options[hidden], .work-form label[hidden] { display: none; }
.work-form .work-option { flex-direction: row; align-items: flex-start; gap: 0.6rem; padding: 0.6rem 0.8rem; border: 1px solid var(--border); border-radius: 8px; background: var(--surface); color: var(--fg); cursor: pointer; }
.work-form .work-option input { width: auto; flex: none; margin-top: 0.35rem; }
.work-option span { min-width: 0; overflow-wrap: anywhere; }
.work-option:has(input:checked) { border-color: var(--accent); box-shadow: inset 0 0 0 1px var(--accent); }
.work-ask-row { border-bottom: 1px solid var(--hairline); }
.work-ask-row summary { padding: 0.6rem 0; font-weight: 600; cursor: pointer; overflow-wrap: anywhere; }
.work-ask-row summary .work-meta, .work-ask-row summary .work-line-now { font-weight: 400; }
.work-ask-row summary b { color: #83451F; }
.work-ask-row[open] { padding-bottom: 1rem; }
.work-line { border-bottom: 1px solid var(--hairline); padding: 0.7rem 0; }
.work-line .work-bar-name { font-weight: 600; }
.work-line b, .work-card .work-meta b { color: #83451F; }
.work-line-now { display: block; margin-top: 0.35rem; font-size: 0.92rem; overflow-wrap: anywhere; }
.work-err { color: #83451F; font-size: 0.9rem; }
`
