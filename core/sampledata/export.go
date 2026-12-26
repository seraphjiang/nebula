package sampledata

import (
	"fmt"
	"io"
	"sort"
	"strconv"
	"strings"
)

// WriteOpenMetrics writes the metrics as an OpenMetrics text file that `promtool tsdb create-blocks-from
// openmetrics` can turn into TSDB blocks. It is the offline path for a Prometheus that does not accept remote
// write. Series carry the same labels as a remote write install. Every family is typed unknown, which is what
// backfill needs (no counter reset semantics are inferred at import).
func WriteOpenMetrics(w io.Writer, ms []Metric, prefix string) error {
	series := PromSeriesOf(ms, PromJob, prefix, [2]string{"nebula_sample", "true"})
	sort.SliceStable(series, func(i, j int) bool { return series[i].Labels[0][1] < series[j].Labels[0][1] })
	last := ""
	for _, s := range series {
		name := ""
		var lb []string
		for _, l := range s.Labels {
			if l[0] == "__name__" {
				name = l[1]
				continue
			}
			lb = append(lb, l[0]+`="`+strings.NewReplacer(`\`, `\\`, `"`, `\"`, "\n", `\n`).Replace(l[1])+`"`)
		}
		if name != last {
			if _, err := fmt.Fprintf(w, "# TYPE %s unknown\n", name); err != nil {
				return err
			}
			last = name
		}
		for i, v := range s.Samples {
			if _, err := fmt.Fprintf(w, "%s{%s} %s %s\n", name, strings.Join(lb, ","), strconv.FormatFloat(v, 'g', -1, 64), strconv.FormatFloat(float64(s.TS[i])/1000, 'f', 3, 64)); err != nil {
				return err
			}
		}
	}
	_, err := io.WriteString(w, "# EOF\n")
	return err
}
