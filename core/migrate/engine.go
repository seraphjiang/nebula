package migrate

import (
	"context"
	"errors"
	"fmt"
	"math/rand/v2"
	"net/http"
	"os"
	"strings"
	"sync"
	"time"
)

// Env is what the host supplies to the engine. Only Registry and HTTP are required.
type Env struct {
	Registry *Registry
	// Allow filters registry lookups by owner (per tenant enablement); nil allows all.
	Allow Allow
	// HTTP returns the connector grade client (netguard) restricted to the job's allowedAddressRanges.
	HTTP func(narrow []string) (*http.Client, error)
	// LookupEnv resolves secretRef env entries (default os.LookupEnv).
	LookupEnv func(string) (string, bool)
	// ReadSecretFile resolves secretRef file entries (default: file read, refused when readable by group or others).
	ReadSecretFile func(path string) (string, error)
	Now            func() time.Time
	// Backoff is the first retry delay of a failing task (default 500ms, doubling, capped at 30s).
	Backoff time.Duration
	Log     func(format string, args ...any)
}

func (e *Env) now() time.Time {
	if e.Now != nil {
		return e.Now()
	}
	return time.Now()
}

func (e *Env) logf(format string, a ...any) {
	if e.Log != nil {
		e.Log(format, a...)
	}
}

// ReadSecretFileDefault reads a secret file and refuses group or world readable files.
func ReadSecretFileDefault(path string) (string, error) {
	fi, err := os.Stat(path)
	if err != nil {
		return "", err
	}
	if fi.Mode().Perm()&0o077 != 0 {
		return "", fmt.Errorf("secret file %s must not be readable by group or others (chmod 600)", path)
	}
	b, err := os.ReadFile(path)
	return strings.TrimSpace(string(b)), err
}

func (e *Env) secrets(ep Endpoint, which string) (func(string) (string, bool), error) {
	lookup := e.LookupEnv
	if lookup == nil {
		lookup = os.LookupEnv
	}
	read := e.ReadSecretFile
	if read == nil {
		read = ReadSecretFileDefault
	}
	vals := map[string]string{}
	for k, v := range ep.Resolved {
		vals[k] = v
	}
	for _, name := range sortedKeys(ep.Secrets) {
		r := ep.Secrets[name]
		switch {
		case r.Env != "":
			v, ok := lookup(r.Env)
			if !ok || v == "" {
				return nil, fmt.Errorf("%s secret %q: environment variable %s is not set", which, name, r.Env)
			}
			vals[name] = v
		default:
			v, err := read(r.File)
			if err != nil {
				return nil, fmt.Errorf("%s secret %q: cannot read file %s", which, name, r.File) // no error text: it may echo content
			}
			if v == "" {
				return nil, fmt.Errorf("%s secret %q: file %s is empty", which, name, r.File)
			}
			vals[name] = v
		}
	}
	return func(n string) (string, bool) { v, ok := vals[n]; return v, ok }, nil
}

// Session is an opened job: source and sink instances plus the resolved time range and selection.
type Session struct {
	Job      *Job
	Source   Source
	Sink     Sink
	From, To time.Time
	Warnings []string
	srcDesc  Descriptor
	env      *Env
}

// Close releases the source and the sink.
func (s *Session) Close() error {
	return errors.Join(s.Source.Close(), s.Sink.Close())
}

// Open validates the job against the registered types, resolves secrets and builds the source and the sink. It does
// not contact either store (factories may, but must not write).
func (e *Env) Open(ctx context.Context, j *Job) (*Session, error) {
	if e.Registry == nil || e.HTTP == nil {
		return nil, errors.New("migrate: Env needs Registry and HTTP")
	}
	if err := j.CheckOrigin(); err != nil {
		return nil, err
	}
	st, ok := e.Registry.Source(j.Source.Type, e.Allow)
	if !ok {
		return nil, fmt.Errorf("unknown source type %q (available: %s)", j.Source.Type, descIDs(e.Registry.Sources(e.Allow)))
	}
	kt, ok := e.Registry.Sink(j.Sink.Type, e.Allow)
	if !ok {
		return nil, fmt.Errorf("unknown sink type %q (available: %s)", j.Sink.Type, descIDs(e.Registry.Sinks(e.Allow)))
	}
	if err := ValidateConfig(st.Descriptor.ConfigSchema, j.Source.Config); err != nil {
		return nil, fmt.Errorf("source %s: %w", j.Source.Type, err)
	}
	if err := ValidateConfig(kt.Descriptor.ConfigSchema, j.Sink.Config); err != nil {
		return nil, fmt.Errorf("sink %s: %w", j.Sink.Type, err)
	}
	from, to, err := j.Range(e.now())
	if err != nil {
		return nil, err
	}
	sel := Selection{Names: j.Selection.Names, Exclude: j.Selection.Exclude, From: from, To: to, Filter: j.Selection.Filter, Options: map[string]any{}}
	for k, v := range j.Selection.Options {
		sel.Options[k] = v
	}
	if j.Source.Mapping != nil {
		sel.Options["mapping"] = j.Source.Mapping
	}
	if j.Run.Step > 0 {
		sel.Options["step"] = j.Run.Step.D().String()
	}
	s := &Session{Job: j, From: from, To: to, srcDesc: st.Descriptor, env: e}
	if j.Selection.FilterLanguage != "" && j.Selection.Filter != "" && j.Selection.FilterLanguage != st.Descriptor.QueryLanguage {
		tr, ok := e.Registry.Translator(j.Selection.FilterLanguage, st.Descriptor.QueryLanguage, e.Allow)
		if !ok {
			return nil, fmt.Errorf("selection.filter is %s but %s reads %s and no translator for that pair is installed",
				j.Selection.FilterLanguage, j.Source.Type, st.Descriptor.QueryLanguage)
		}
		res, err := tr.Translate(ctx, TranslateRequest{Text: j.Selection.Filter, From: j.Selection.FilterLanguage, To: st.Descriptor.QueryLanguage})
		if err != nil {
			return nil, fmt.Errorf("translating selection.filter: %w", err)
		}
		if res.Report.Status() == StatusUnsupported || res.Text == "" {
			return nil, fmt.Errorf("selection.filter cannot be translated from %s to %s: %s", j.Selection.FilterLanguage, st.Descriptor.QueryLanguage, firstMessage(res.Report))
		}
		if res.Report.Status() == StatusApproximate {
			s.Warnings = append(s.Warnings, "selection.filter was translated approximately: "+firstMessage(res.Report))
		}
		sel.Filter = res.Text
	}
	srcSecret, err := e.secrets(j.Source, "source")
	if err != nil {
		return nil, err
	}
	snkSecret, err := e.secrets(j.Sink, "sink")
	if err != nil {
		return nil, err
	}
	srcHTTP, err := e.HTTP(j.Source.AllowedAddressRanges)
	if err != nil {
		return nil, err
	}
	snkHTTP, err := e.HTTP(j.Sink.AllowedAddressRanges)
	if err != nil {
		return nil, err
	}
	s.Source, err = st.New(ctx, Params{Config: j.Source.Config, Secret: srcSecret, HTTP: srcHTTP, Selection: sel})
	if err != nil {
		return nil, fmt.Errorf("source %s: %w", j.Source.Type, err)
	}
	s.Sink, err = kt.New(ctx, Params{Config: j.Sink.Config, Secret: snkSecret, HTTP: snkHTTP, Selection: sel})
	if err != nil {
		_ = s.Source.Close()
		return nil, fmt.Errorf("sink %s: %w", j.Sink.Type, err)
	}
	return s, nil
}

func firstMessage(r Report) string {
	for _, it := range r.Items {
		if it.Message != "" {
			return it.Message
		}
	}
	return "see report"
}

func descIDs(d []Descriptor) string {
	var ids []string
	for _, x := range d {
		ids = append(ids, x.ID)
	}
	return strings.Join(ids, ", ")
}

// PlannedStream is a stream with its windows.
type PlannedStream struct {
	Stream  Stream    `json:"stream"`
	From    time.Time `json:"from"`
	To      time.Time `json:"to"`
	Windows int       `json:"windows"`
}

// Plan is the read only description of a job.
type Plan struct {
	Name     string           `json:"name"`
	Source   string           `json:"source"`
	Sink     string           `json:"sink"`
	From     time.Time        `json:"from,omitzero"`
	To       time.Time        `json:"to,omitzero"`
	Streams  []PlannedStream  `json:"streams"`
	Tasks    int              `json:"tasks"`
	TotalEst int64            `json:"estimatedRecords"`
	BySignal map[Signal]int64 `json:"estimatedBySignal"`
	Warnings []string         `json:"warnings,omitempty"`
}

// streamRange is the effective range of a stream: the selection, filled from what the source knows.
func (s *Session) streamRange(st Stream) (from, to time.Time, err error) {
	from, to = s.From, s.To
	if from.IsZero() {
		from = st.Min
	}
	if to.IsZero() && !st.Max.IsZero() {
		to = st.Max.Add(time.Millisecond)
	}
	if from.IsZero() || to.IsZero() {
		return from, to, fmt.Errorf("stream %s has no known time range; set selection.from and selection.to", st.Name)
	}
	if !st.Min.IsZero() && from.Before(st.Min) && s.From.IsZero() {
		from = st.Min
	}
	return from, to, nil
}

// Plan discovers the streams and computes windows and volume. It writes nothing.
func (s *Session) Plan(ctx context.Context) (*Plan, error) {
	streams, err := s.Source.Discover(ctx)
	if err != nil {
		return nil, fmt.Errorf("discover: %w", err)
	}
	p := &Plan{Name: s.Job.Name, Source: s.Job.Source.Type, Sink: s.Job.Sink.Type, From: s.From, To: s.To,
		BySignal: map[Signal]int64{}, Warnings: append([]string(nil), s.Warnings...)}
	if len(streams) == 0 {
		p.Warnings = append(p.Warnings, "the selection matches no stream")
	}
	for _, st := range streams {
		from, to, err := s.streamRange(st)
		if err != nil {
			p.Warnings = append(p.Warnings, err.Error())
			continue
		}
		w := len(Chunk(from, to, s.Job.Run.Window.D()))
		p.Streams = append(p.Streams, PlannedStream{Stream: st, From: from, To: to, Windows: w})
		p.Tasks += w
		if st.Est > 0 {
			p.TotalEst += st.Est
			p.BySignal[st.Signal] += st.Est
		}
	}
	return p, nil
}

type task struct {
	key    string
	stream Stream
	w      Window
}

func taskKey(st Stream, w Window) string {
	return st.ID + "|" + w.From.UTC().Format(time.RFC3339Nano) + "|" + w.To.UTC().Format(time.RFC3339Nano)
}

// Result summarises a run.
type Result struct {
	Tasks    int              `json:"tasks"`
	Done     int              `json:"done"`
	Skipped  int              `json:"skipped"`
	Failed   int              `json:"failed"`
	Records  map[Signal]int64 `json:"records"`
	Errors   []string         `json:"errors,omitempty"`
	Duration time.Duration    `json:"duration"`
}

// RunOptions control Run.
type RunOptions struct {
	Resume  bool // continue an existing checkpoint (required when one exists)
	Restart bool // discard an existing checkpoint
	// CheckpointPath is the host chosen checkpoint file. A job that does not come from the operator CLI must use it
	// (and must not set run.checkpoint); an operator job may use either.
	CheckpointPath string
	// OnProgress is called at the start and after every task (from several goroutines, serialised).
	OnProgress func(Progress)
}

// Progress is the live state of a run.
type Progress struct {
	Tasks   int              `json:"tasks"`
	Done    int              `json:"done"`
	Skipped int              `json:"skipped"`
	Failed  int              `json:"failed"`
	Records map[Signal]int64 `json:"records"`
}

// Run moves the data. Tasks already done in the checkpoint are skipped (Resume). It returns a non nil error when
// any task failed or the context ended.
func (s *Session) Run(ctx context.Context, opt RunOptions) (*Result, error) {
	start := time.Now()
	j := s.Job
	if err := j.CheckOrigin(); err != nil {
		return nil, err
	}
	cpPath := opt.CheckpointPath
	if cpPath == "" {
		cpPath = j.Run.Checkpoint
	}
	if cpPath == "" {
		return nil, errors.New("run.checkpoint is required (a file path)")
	}
	fp := j.Fingerprint(s.From, s.To)
	cp, err := OpenCheckpoint(cpPath, fp, j.Name, opt.Resume, opt.Restart)
	if err != nil {
		return nil, err
	}
	pl, err := s.Plan(ctx)
	if err != nil {
		return nil, err
	}
	if len(pl.Warnings) > 0 && len(pl.Streams) == 0 {
		return nil, fmt.Errorf("nothing to migrate: %s", strings.Join(pl.Warnings, "; "))
	}
	if err := s.Sink.Prepare(ctx); err != nil {
		return nil, fmt.Errorf("sink prepare: %w", err)
	}
	var tasks []task
	for _, ps := range pl.Streams {
		for _, w := range Chunk(ps.From, ps.To, j.Run.Window.D()) {
			tasks = append(tasks, task{key: taskKey(ps.Stream, w), stream: ps.Stream, w: w})
		}
	}
	res := &Result{Tasks: len(tasks), Records: map[Signal]int64{}}
	var mu sync.Mutex
	report := func() { // caller holds mu
		if opt.OnProgress == nil {
			return
		}
		rec := map[Signal]int64{}
		for k, v := range res.Records {
			rec[k] = v
		}
		opt.OnProgress(Progress{Tasks: res.Tasks, Done: res.Done, Skipped: res.Skipped, Failed: res.Failed, Records: rec})
	}
	mu.Lock()
	report()
	mu.Unlock()
	lim := newLimiter(j.Run.RecordsPerSecond)
	ch := make(chan task)
	var wg sync.WaitGroup
	for i := 0; i < j.Run.Concurrency; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for t := range ch {
				n, err := s.runTask(ctx, t, lim)
				mu.Lock()
				if err != nil {
					if ctx.Err() == nil {
						res.Failed++
						res.Errors = append(res.Errors, fmt.Sprintf("%s [%s, %s): %v", t.stream.Name, t.w.From.Format(time.RFC3339), t.w.To.Format(time.RFC3339), err))
						cp.Mark(t.key, &TaskState{Status: "failed", Error: err.Error()})
					}
				} else {
					res.Done++
					for sig, c := range n {
						res.Records[sig] += c
					}
					cp.Mark(t.key, &TaskState{Status: "done", Records: n})
				}
				serr := cp.Save()
				report()
				mu.Unlock()
				if serr != nil {
					s.env.logf("checkpoint save failed: %v", serr)
				}
			}
		}()
	}
feed:
	for _, t := range tasks {
		if cp.Done(t.key) {
			mu.Lock()
			res.Skipped++
			report()
			mu.Unlock()
			continue
		}
		select {
		case ch <- t:
		case <-ctx.Done():
			break feed
		}
	}
	close(ch)
	wg.Wait()
	res.Duration = time.Since(start)
	if err := ctx.Err(); err != nil {
		return res, fmt.Errorf("interrupted (checkpoint saved, use resume): %w", err)
	}
	if res.Failed > 0 {
		return res, fmt.Errorf("%d of %d tasks failed (see errors; resume retries them)", res.Failed, res.Tasks)
	}
	return res, nil
}

func (s *Session) runTask(ctx context.Context, t task, lim *limiter) (map[Signal]int64, error) {
	attempts := s.Job.Run.Retries + 1
	delay := s.env.Backoff
	if delay <= 0 {
		delay = 500 * time.Millisecond
	}
	var err error
	for a := 0; a < attempts; a++ {
		if a > 0 {
			d := delay << (a - 1)
			if d > 30*time.Second {
				d = 30 * time.Second
			}
			d += time.Duration(rand.Int64N(int64(d)/4 + 1))
			select {
			case <-time.After(d):
			case <-ctx.Done():
				return nil, ctx.Err()
			}
		}
		var n map[Signal]int64
		if n, err = s.attempt(ctx, t, lim); err == nil {
			return n, nil
		}
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		s.env.logf("task %s attempt %d failed: %v", t.stream.Name, a+1, err)
	}
	return nil, err
}

func (s *Session) attempt(ctx context.Context, t task, lim *limiter) (map[Signal]int64, error) {
	counts := map[Signal]int64{}
	size := s.Job.Run.BatchSize
	var buf Batch
	flush := func() error {
		if buf.Len() == 0 {
			return nil
		}
		if err := lim.wait(ctx, buf.Len()); err != nil {
			return err
		}
		if err := s.Sink.Write(ctx, buf); err != nil {
			return fmt.Errorf("sink write: %w", err)
		}
		counts[Logs] += int64(len(buf.Logs))
		counts[Traces] += int64(len(buf.Spans))
		counts[Metrics] += int64(len(buf.Points))
		buf = Batch{}
		return nil
	}
	err := s.Source.Read(ctx, t.stream, t.w, func(b Batch) error {
		s.Job.Mapping.Apply(&b)
		buf.Logs = append(buf.Logs, b.Logs...)
		buf.Spans = append(buf.Spans, b.Spans...)
		buf.Points = append(buf.Points, b.Points...)
		for buf.Len() >= size {
			head := cut(&buf, size)
			saved := buf
			buf = head
			if err := flush(); err != nil {
				return err
			}
			buf = saved
		}
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("source read: %w", err)
	}
	if err := flush(); err != nil {
		return nil, err
	}
	return counts, nil
}

// cut removes up to n records from b (logs, then spans, then points) and returns them.
func cut(b *Batch, n int) Batch {
	var out Batch
	take := func(have int) int {
		k := min(n, have)
		n -= k
		return k
	}
	k := take(len(b.Logs))
	out.Logs, b.Logs = b.Logs[:k:k], b.Logs[k:]
	k = take(len(b.Spans))
	out.Spans, b.Spans = b.Spans[:k:k], b.Spans[k:]
	k = take(len(b.Points))
	out.Points, b.Points = b.Points[:k:k], b.Points[k:]
	return out
}

// Apply runs the engine level mapping overrides on a batch.
func (m Mapping) Apply(b *Batch) {
	if len(m.Resource) == 0 && len(m.AttributeRename) == 0 && len(m.DropAttributes) == 0 {
		return
	}
	fix := func(res, attr map[string]string) (map[string]string, map[string]string) {
		if len(m.Resource) > 0 {
			if res == nil {
				res = map[string]string{}
			}
			for k, v := range m.Resource {
				if _, ok := res[k]; !ok {
					res[k] = v
				}
			}
		}
		rn := func(in map[string]string) map[string]string {
			for _, k := range m.DropAttributes {
				delete(in, k)
			}
			for from, to := range m.AttributeRename {
				if v, ok := in[from]; ok {
					delete(in, from)
					if _, exists := in[to]; !exists {
						in[to] = v
					}
				}
			}
			return in
		}
		return rn(res), rn(attr)
	}
	for i := range b.Logs {
		b.Logs[i].Resource, b.Logs[i].Attributes = fix(b.Logs[i].Resource, b.Logs[i].Attributes)
	}
	for i := range b.Spans {
		b.Spans[i].Resource, b.Spans[i].Attributes = fix(b.Spans[i].Resource, b.Spans[i].Attributes)
	}
	for i := range b.Points {
		b.Points[i].Resource, b.Points[i].Attributes = fix(b.Points[i].Resource, b.Points[i].Attributes)
	}
}

// limiter paces record throughput; rate 0 disables it.
type limiter struct {
	mu   sync.Mutex
	rate float64
	next time.Time
}

func newLimiter(perSecond int) *limiter { return &limiter{rate: float64(perSecond)} }

func (l *limiter) wait(ctx context.Context, n int) error {
	if l.rate <= 0 || n <= 0 {
		return nil
	}
	l.mu.Lock()
	now := time.Now()
	if l.next.Before(now) {
		l.next = now
	}
	at := l.next
	l.next = l.next.Add(time.Duration(float64(n) / l.rate * float64(time.Second)))
	l.mu.Unlock()
	if d := time.Until(at); d > 0 {
		select {
		case <-time.After(d):
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	return nil
}
