// Package redact masks secrets in text that beacon serves but didn't write itself: a
// command's output tail, a unit's journal, an adapter's stderr. Producers are asked not to
// print secrets (README, APPS.md); this is the net for when one does anyway (a traceback
// with a URL, a client logging its request). It keeps the words around a secret, so the
// line still says what went wrong.
package redact

import "regexp"

const mask = "***"

var rules = []struct {
	re   *regexp.Regexp
	repl string
}{
	// beacon's own tokens.
	{regexp.MustCompile(`\bbcn_[A-Za-z0-9_-]+`), "bcn_" + mask},
	// URL userinfo: scheme://user:password@host → scheme://***@host.
	{regexp.MustCompile(`([a-zA-Z][a-zA-Z0-9+.-]*://)[^\s/@'"<>]+@`), "${1}" + mask + "@"},
	// An HTTP credential: Bearer/Basic/Token <value>.
	// The value must look like one (a digit in it, or 16 characters or more), so "token
	// validation failed" and "Basic authentication required" stay readable.
	{regexp.MustCompile(`(?i)\b(bearer|basic|token)(\s+)(?:[A-Za-z._~+/=-]*[0-9][A-Za-z0-9._~+/=-]*|[A-Za-z0-9._~+/=-]{16,})`), "${1}${2}" + mask},
	// Well-known key shapes: Stripe/OpenAI/Anthropic sk-…/sk_live_…, GitHub, Slack, AWS.
	{regexp.MustCompile(`\b(sk|pk|rk)[-_](live_|test_|ant-|proj-)?[A-Za-z0-9_-]{8,}`), mask},
	{regexp.MustCompile(`\b(ghp|gho|ghu|ghs|ghr)_[A-Za-z0-9]{20,}|\bgithub_pat_[A-Za-z0-9_]{20,}`), mask},
	{regexp.MustCompile(`\bxox[abprs]-[A-Za-z0-9-]{10,}`), mask},
	{regexp.MustCompile(`\bAKIA[0-9A-Z]{16}\b`), mask},
	// key=value and key: value where the key names a secret (DB_PASSWORD=…, "api_key": "…",
	// Authorization: …). The value runs to the next space, quote, comma or ampersand.
	// An Authorization header's value is a credential whatever it looks like.
	{regexp.MustCompile(`(?i)(\bauthorization["']?\s*:\s*["']?)(?:(?:bearer|basic|token)\s+)?[^\s"'&,;]+`), "${1}" + mask},
	// After "=" any value; after ":" (a sentence's "token: invalid" is an error, not a secret)
	// only one that looks like a secret: a digit, a symbol, or 16 characters or more.
	{regexp.MustCompile(`(?i)([\w.-]*(?:password|passwd|secret|token|api[_-]?key|apikey|authorization|access[_-]?key|private[_-]?key)[\w.-]*["']?\s*=\s*["']?)(?:(?:bearer|basic)\s+)?[^\s"'&,;]+`), "${1}" + mask},
	{regexp.MustCompile(`(?i)([\w.-]*(?:password|passwd|secret|token|api[_-]?key|apikey|authorization|access[_-]?key|private[_-]?key)[\w.-]*["']?\s*:\s*["']?)(?:(?:bearer|basic)\s+)?(?:[^\s"'&,;]*[^A-Za-z\s"'&,;][^\s"'&,;]*|[A-Za-z]{16,}|\*\*\*)`), "${1}" + mask},
}

// String is s with every secret it recognises masked.
func String(s string) string {
	for _, r := range rules {
		s = r.re.ReplaceAllString(s, r.repl)
	}
	return s
}
