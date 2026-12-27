package migratesvc

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"regexp"
	"strings"

	"nebula.dev/nebula/core/migrate"
	"nebula.dev/nebula/core/migrate/dashboards"
	"nebula.dev/nebula/core/server/apierr"
	"nebula.dev/nebula/core/server/tenant"
)

// TranslateRequest is the body of the query translation.
type TranslateRequest struct {
	From  string            `json:"from"`
	To    string            `json:"to"`
	Text  string            `json:"text"`
	Hints map[string]string `json:"hints,omitempty"`
	// JobID attaches the result to a migration's report.
	JobID string `json:"jobId,omitempty"`
}

// TranslateResponse is the converted query and what is known about its fidelity.
type TranslateResponse struct {
	Text   string         `json:"text"`
	Status string         `json:"status"`
	Report migrate.Report `json:"report"`
}

// Translate converts one query through the registered translators.
func (s *Service) Translate(ctx context.Context, rq TranslateRequest) (*TranslateResponse, error) {
	p, err := s.admin(ctx)
	if err != nil {
		return nil, err
	}
	if rq.From == "" || rq.To == "" || strings.TrimSpace(rq.Text) == "" || len(rq.Text) > 64<<10 {
		return nil, apierr.Validation("from, to and a query text of at most 64 KB are required", "")
	}
	var job *Job
	if rq.JobID != "" {
		if job, err = s.get(ctx, p.TenantID, rq.JobID); err != nil {
			return nil, err
		}
		if !job.Spec.Scope.Queries {
			return nil, apierr.Validation("this migration does not include queries", "")
		}
	}
	tr, ok := s.o.Registry.Translator(rq.From, rq.To, nil)
	if !ok {
		return nil, apierr.New(http.StatusUnprocessableEntity, "no_translator", fmt.Sprintf("no translator from %s to %s is installed", rq.From, rq.To), "See the types operation for the available pairs.")
	}
	res, err := tr.Translate(ctx, migrate.TranslateRequest{Text: rq.Text, From: rq.From, To: rq.To, Hints: rq.Hints})
	if err != nil {
		return nil, apierr.New(http.StatusUnprocessableEntity, "translate_failed", err.Error(), "")
	}
	out := &TranslateResponse{Text: res.Text, Status: res.Report.Status(), Report: res.Report}
	s.audit(ctx, "migrate.query.translate", rq.JobID, out.Status, map[string]any{"from": rq.From, "to": rq.To, "bytes": len(rq.Text)})
	if job != nil {
		job.Artifacts.Queries = append(job.Artifacts.Queries, QueryArtifact{From: rq.From, To: rq.To, Text: rq.Text, Result: res.Text, Status: out.Status, Report: res.Report})
		if len(job.Artifacts.Queries) > 500 {
			job.Artifacts.Queries = job.Artifacts.Queries[len(job.Artifacts.Queries)-500:]
		}
		s.saveArtifacts(p.TenantID, job)
	}
	return out, nil
}

func (s *Service) saveArtifacts(tn string, j *Job) {
	s.setJSON(tn, j.ID, "artifacts", j.Artifacts)
	if !j.Spec.Scope.Data && j.State == "draft" {
		s.setState(tn, j.ID, "completed", "")
	}
}

// ImportRequest imports a dashboard export (the file content) with one of the registered importers.
type ImportRequest struct {
	Importer string `json:"importer"`
	Content  string `json:"content"`
	// Bindings maps the datasource placeholders of the import (see dashboard.datasources) to datasource ids of the
	// tenant. Saving needs every placeholder bound.
	Bindings map[string]string `json:"bindings,omitempty"`
	Save     bool              `json:"save"`
	JobID    string            `json:"jobId,omitempty"`
}

// ImportedDashboard summarises one converted dashboard.
type ImportedDashboard struct {
	ID           string                     `json:"id"`
	Name         string                     `json:"name"`
	Panels       int                        `json:"panels"`
	Skipped      []dashboards.Skipped       `json:"skipped,omitempty"`
	Placeholders []dashboards.DatasourceRef `json:"placeholders,omitempty"`
	Saved        bool                       `json:"saved"`
	SavedID      string                     `json:"savedId,omitempty"`
	Open         string                     `json:"open,omitempty"`
}

// ImportResponse is the outcome of an import.
type ImportResponse struct {
	Dashboards []ImportedDashboard `json:"dashboards"`
	Report     migrate.Report      `json:"report"`
	Status     string              `json:"status"`
	Unbound    []string            `json:"unbound,omitempty"`
}

var keySafe = regexp.MustCompile(`[^A-Za-z0-9._:-]+`)

const placeholderPrefix = dashboards.Placeholder

// vizResolver maps a source alias or a type id to a registered visualization type id through the tenant's registry
// (blocked packs do not count). Nil means the importers' built-in table of the wave 1 packs.
func (s *Service) vizResolver(ctx context.Context) func(string) (string, bool) {
	if s.o.VizTypes == nil {
		return nil
	}
	m, err := s.o.VizTypes(ctx)
	if err != nil || len(m) == 0 {
		return nil
	}
	return func(a string) (string, bool) { id, ok := m[a]; return id, ok }
}

// ImportDashboards converts a visualisation export to Nebula dashboards. Without Save it only reports (the preview of
// the wizard). With Save every datasource placeholder must be bound to a datasource of the tenant; the dashboards are
// written to the caller's storage of the Dashboards extension and open there.
func (s *Service) ImportDashboards(ctx context.Context, rq ImportRequest) (*ImportResponse, error) {
	p, err := s.admin(ctx)
	if err != nil {
		return nil, err
	}
	if len(rq.Content) == 0 || len(rq.Content) > maxBodyBytes {
		return nil, apierr.Validation("content is required and limited to 8 MB", "")
	}
	im, ok := s.o.Registry.Importer(rq.Importer, nil)
	if !ok {
		return nil, apierr.New(http.StatusUnprocessableEntity, "no_importer", fmt.Sprintf("no dashboard importer %q is installed", rq.Importer), "See the types operation for the available importers.")
	}
	var job *Job
	if rq.JobID != "" {
		if job, err = s.get(ctx, p.TenantID, rq.JobID); err != nil {
			return nil, err
		}
		if !job.Spec.Scope.Dashboards {
			return nil, apierr.Validation("this migration does not include dashboards", "")
		}
	}
	res, err := im.Import(ctx, migrate.ImportRequest{Content: []byte(rq.Content), Viz: s.vizResolver(ctx), Translate: func(ctx context.Context, tr migrate.TranslateRequest) (migrate.TranslateResult, error) {
		t, ok := s.o.Registry.Translator(tr.From, tr.To, nil)
		if !ok {
			return migrate.TranslateResult{}, fmt.Errorf("no translator from %s to %s", tr.From, tr.To)
		}
		return t.Translate(ctx, tr)
	}})
	if err != nil {
		return nil, apierr.New(http.StatusUnprocessableEntity, "import_failed", err.Error(), "Check that the file is an export of the chosen format.")
	}
	out := &ImportResponse{Dashboards: []ImportedDashboard{}, Report: res.Report, Status: res.Report.Status()}
	var docs []map[string]any
	unbound := map[string]bool{}
	for _, raw := range res.Dashboards {
		// importers emit the export envelope {kind, schemaVersion, dashboard}; a bare dashboard is accepted too
		var env struct {
			Dashboard json.RawMessage `json:"dashboard"`
		}
		if json.Unmarshal(raw, &env) == nil && len(env.Dashboard) > 0 {
			raw = env.Dashboard
		}
		var d dashboards.Dashboard
		if err := json.Unmarshal(raw, &d); err != nil {
			return nil, apierr.New(http.StatusUnprocessableEntity, "import_failed", "the importer produced an invalid dashboard", "")
		}
		var doc map[string]any
		_ = json.Unmarshal(raw, &doc)
		docs = append(docs, doc)
		it := ImportedDashboard{ID: d.ID, Name: d.Name, Panels: len(d.Panels), Placeholders: d.Datasources}
		if d.Migration != nil {
			it.Skipped = d.Migration.Skipped
		}
		for _, pn := range d.Panels {
			if name, ok := strings.CutPrefix(pn.DatasourceID, placeholderPrefix); ok && rq.Bindings[name] == "" {
				unbound[name] = true
			}
		}
		out.Dashboards = append(out.Dashboards, it)
	}
	for n := range unbound {
		out.Unbound = append(out.Unbound, n)
	}
	sortStrings(out.Unbound)
	if rq.Save {
		if len(out.Unbound) > 0 {
			return nil, apierr.New(http.StatusUnprocessableEntity, "bind_required", "bind every data source placeholder before saving: "+strings.Join(out.Unbound, ", "),
				"Choose which data source of this workspace replaces each name in the export.")
		}
		if err := s.saveDashboards(ctx, p, docs, rq.Bindings, out); err != nil {
			return nil, err
		}
	}
	s.audit(ctx, "migrate.dashboard.import", rq.JobID, out.Status, map[string]any{"importer": rq.Importer, "dashboards": len(out.Dashboards), "saved": rq.Save, "bytes": len(rq.Content)})
	if job != nil {
		for _, d := range out.Dashboards {
			job.Artifacts.Dashboards = append(job.Artifacts.Dashboards, DashboardArtifact{Importer: rq.Importer, Title: d.Name, Saved: d.Saved, ID: d.SavedID, Panels: d.Panels, Skipped: len(d.Skipped), Status: out.Status, Report: out.Report})
		}
		if len(job.Artifacts.Dashboards) > 200 {
			job.Artifacts.Dashboards = job.Artifacts.Dashboards[len(job.Artifacts.Dashboards)-200:]
		}
		s.saveArtifacts(p.TenantID, job)
	}
	return out, nil
}

func sortStrings(a []string) {
	for i := 1; i < len(a); i++ {
		for j := i; j > 0 && a[j] < a[j-1]; j-- {
			a[j], a[j-1] = a[j-1], a[j]
		}
	}
}

func (s *Service) saveDashboards(ctx context.Context, p tenant.Principal, docs []map[string]any, bind map[string]string, out *ImportResponse) error {
	if s.o.KV == nil || s.o.KV() == nil {
		return apierr.New(http.StatusServiceUnavailable, "storage_unavailable", "extension storage is not available", "")
	}
	kv := s.o.KV()
	if s.o.DashboardsOwner == nil {
		return apierr.New(http.StatusServiceUnavailable, "dashboards_unavailable", "the dashboards extension is not available", "")
	}
	owner, err := s.o.DashboardsOwner(ctx)
	if err != nil || owner == "" {
		return apierr.New(http.StatusServiceUnavailable, "dashboards_unavailable", "the dashboards extension is not installed or enabled", "")
	}
	for name, id := range bind {
		if s.o.Datasources == nil {
			return apierr.New(http.StatusServiceUnavailable, "datasources_unavailable", "data sources are not available", "")
		}
		if _, err := s.o.Datasources.Resolve(ctx, id); err != nil {
			return apierr.Validation(fmt.Sprintf("binding %q: data source %q is not available to you", name, id), "")
		}
	}
	for i, doc := range docs {
		panels, _ := doc["panels"].([]any)
		for _, pn := range panels {
			m, _ := pn.(map[string]any)
			// v2 panels carry their data source in queries[]; a v1 shaped document (a third party importer) in datasourceId
			qs, _ := m["queries"].([]any)
			for _, qn := range qs {
				q, _ := qn.(map[string]any)
				if ds, _ := q["datasourceId"].(string); strings.HasPrefix(ds, placeholderPrefix) {
					q["datasourceId"] = bind[strings.TrimPrefix(ds, placeholderPrefix)]
				}
			}
			if ds, _ := m["datasourceId"].(string); strings.HasPrefix(ds, placeholderPrefix) {
				m["datasourceId"] = bind[strings.TrimPrefix(ds, placeholderPrefix)]
			}
		}
		delete(doc, "datasources") // the placeholders are resolved now
		base, _ := doc["id"].(string)
		if base == "" {
			base = "imported"
		}
		base = strings.Trim(keySafe.ReplaceAllString(base, "-"), "-")
		id := base
		for n := 2; ; n++ { // never overwrite a dashboard the person already has
			it, err := kv.Get(ctx, p, owner, "user", DashboardPrefix+id)
			if err != nil {
				return err
			}
			if it == nil {
				break
			}
			if n > 50 {
				return apierr.Conflict("dashboard_exists", "too many dashboards with this id already exist", "")
			}
			id = fmt.Sprintf("%s-%d", base, n)
		}
		doc["id"] = id
		doc["updatedAt"] = s.now()
		b, _ := json.Marshal(doc)
		if _, err := kv.Put(ctx, p, owner, "user", DashboardPrefix+id, b); err != nil {
			return apierr.New(http.StatusUnprocessableEntity, "save_failed", err.Error(), "")
		}
		out.Dashboards[i].Saved, out.Dashboards[i].SavedID, out.Dashboards[i].Open = true, id, "/dashboards/"+id
	}
	return nil
}
