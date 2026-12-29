package scheduler

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"

	"nebula.dev/nebula/core/server/apierr"
)

// ReportTargets is what a report.run job needs from the report store (X35.6a, REPORTING 2 and 3). The content hash of the report, which
// includes the exact source it reads, is part of the job hash (R72-06): whoever may edit the saved query or the dashboard cannot change what
// runs under the identity's rights without the job going back to review.
type ReportTargets interface {
	// ScheduleTarget returns the content hash of the report now. ErrNotFound when it does not exist.
	ScheduleTarget(ctx context.Context, tenantID, reportID string) (hash string, err error)
	// MayRun says whether the person may read the report now (their rights as the directory says today); why is the reason of a refusal.
	MayRun(ctx context.Context, tenantID, userID, reportID string) (ok bool, why string)
}

type reportParams struct {
	ReportID string `json:"reportId"`
}

func parseReportParams(raw json.RawMessage) (reportParams, error) {
	var rp reportParams
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&rp); err != nil || rp.ReportID == "" {
		return rp, validationErr("params", "report.run takes exactly {reportId}")
	}
	return rp, nil
}

// reportHash reads the live content hash of the report a job points at.
func (s *Service) reportHash(ctx context.Context, tenantID string, params json.RawMessage) (string, reportParams, error) {
	rp, err := parseReportParams(params)
	if err != nil {
		return "", rp, err
	}
	if s.o.Reports == nil {
		return "", rp, apierr.New(503, "unavailable", "reports are not available on this server", "Ask an operator.")
	}
	h, err := s.o.Reports.ScheduleTarget(ctx, tenantID, rp.ReportID)
	if err != nil {
		if errors.Is(err, ErrNotFound) {
			return "", rp, apierr.NotFound("no such report", "It may not exist, or you may not have access to it.")
		}
		return "", rp, apierr.Internal()
	}
	return h, rp, nil
}

// reportReaders checks that each person may read the report now; the first refusal is returned as its reason.
func (s *Service) reportReaders(ctx context.Context, tenantID, reportID string, who ...string) (bool, string) {
	if s.o.Reports == nil {
		return false, "reports_unavailable"
	}
	for _, u := range who {
		if ok, why := s.o.Reports.MayRun(ctx, tenantID, u, reportID); !ok {
			return false, why
		}
	}
	return true, ""
}
