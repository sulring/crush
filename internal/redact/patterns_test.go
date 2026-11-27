package redact

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestMaskPatterns(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name, in, want string
	}{
		{"pair", "admin password: hunter2secret is rotated", "admin password: [masked] is rotated"},
		{"quoted json", `{"clientSecret": "s3cr3t-value"}`, `{"clientSecret": "[masked]"}`},
		{"properties", "spring.datasource.password=Pa55word!", "spring.datasource.password=[masked]"},
		{"german", "Kennwort: Sommer2024", "Kennwort: [masked]"},
		{"reference kept", "password: ${DB_PASSWORD}", "password: ${DB_PASSWORD}"},
		{"template kept", `token = {{ vault.token }}`, `token = {{ vault.token }}`},
		{"type kept", "| token | String | the session |", "| token | String | the session |"},
		{"type kept json", `"apiKey": "string"`, `"apiKey": "string"`},
		{"auth header", "Authorization: Bearer abcdef0123456789abcdef", "Authorization: Bearer [masked]"},
		{"basic header", "authorization: Basic dXNlcjpwYXNz", "authorization: Basic [masked]"},
		{"url user", "amqp://guest:guestpass@rabbit:5672/", "amqp://guest:[masked]@rabbit:5672/"},
		{"jwt", "use eyJhbGciOiJIUzI1NiJ9.eyJzdWIiOiIxMjM0NTY3ODkwIn0.SflKxwRJSMeKKF2QT4fwpM", "use [masked]"},
		{"aws key", "key AKIAIOSFODNN7EXAMPLE here", "key [masked] here"},
		{"github token", "ghp_" + strings.Repeat("a", 36), "[masked]"},
		{"prose", "The token is refreshed by the client before it expires.", "The token is refreshed by the client before it expires."},
		{"pem", "a\n-----BEGIN RSA PRIVATE KEY-----\nMIIE\nabc\n-----END RSA PRIVATE KEY-----\nb", "a\n[masked]\nb"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			require.Equal(t, tc.want, MaskPatterns(tc.in))
		})
	}
}
