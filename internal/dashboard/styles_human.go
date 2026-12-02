package dashboard

// stylesHuman: the human-facing find/ask surfaces (UX pass 2026-11) —
// header main nav, the search/ask hero forms, the shared result rows
// (search, home, entries list), and the entry page's reading layout.
const stylesHuman = `/* ---- human find/ask surfaces (UX pass 2026-11) ---- */
header .brand { font-family: var(--font-serif); font-size: 1.15rem; }
header .nav-main { display: flex; gap: 0.9rem; flex-wrap: wrap; align-items: center; min-width: 0; }
header .nav-main a { color: var(--accent); font-weight: 600; white-space: nowrap; }
header .nav-main a:hover { color: var(--accent-strong); text-decoration: underline; }
.nav-ops-label { padding: 0.35rem 0.9rem 0.1rem; font-size: 0.75rem; color: var(--muted); }
.nav-ops-form { padding: 0; }
.nav-ops-form button {
  width: 100%; text-align: left; background: none; border: none; cursor: pointer;
  padding: 0.35rem 0.9rem; font: inherit; font-weight: 500; font-size: 0.9rem; color: var(--fg);
}
.nav-ops-form button:hover { background: var(--hover); }

.home-hero { display: flex; flex-direction: column; gap: 0.6rem; margin: 0.5rem 0 1.8rem; }
.search-hero, .ask-hero { display: flex; gap: 0.5rem; }
.search-hero input, .ask-hero input {
  flex: 1; min-width: 0; font: inherit; font-size: 1.05rem;
  padding: 0.7rem 0.9rem; border: 1px solid var(--border); border-radius: 10px; background: var(--surface);
}
.search-hero input:focus, .ask-hero input:focus { outline: 2px solid var(--accent); outline-offset: 1px; }
.search-hero button, .ask-hero button {
  font: inherit; font-weight: 600; padding: 0 1.1rem; border-radius: 10px; cursor: pointer; white-space: nowrap;
}
.search-hero button { background: var(--accent); color: #fff; border: 1px solid var(--accent); }
.search-hero button:hover { background: var(--accent-strong); }
.ask-hero button { background: var(--surface); color: var(--accent); border: 1px solid var(--accent); }
.ask-hero button:hover { background: var(--hover); }

.search-types { display: flex; flex-wrap: wrap; gap: 0.35rem; margin: 0.9rem 0 0.4rem; }
.search-types a {
  padding: 0.2rem 0.7rem; border-radius: 999px; border: 1px solid var(--border);
  text-decoration: none; color: var(--fg); font-size: 0.9rem; background: var(--surface);
}
.search-types a:hover { background: var(--hover); }
.search-types a.active { background: var(--accent); border-color: var(--accent); color: #fff; }
.search-summary { margin: 0.3rem 0 0.8rem; font-size: 0.9rem; }
.search-after { display: flex; flex-wrap: wrap; gap: 1rem; align-items: center; margin: 1.2rem 0; }
.search-empty { padding: 1.5rem 0; }
.ask-cta {
  display: inline-block; padding: 0.45rem 0.9rem; border-radius: 8px;
  border: 1px solid var(--accent); color: var(--accent); text-decoration: none; font-weight: 600; background: var(--surface);
}
.ask-cta:hover { background: var(--hover); }

.result-list { list-style: none; padding: 0; margin: 0; }
.result { padding: 0.75rem 0.2rem; border-bottom: 1px solid var(--hairline); overflow-wrap: anywhere; }
.result-head { display: flex; gap: 0.5rem; align-items: baseline; flex-wrap: wrap; }
.result-kind { font-size: 0.8rem; color: var(--muted); white-space: nowrap; }
.result-title { font-weight: 600; font-size: 1.02rem; color: var(--accent); text-decoration: none; }
.result-title:hover { text-decoration: underline; }
.result-snippet { margin-top: 0.2rem; font-size: 0.92rem; color: var(--fg); }
.result-snippet mark { background: #F6E3A8; color: inherit; padding: 0 0.1em; border-radius: 2px; }
.result-meta { font-size: 0.8rem; margin-top: 0.15rem; }
.home-kinds { display: flex; flex-wrap: wrap; gap: 0.9rem; margin-top: 0.8rem; font-size: 0.9rem; }
.home-projects { padding-left: 1.2rem; }
.entries-filter-fold { margin: 0.6rem 0 1rem; }
.entries-filter-fold > summary { cursor: pointer; color: var(--muted); font-size: 0.9rem; }

.entry-kicker { display: flex; gap: 0.7rem; align-items: baseline; flex-wrap: wrap; font-size: 0.88rem; }
.entry-kicker a { color: var(--muted); }
.entry-actions { display: flex; gap: 0.8rem; align-items: center; flex-wrap: wrap; margin: 0.2rem 0 1.4rem; }
.entry-author-inline { display: inline-flex; gap: 0.4rem; align-items: center; font-size: 0.9rem; }
.entry-author-inline .entry-author-avatar { width: 1.6rem; height: 1.6rem; }
.entry-body { font-size: 1.02rem; }
.field-warn { border-left: 3px solid #C0392B; padding-left: 0.8rem; }
.entry-tags { display: flex; flex-wrap: wrap; gap: 0.35rem; margin: 1rem 0; }
.entry-tags a { text-decoration: none; }
.related-list { list-style: none; padding: 0; }
.related-list li { padding: 0.35rem 0; border-bottom: 1px solid var(--hairline); overflow-wrap: anywhere; }
.related-rel { font-size: 0.8rem; margin-right: 0.3rem; }
.entry-details { margin-top: 2rem; border-top: 1px solid var(--border); padding-top: 0.8rem; }
.entry-details > summary { cursor: pointer; color: var(--muted); font-size: 0.9rem; }

.conn-card { background: var(--surface); border: 1px solid var(--border); border-radius: 10px; padding: 1rem 1.2rem; margin: 1rem 0; }
.conn-card h2 { margin-top: 0; }
.conn-perms { font-size: 0.92rem; }
.conn-form { margin: 0.8rem 0; display: flex; flex-direction: column; gap: 0.4rem; }
.conn-form input { font: inherit; padding: 0.5rem 0.7rem; border: 1px solid var(--border); border-radius: 8px; }
.conn-form button { align-self: flex-start; }
.conn-danger { background: none; border: 1px solid #C0392B; color: #C0392B; border-radius: 8px; padding: 0.35rem 0.8rem; cursor: pointer; font: inherit; }

@media (max-width: 720px) {
  /* The nav takes its own row and wraps; the home/search pages carry a
     hero search box, so the header box is redundant on a phone. */
  header .nav-main { order: 3; flex-basis: 100%; gap: 0.3rem 0.9rem; font-size: 0.92rem; }
  header .header-search { display: none; }
}
@media (max-width: 640px) {
  .search-hero, .ask-hero { flex-direction: column; }
  .search-hero button, .ask-hero button { padding: 0.6rem; }
}
`
