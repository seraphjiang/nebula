package agent

import (
	"bufio"
	"io"
	"strings"
)

// sseReader parses a text/event-stream body into (event, data) pairs.
type sseReader struct{ sc *bufio.Scanner }

func newSSEReader(r io.Reader) *sseReader {
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 0, 64*1024), 4<<20)
	return &sseReader{sc: sc}
}

// next returns the next event; ok is false at end of stream.
func (r *sseReader) next() (event, data string, ok bool) {
	var d []string
	have := false
	for r.sc.Scan() {
		line := r.sc.Text()
		if line == "" {
			if have {
				return event, strings.Join(d, "\n"), true
			}
			continue
		}
		if strings.HasPrefix(line, ":") {
			continue
		}
		name, val, _ := strings.Cut(line, ":")
		val = strings.TrimPrefix(val, " ")
		switch name {
		case "event":
			event, have = val, true
		case "data":
			d = append(d, val)
			have = true
		}
	}
	if have {
		return event, strings.Join(d, "\n"), true
	}
	return "", "", false
}

func (r *sseReader) err() error { return r.sc.Err() }
