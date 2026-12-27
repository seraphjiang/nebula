package secscan

import (
	"regexp"
	"strings"
)

var secretRules = []struct {
	Rule
	re *regexp.Regexp
}{
	{Rule{"SEC-PRIVATE-KEY", Critical, "secrets", "private key block in a file", "Remove it, rotate the key, and read it from a file outside the repository or package.", false}, regexp.MustCompile(`-----BEGIN (?:RSA |EC |DSA |OPENSSH |PGP |ENCRYPTED )?PRIVATE KEY(?: BLOCK)?-----`)},
	{Rule{"SEC-CLOUD-KEY", High, "secrets", "cloud or service credential in a file (AWS access key id, GitHub, Slack, Stripe, Google API key)", "Remove it and rotate the credential; it is compromised once committed or packaged.", false}, regexp.MustCompile(`\bAKIA[0-9A-Z]{16}\b|\bgh[pousr]_[A-Za-z0-9]{36,}\b|\bxox[abprs]-[A-Za-z0-9-]{10,}\b|\bsk_live_[A-Za-z0-9]{16,}\b|\bAIza[0-9A-Za-z_-]{35}\b`)},
	{Rule{"SEC-ASSIGNED", Medium, "secrets", "a literal that looks like a secret is assigned to a secret-named key", "Read secrets from the vault or the environment, never from source.", false}, regexp.MustCompile(`(?i)["']?(?:api[_-]?key|secret|passw(?:or)?d|token|private[_-]?key|client[_-]?secret)["']?\s*[:=]\s*["'][A-Za-z0-9/+=_.~-]{20,}["']`)},
	{Rule{"SEC-BASIC-URL", High, "secrets", "URL with embedded credentials", "Pass credentials through the vault.", false}, regexp.MustCompile(`\b[a-z][a-z0-9+.-]{1,10}://[^\s/:@"']{1,40}:[^\s/@"']{3,}@[A-Za-z0-9.-]+`)},
}

var placeholder = regexp.MustCompile(`(?i)example|placeholder|changeme|change-me|xxxx|your[_-]|<[^>]+>|dummy|redacted|\$\{|\{\{|process\.env|os\.Getenv|test|sample|fake|0{6,}|1234567`)

// scanSecrets looks for credentials in a text file. Matches are masked in the finding.
func scanSecrets(path, src string) []Finding {
	var out []Finding
	for _, r := range secretRules {
		for _, m := range r.re.FindAllStringIndex(src, 20) {
			text := src[m[0]:m[1]]
			if r.ID != "SEC-PRIVATE-KEY" && placeholder.MatchString(text) {
				continue
			}
			line, col := lineCol(src, m[0])
			mask := text
			if len(mask) > 8 && r.ID != "SEC-PRIVATE-KEY" {
				mask = mask[:4] + "…(masked)"
			}
			mask = strings.Join(strings.Fields(mask), " ")
			out = append(out, Finding{Rule: r.ID, Severity: r.Severity, Category: r.Category, File: path, Line: line, Column: col, Message: r.Message, Fix: r.Fix, Snippet: mask, Fingerprint: fingerprint(r.ID, path, text)})
		}
	}
	return out
}
