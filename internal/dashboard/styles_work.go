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
.work-err { color: #83451F; font-size: 0.9rem; }
`
