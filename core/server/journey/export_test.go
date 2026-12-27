package journey

import "strings"

// dumpForTest returns every stored byte of step and log data, so canary tests can search it.
func (s *Service) dumpForTest() (string, error) {
	rows, err := s.db.Query(`SELECT user_id||' '||user_name||' '||name||' '||app||' '||steps||' '||logs FROM journeys`)
	if err != nil {
		return "", err
	}
	defer rows.Close()
	var sb strings.Builder
	for rows.Next() {
		var x string
		rows.Scan(&x)
		sb.WriteString(x)
		sb.WriteString("\n")
	}
	return sb.String(), nil
}
