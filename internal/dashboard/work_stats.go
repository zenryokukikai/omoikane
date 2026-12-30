package dashboard

// /work-stats — the numbers behind the board: how work was added and
// finished over time, who and what it belongs to, and the measurements
// agents attach to their reports. Everything is computed from the tasks
// and reports the viewer can see; nothing is stored for it.

import (
	"fmt"
	"html/template"
	"math"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/zenryokukikai/omoikane/internal/store"
)

var workZone = time.FixedZone("JST", 9*60*60)

// quietDays: an ongoing task without a report for this long is flagged.
const quietDays = 7

type workStatsFilter struct {
	Days    int // 0 = since the first task
	Project string
	Who     string // display name; "-" = nobody assigned
	St      string // narrows the task table only
	token   string
}

// link is /work-stats with one parameter changed.
func (f workStatsFilter) link(key, val string) string {
	q := url.Values{}
	for _, kv := range [][2]string{{"days", strconv.Itoa(f.Days)}, {"project", f.Project}, {"who", f.Who}, {"st", f.St}, {"token", f.token}, {key, val}} {
		if kv[1] == "" {
			q.Del(kv[0])
		} else {
			q.Set(kv[0], kv[1])
		}
	}
	u := "/work-stats?" + q.Encode()
	if key == "st" {
		u += "#tasks"
	}
	return u
}

type workOpt struct {
	Value, Label string
	On           bool
}

type workKPI struct {
	Label, Link string
	N           int
	Warn        bool
}

type workSeg struct {
	Kind, Label string
	N           int
}

type workBar struct {
	Name, Link  string
	Done, Total int
	Segs        []workSeg
}

type workChart struct {
	Title, Sub string
	SVG        template.HTML
}

type workRow struct {
	T        *store.WorkTask
	Order    int
	Reported time.Time
	Finished string
}

type workStats struct {
	Page                          bool // the /work-stats page itself
	Periods, ProjectOpts, WhoOpts []workOpt
	KPIs                          []workKPI
	Trend, Metrics, MoreMetrics   []workChart // MoreMetrics: folded on /work-stats
	ByProject, ByWho              []workBar
	Rows, Table                   []workRow
	StLabel, AllLink              string
}

func allTasks(board []*store.WorkProject) []*store.WorkTask {
	var out []*store.WorkTask
	for _, p := range board {
		out = append(out, p.Tasks...)
	}
	return out
}

// workDay is the JST calendar day of t.
func workDay(t time.Time) time.Time {
	y, m, d := t.In(workZone).Date()
	return time.Date(y, m, d, 0, 0, 0, 0, workZone)
}

func newWorkStats(v *workView, tasks []*store.WorkTask, reports []*store.WorkReport, f workStatsFilter) *workStats {
	now := time.Now()
	today := workDay(now)
	st := &workStats{AllLink: f.link("st", "")}
	who := func(t *store.WorkTask) string {
		if t.Assignee == "" {
			return "-"
		}
		return v.Who(t.Assignee)
	}

	var from time.Time
	if f.Days > 0 {
		from = today.AddDate(0, 0, 1-f.Days)
	}
	kept := map[string]bool{}
	var in []*store.WorkTask
	for _, t := range tasks {
		if (f.Project == "" || t.ProjectID == f.Project) && (f.Who == "" || who(t) == f.Who) {
			in = append(in, t)
			kept[t.ID] = true
		}
	}

	// The headline numbers; each opens the matching rows of the table.
	kinds := []struct {
		key, label string
		warn       bool
		match      func(*store.WorkTask, workRow) bool
	}{
		{"open", "残り", false, func(t *store.WorkTask, _ workRow) bool { return workSegKind(t.Status) != "done" }},
		{"doing", "進行中", false, func(t *store.WorkTask, _ workRow) bool { return t.Status == store.WorkDoing }},
		{"stopped", "停止中・判断待ち", true, func(t *store.WorkTask, _ workRow) bool { return workSegKind(t.Status) == "stopped" }},
		{"late", "期限切れ", true, func(t *store.WorkTask, _ workRow) bool {
			return workSegKind(t.Status) != "done" && t.DueOn != "" && t.DueOn < today.Format("2006-01-02")
		}},
		{"quiet", fmt.Sprintf("進行中で%d日以上報告なし", quietDays), true, func(t *store.WorkTask, r workRow) bool {
			return t.Status == store.WorkDoing && now.Sub(r.Reported) >= quietDays*24*time.Hour
		}},
		{"done", "完了", false, func(t *store.WorkTask, _ workRow) bool {
			return t.Status == store.WorkDone && (t.CompletedAt == nil || !t.CompletedAt.Before(from))
		}},
	}
	if f.Days > 0 {
		kinds[len(kinds)-1].label = fmt.Sprintf("%d日間に完了", f.Days)
	}
	order := map[string]int{}
	for i, s := range store.WorkStatuses {
		order[s] = i
	}
	for _, t := range in {
		r := workRow{T: t, Order: order[t.Status], Reported: t.CreatedAt}
		if t.LastReport != nil {
			r.Reported = t.LastReport.CreatedAt
		}
		if t.CompletedAt != nil {
			r.Finished = t.CompletedAt.In(workZone).Format("2006-01-02")
		}
		st.Rows = append(st.Rows, r)
	}
	st.Table = st.Rows
	for _, k := range kinds {
		var match []workRow
		for _, r := range st.Rows {
			if r.T.Status != store.WorkCancelled && k.match(r.T, r) {
				match = append(match, r)
			}
		}
		st.KPIs = append(st.KPIs, workKPI{Label: k.label, N: len(match), Link: f.link("st", k.key), Warn: k.warn && len(match) > 0})
		if f.St == k.key {
			st.Table, st.StLabel = match, k.label
		}
	}

	st.ByProject = workBars(in, func(t *store.WorkTask) (string, string) {
		return v.ProjectName(t.ProjectID), f.link("project", t.ProjectID)
	})
	st.ByWho = workBars(in, func(t *store.WorkTask) (string, string) {
		w := who(t)
		if w == "-" {
			return "未定", f.link("who", w)
		}
		return w, f.link("who", w)
	})

	var seen []*store.WorkReport
	for _, r := range reports {
		mine := kept[r.TaskID] || (r.TaskID == "" && f.Who == "" && (f.Project == "" || r.ProjectID == f.Project))
		if mine {
			seen = append(seen, r)
		}
	}
	st.Trend = trendCharts(in, seen, from, today)
	inPeriod := seen[:0:0]
	for _, r := range seen {
		if !r.CreatedAt.Before(from) {
			inPeriod = append(inPeriod, r)
		}
	}
	st.Metrics = metricCharts(inPeriod)
	return st
}

// workSegKind folds the statuses into the four parts of a bar;
// cancelled work has none.
func workSegKind(status string) string {
	switch status {
	case store.WorkDone:
		return "done"
	case store.WorkDoing:
		return "doing"
	case store.WorkBlocked, store.WorkNeedsDecision:
		return "stopped"
	case store.WorkTodo:
		return "todo"
	}
	return ""
}

func workBars(tasks []*store.WorkTask, by func(*store.WorkTask) (name, link string)) []workBar {
	idx, out := map[string]int{}, []workBar{}
	for _, t := range tasks {
		kind := workSegKind(t.Status)
		if kind == "" {
			continue
		}
		name, link := by(t)
		i, ok := idx[link]
		if !ok {
			i = len(out)
			idx[link] = i
			out = append(out, workBar{Name: name, Link: link, Segs: []workSeg{
				{Kind: "done", Label: "完了"}, {Kind: "doing", Label: "進行中"},
				{Kind: "stopped", Label: "停止中・判断待ち"}, {Kind: "todo", Label: "これから"}}})
		}
		b := &out[i]
		b.Total++
		if kind == "done" {
			b.Done++
		}
		for j := range b.Segs {
			if b.Segs[j].Kind == kind {
				b.Segs[j].N++
			}
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].Total-out[i].Done > out[j].Total-out[j].Done })
	return out
}

// ---- charts ----------------------------------------------------------

type statusChange struct {
	at time.Time
	to string
}

// trendCharts replays each task's status changes from the report log.
func trendCharts(tasks []*store.WorkTask, reports []*store.WorkReport, from, today time.Time) []workChart {
	if len(tasks) == 0 {
		return nil
	}
	log := map[string][]statusChange{}
	first := map[string]string{}             // status a task was created with
	for i := len(reports) - 1; i >= 0; i-- { // oldest first
		if r := reports[i]; r.TaskID != "" && r.ToStatus != "" {
			if _, ok := first[r.TaskID]; !ok {
				first[r.TaskID] = r.FromStatus
			}
			log[r.TaskID] = append(log[r.TaskID], statusChange{r.CreatedAt, r.ToStatus})
		}
	}
	start := today
	for _, t := range tasks {
		s := t.Status
		if v, ok := first[t.ID]; ok {
			s = v
		}
		log[t.ID] = append([]statusChange{{t.CreatedAt, s}}, log[t.ID]...)
		if d := workDay(t.CreatedAt); d.Before(start) {
			start = d
		}
	}
	start = start.AddDate(0, 0, -1) // the line starts at zero
	if start.Before(from) {
		start = from
	}
	at := func(id string, end time.Time) string {
		s := ""
		for _, c := range log[id] {
			if c.at.Before(end) {
				s = c.to
			}
		}
		return s
	}
	// total and done at the end of each day; the day before start gives
	// the first bar its base.
	count := func(day time.Time) (total, done float64) {
		end := day.AddDate(0, 0, 1)
		for _, t := range tasks {
			switch workSegKind(at(t.ID, end)) {
			case "":
			case "done":
				total, done = total+1, done+1
			default:
				total++
			}
		}
		return total, done
	}
	all, fin := chartLine{Name: "全部", Color: "#8A8378"}, chartLine{Name: "完了", Color: "#3E5A40", Fill: true}
	for d := start; !d.After(today); d = d.AddDate(0, 0, 1) {
		total, done := count(d)
		all.Pts = append(all.Pts, chartPt{d, total})
		fin.Pts = append(fin.Pts, chartPt{d, done})
	}

	// Finished per day, or per week when the period is long.
	step, unit := 1, "1日ごと"
	if len(fin.Pts) > 31 {
		step, unit = 7, "1週間ごと"
	}
	var bars []chartPt
	for end := len(fin.Pts) - 1; end >= 0; end -= step {
		b := max(end-step+1, 0)
		n := 0
		until, since := fin.Pts[end].At.AddDate(0, 0, 1), fin.Pts[b].At
		for _, t := range tasks {
			if t.CompletedAt != nil && !t.CompletedAt.Before(since) && t.CompletedAt.Before(until) {
				n++
			}
		}
		bars = append([]chartPt{{since, float64(n)}}, bars...)
	}
	return []workChart{
		{Title: "タスクの数", Sub: "2本の間が残り", SVG: lineSVG([]chartLine{all, fin}, true, "件")},
		{Title: "完了した数", Sub: unit, SVG: barSVG(bars, "件")},
	}
}

// metricCharts draws one chart per (task or project, metric name), the
// most recently reported first. reports are newest first.
func metricCharts(reports []*store.WorkReport) []workChart {
	type series struct {
		title, sub, unit string
		pts              []chartPt
	}
	idx, all := map[string]int{}, []*series{}
	for _, r := range reports {
		for _, m := range r.Metrics {
			key := r.ProjectID + "\x00" + r.TaskID + "\x00" + m.Name
			i, ok := idx[key]
			if !ok {
				i = len(all)
				idx[key] = i
				all = append(all, &series{title: m.Name, sub: r.TaskTitle, unit: m.Unit})
			}
			all[i].pts = append(all[i].pts, chartPt{r.CreatedAt.In(workZone), *m.Value})
		}
	}
	var out []workChart
	for _, s := range all {
		sort.SliceStable(s.pts, func(i, j int) bool { return s.pts[i].At.Before(s.pts[j].At) })
		last := s.pts[len(s.pts)-1].V
		c := workChart{Title: s.title + " " + num(last) + s.unit, Sub: s.sub,
			SVG: lineSVG([]chartLine{{Color: "#8A4B2A", Pts: s.pts, Dots: true}}, false, s.unit)}
		out = append(out, c)
	}
	return out
}

type chartPt struct {
	At time.Time
	V  float64
}

type chartLine struct {
	Name, Color string
	Pts         []chartPt
	Fill, Dots  bool
}

// The drawing area, in viewBox units: about the CSS pixels of a phone, so
// the labels stay readable there.
const (
	chartW, chartH         = 340.0, 180.0
	chartL, chartR         = 40.0, 34.0
	chartTop, chartBottom  = 12.0, 22.0
	chartPlotW, chartPlotH = chartW - chartL - chartR, chartH - chartTop - chartBottom
)

func num(v float64) string {
	return strconv.FormatFloat(math.Round(v*1000)/1000, 'f', -1, 64)
}

// niceAxis picks round tick values covering lo..hi.
func niceAxis(lo, hi float64, whole bool) (min, max, step float64) {
	if hi <= lo {
		pad := math.Abs(hi) * 0.1
		if pad == 0 {
			pad = 1
		}
		if lo != 0 || whole {
			hi += pad
		}
		if !whole {
			lo -= pad
		}
	}
	raw := (hi - lo) / 4
	mag := math.Pow(10, math.Floor(math.Log10(raw)))
	step = 10 * mag
	for _, m := range []float64{1, 2, 5} {
		if raw <= m*mag {
			step = m * mag
			break
		}
	}
	if whole && step < 1 {
		step = 1
	}
	return math.Floor(lo/step) * step, math.Ceil(hi/step) * step, step
}

func chartOpen(b *strings.Builder, label string, min, max, step float64) (y func(float64) float64) {
	y = func(v float64) float64 { return chartTop + chartPlotH*(1-(v-min)/(max-min)) }
	fmt.Fprintf(b, `<svg viewBox="0 0 %g %g" role="img" aria-label="%s">`, chartW, chartH, template.HTMLEscapeString(label))
	for i := 0; ; i++ {
		v := min + float64(i)*step
		if v > max+step/2 {
			break
		}
		fmt.Fprintf(b, `<line x1="%g" x2="%g" y1="%.1f" y2="%.1f" stroke="#E6E1D8"/><text x="%g" y="%.1f" text-anchor="end">%s</text>`,
			chartL, chartW-chartR, y(v), y(v), chartL-5, y(v)+4, num(v))
	}
	return y
}

func chartDates(b *strings.Builder, first, last time.Time) {
	layout := "1/2"
	if workDay(first).Equal(workDay(last)) && !first.Equal(last) {
		layout = "15:04"
	}
	fmt.Fprintf(b, `<text x="%g" y="%g">%s</text>`, chartL, chartH-5, first.Format(layout))
	if a, z := first.Format(layout), last.Format(layout); a != z {
		fmt.Fprintf(b, `<text x="%g" y="%g" text-anchor="end">%s</text>`, chartW-chartR, chartH-5, z)
	}
}

// lineSVG draws lines on a time axis. counts = whole numbers from zero.
func lineSVG(lines []chartLine, counts bool, unit string) template.HTML {
	lo, hi := math.Inf(1), math.Inf(-1)
	for _, l := range lines {
		for _, p := range l.Pts {
			lo, hi = math.Min(lo, p.V), math.Max(hi, p.V)
		}
	}
	if counts {
		lo = 0
	}
	ref := lines[0].Pts
	first, last := ref[0].At, ref[len(ref)-1].At
	var b strings.Builder
	min, max, step := niceAxis(lo, hi, counts)
	y := chartOpen(&b, "折れ線グラフ", min, max, step)
	x := func(t time.Time) float64 {
		if !last.After(first) {
			return chartL + chartPlotW/2
		}
		return chartL + chartPlotW*float64(t.Sub(first))/float64(last.Sub(first))
	}
	labels := []float64{}
	for _, l := range lines {
		var pts strings.Builder
		for _, p := range l.Pts {
			fmt.Fprintf(&pts, "%.1f,%.1f ", x(p.At), y(p.V))
		}
		if l.Fill {
			fmt.Fprintf(&b, `<polygon points="%s%.1f,%.1f %.1f,%.1f" fill="%s" fill-opacity="0.18"/>`,
				pts.String(), x(last), y(min), x(first), y(min), l.Color)
		}
		fmt.Fprintf(&b, `<polyline points="%s" fill="none" stroke="%s" stroke-width="2" stroke-linejoin="round"/>`, pts.String(), l.Color)
		for _, p := range l.Pts {
			r, op := 3.5, "1"
			if !l.Dots {
				r, op = 5, "0" // only a hover target
			}
			fmt.Fprintf(&b, `<circle cx="%.1f" cy="%.1f" r="%g" fill="%s" fill-opacity="%s"><title>%s %s%s%s</title></circle>`,
				x(p.At), y(p.V), r, l.Color, op, p.At.Format("1/2"), template.HTMLEscapeString(l.Name), num(p.V), template.HTMLEscapeString(unit))
		}
		if l.Name != "" {
			ly := y(l.Pts[len(l.Pts)-1].V) + 4
			for _, used := range labels {
				if math.Abs(ly-used) < 12 {
					ly = used + 12
				}
			}
			labels = append(labels, ly)
			fmt.Fprintf(&b, `<text x="%g" y="%.1f" style="fill:%s">%s</text>`, chartW-chartR+4, ly, l.Color, l.Name)
		}
	}
	chartDates(&b, first, last)
	b.WriteString(`</svg>`)
	return template.HTML(b.String()) //nolint:gosec // numbers, fixed strings and escaped text only
}

func barSVG(pts []chartPt, unit string) template.HTML {
	hi := 0.0
	for _, p := range pts {
		hi = math.Max(hi, p.V)
	}
	var b strings.Builder
	min, max, step := niceAxis(0, hi, true)
	y := chartOpen(&b, "棒グラフ", min, max, step)
	slot := chartPlotW / float64(len(pts))
	w := math.Min(slot*0.7, 28)
	for i, p := range pts {
		fmt.Fprintf(&b, `<rect x="%.1f" y="%.1f" width="%.1f" height="%.1f" fill="#3E5A40"><title>%s %s%s</title></rect>`,
			chartL+slot*float64(i)+(slot-w)/2, y(p.V), w, y(0)-y(p.V), p.At.Format("1/2"), num(p.V), unit)
	}
	chartDates(&b, pts[0].At, pts[len(pts)-1].At)
	b.WriteString(`</svg>`)
	return template.HTML(b.String()) //nolint:gosec // numbers and fixed strings only
}

func (h *Handler) workStatsPage(w http.ResponseWriter, r *http.Request) {
	ctx, q := r.Context(), r.URL.Query()
	f := workStatsFilter{Days: 30, Project: q.Get("project"), Who: q.Get("who"), St: q.Get("st"), token: q.Get("token")}
	if d, err := strconv.Atoi(q.Get("days")); err == nil && d >= 0 && d <= 3650 {
		f.Days = d
	}
	v, err := h.newWorkView(ctx)
	if err != nil {
		workFail(w, r, err)
		return
	}
	board, err := h.Store.ListWorkProjects(ctx)
	if err != nil {
		workFail(w, r, err)
		return
	}
	reports, err := h.Store.ListWorkReports(ctx, store.WorkFilter{Limit: -1})
	if err != nil {
		workFail(w, r, err)
		return
	}
	projects, people := []workOpt{{"", "すべて", f.Project == ""}}, []workOpt{{"", "全員", f.Who == ""}}
	for _, p := range board {
		v.projectNames[p.ProjectID] = p.Name
		projects = append(projects, workOpt{p.ProjectID, p.Name, f.Project == p.ProjectID})
	}
	tasks := allTasks(board)
	names := map[string]bool{}
	for _, t := range tasks {
		n := v.Who(t.Assignee)
		if n == "" {
			n = "-"
		}
		names[n] = true
	}
	sorted := make([]string, 0, len(names))
	for n := range names {
		sorted = append(sorted, n)
	}
	sort.Strings(sorted)
	for _, n := range sorted {
		label := n
		if n == "-" {
			label = "未定"
		}
		people = append(people, workOpt{n, label, f.Who == n})
	}
	v.Stats = newWorkStats(v, tasks, reports, f)
	if m := v.Stats.Metrics; len(m) > 6 {
		v.Stats.Metrics, v.Stats.MoreMetrics = m[:6], m[6:]
	}
	v.Stats.Page, v.Stats.ProjectOpts, v.Stats.WhoOpts = true, projects, people
	for _, d := range []int{7, 30, 90, 365, 0} {
		o := workOpt{strconv.Itoa(d), fmt.Sprintf("%d日間", d), f.Days == d}
		if d == 0 {
			o.Label = "全期間"
		}
		v.Stats.Periods = append(v.Stats.Periods, o)
	}
	h.renderWork(w, r, "work_stats", "仕事の推移と集計", v)
}
