package correlation

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"

	"nebula.dev/nebula/core/server/apierr"
)

// G8.2: the consumer of the records. The pages send the rows they show and get back, per row, the links that apply and the records that matched but
// were refused (a value that looks like a credential, a key or an address is refused, never dropped: the page says so). Expansion stays here, in one
// place, so the browser never needs its own copy of the credential check.
const (
	MaxExpandRows      = 100
	MaxExpandRowFields = 64
)

// ExpandRequest is what a page sends.
type ExpandRequest struct {
	Datasource string              `json:"datasource"`
	From       string              `json:"from,omitempty"`
	To         string              `json:"to,omitempty"`
	Rows       []map[string]string `json:"rows"`
}

// ExpandedLink is one link a record makes for a row.
type ExpandedLink struct {
	Name    string            `json:"name"`
	Title   string            `json:"title"`
	Default bool              `json:"default,omitempty"`
	Field   string            `json:"field"`
	Page    string            `json:"page"`
	Params  map[string]string `json:"params,omitempty"`
	Href    string            `json:"href"`
}

// Refusal is a record that matched a row but could not make a link, with the reason in words.
type Refusal struct {
	Name   string `json:"name"`
	Title  string `json:"title"`
	Field  string `json:"field"`
	Reason string `json:"reason"`
}

// ExpandedRow is the answer for one row, in the order the rows were sent.
type ExpandedRow struct {
	Links   []ExpandedLink `json:"links"`
	Refused []Refusal      `json:"refused,omitempty"`
}

// records returns the workspace's records with the defaults under them: a record of the workspace with a default's name replaces it.
func (s *Service) records(ctx context.Context) ([]Record, error) {
	mine, err := s.List(ctx)
	if err != nil {
		return nil, err
	}
	have := map[string]bool{}
	for _, r := range mine {
		have[r.Name] = true
	}
	all := append([]Record{}, mine...)
	for _, d := range Defaults() {
		if !have[d.Name] {
			all = append(all, d)
		}
	}
	sort.SliceStable(all, func(i, j int) bool { return all[i].Name < all[j].Name })
	return all, nil
}

// Expand answers an ExpandRequest for the caller's workspace.
func (s *Service) Expand(ctx context.Context, body []byte) ([]ExpandedRow, error) {
	if _, err := principal(ctx); err != nil {
		return nil, err
	}
	var req ExpandRequest
	if len(body) > 512<<10 {
		return nil, apierr.Validation("the request is too large", "Send at most 100 rows.", apierr.Detail{Issue: "at most 512 KB"})
	}
	if err := json.Unmarshal(body, &req); err != nil {
		return nil, apierr.Validation("the request is not valid JSON of the right shape", "Send {datasource, from, to, rows: [{field: text}]}.", apierr.Detail{Path: "rows", Issue: "rows must be a list of objects with text values"})
	}
	if len(req.Rows) > MaxExpandRows {
		return nil, apierr.Validation("too many rows", "Send the rows on screen, at most 100.", apierr.Detail{Path: "rows", Issue: fmt.Sprintf("at most %d rows", MaxExpandRows)})
	}
	recs, err := s.records(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]ExpandedRow, len(req.Rows))
	for i, row := range req.Rows {
		out[i].Links = []ExpandedLink{}
		if len(row) > MaxExpandRowFields {
			continue // the page sends at most the fields it shows; a row beyond the limit simply gets no links
		}
		fields := make([]string, 0, len(row))
		for f := range row {
			fields = append(fields, f)
		}
		sort.Strings(fields)
		for _, r := range recs {
			for _, f := range fields {
				if !r.Input.Matches(req.Datasource, f, row[f]) {
					continue
				}
				in := r.Input
				params, err := in.Expand(Values{Datasource: req.Datasource, Field: f, Value: row[f], From: req.From, To: req.To, Row: row})
				if err != nil {
					out[i].Refused = append(out[i].Refused, Refusal{Name: r.Name, Title: r.Title, Field: f, Reason: err.Error()})
					continue
				}
				out[i].Links = append(out[i].Links, ExpandedLink{Name: r.Name, Title: r.Title, Default: isDefault(r.Name) && r.UpdatedAt == "", Field: f, Page: r.Target.Page, Params: params, Href: in.Link(params)})
			}
		}
	}
	return out, nil
}
