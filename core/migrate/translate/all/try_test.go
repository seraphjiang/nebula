package all

import (
	"context"
	"fmt"
	"os"
	"testing"

	"nebula.dev/nebula/core/migrate/translate"
)

func TestTry(t *testing.T) {
	q := os.Getenv("Q")
	if q == "" {
		t.Skip()
	}
	r, err := translate.Default.Translate(context.Background(), translate.TranslateRequest{FromLanguage: os.Getenv("FROM"), ToLanguage: os.Getenv("TO"), Text: q,
		Hints: translate.Hints{Index: "otel-logs-demo", Table: "otel.otel_logs", DefaultOTel: os.Getenv("OTEL") != "", FieldMap: map[string]string{"service": "ServiceName", "level": "SeverityText"}, TableMap: map[string]string{"logs": "otel.otel_logs"}}})
	fmt.Println("ERR", err)
	fmt.Println(r.Text)
	for _, w := range r.Warnings {
		fmt.Println(" W", w.Pos.Line, w.Pos.Column, w.Message)
	}
	for _, u := range r.Unsupported {
		fmt.Println(" U", u.Pos.Line, u.Pos.Column, u.Name, u.Reason)
	}
	fmt.Println(r.Partial, r.Confidence)
}
