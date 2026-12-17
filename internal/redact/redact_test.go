package redact

import "testing"

func TestString(t *testing.T) {
	for _, c := range []struct{ in, want string }{
		{"connecting to postgres://app:hunter2pw@db/app", "connecting to postgres://***@db/app"},
		{"HTTPError: 401 for url https://api.example.com/v1?api_key=sk_live_SECRET123", "HTTPError: 401 for url https://api.example.com/v1?api_key=***"},
		{"Authorization: Bearer abcdefghijklmnop", "Authorization: ***"},
		{"curl -H 'Authorization: Bearer abcdefghijkl' x", "curl -H 'Authorization: ***' x"},
		{"sent Bearer abcdefghijklmnop", "sent Bearer ***"},
		{"token bcn_0123456789abcdef refused", "token bcn_*** refused"},
		{"DB_PASSWORD=s3cr3t ./run", "DB_PASSWORD=*** ./run"},
		{`{"password": "s3cr3t", "user": "app"}`, `{"password": "***", "user": "app"}`},
		{"secret: hunter2", "secret: ***"},
		{"key sk-ant-api03-abcdefghijkl used", "key *** used"},
		{"push with ghp_abcdefghijklmnopqrstuvwxyz0123", "push with ***"},
		{"aws AKIAABCDEFGHIJKLMNOP denied", "aws *** denied"},
		{"https://example.com/a?x=1&access_key=abc123&y=2", "https://example.com/a?x=1&access_key=***&y=2"},
		// What must stay readable: the error itself.
		{"database is locked", "database is locked"},
		{"exit status 1: no such file or directory: /var/lib/app/db.sqlite", "exit status 1: no such file or directory: /var/lib/app/db.sqlite"},
		{"https://example.com/path failed: 503", "https://example.com/path failed: 503"},
		{"user@example.com bounced", "user@example.com bounced"},
		{"token refused", "token refused"},
		{"token validation failed", "token validation failed"},
		{"Basic authentication required", "Basic authentication required"},
		{"Error: token: invalid", "Error: token: invalid"},
		{"password: incorrect for user app", "password: incorrect for user app"},
		{"Authorization: Basic YWxhZGRpbjpvcGVuc2VzYW1l", "Authorization: ***"},
	} {
		if got := String(c.in); got != c.want {
			t.Errorf("String(%q)\n got %q\nwant %q", c.in, got, c.want)
		}
	}
}
