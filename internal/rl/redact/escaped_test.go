package redact

import (
	"strings"
	"testing"
)

// Secrets in the forms a tool's output holds them besides plain assignments: inside a JSON string with its quotes escaped (a log, a
// stored HTTP exchange), a private key whose line breaks are written \n and whose end was cut off, a header's list of values, an
// environment list, and a password on a command line.
func TestSecretsInEscapedAndCommandLineFormsAreRedacted(t *testing.T) {
	r := New(Config{})
	for _, tc := range []struct{ in, secret string }{
		{`log: {"body":"{\"api_key\":\"Zk3j9QpL2mXv8RtY4wNb\"}"}`, "Zk3j9QpL2mXv8RtY4wNb"},
		{`{\"Authorization\":\"Basic dXNlcjpwYXNzd29yZA==\"}`, "dXNlcjpwYXNzd29yZA=="},
		{`{"Authorization":["Basic dXNlcjpwYXNzd29yZA=="]}`, "dXNlcjpwYXNzd29yZA=="},
		{`"-----BEGIN RSA PRIVATE KEY-----\nMIIEowIBAAKCAQEA1234567890abcdefABCDEF\nMIIEowIBAAKCAQEA1234567890abcdefABCDEF\n...[truncated]`, "MIIEowIBAAKCAQEA1234567890abcdefABCDEF"},
		{`{"env":[{"name":"DB_PASSWORD","value":"Zk3j9QpL2mXv8RtY"}]}`, "Zk3j9QpL2mXv8RtY"},
		{`curl -u admin:S3cr3tPassw0rd99 https://api.example.org`, "S3cr3tPassw0rd99"},
		{`mysql -uroot -pS3cr3tPassw0rd99 db`, "S3cr3tPassw0rd99"},
	} {
		if out := r.String(tc.in); strings.Contains(out, tc.secret) {
			t.Errorf("%s\nkept the secret: %s", tc.in, out)
		}
	}
	for _, keep := range []string{`curl -u "$USER:$PASS" https://x`, `mysql -p db`, `{\"api_key\":\"YOUR_API_KEY_HERE\"}`, `{"name":"DB_HOST","value":"db.internal.example"}`} {
		if out := r.String(keep); out != keep {
			t.Errorf("%s\nchanged to: %s", keep, out)
		}
	}
}
