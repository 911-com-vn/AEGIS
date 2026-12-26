package redact

import (
	"strings"
	"testing"
)

func TestRedactArch191(t *testing.T) {
	for in, secret := range map[string]string{
		"dsn postgres://app:p@ss/w0rd@db.internal:5432/x ok": "w0rd",
		"redis://:hunter22@cache:6379/0":                     "hunter22",
		"clone https://bob:tok3nvalue@git.example/x.git":     "tok3nvalue",
		"PGPASSWORD=s3cretpw psql":                           "s3cretpw",
		`export DEEPSEEK_API_KEY="abcd-1234"`:                "abcd-1234",
		"AWS_SECRET_ACCESS_KEY=wJalrXUtnFEMI/K7MDENG":        "wJalr",
		"X-Api-Key: 9f8e7d6c5b":                              "9f8e7d6c5b",
		"Authorization: Basic dXNlcjpwYXNz":                  "dXNlcjpwYXNz",
		"Cookie: sid=abc123; theme=dark":                     "abc123",
		"CCCD 001203004567 của khách":                        "001203004567",
		"CMND số: 123456789":                                 "123456789",
		"gọi 0912 345 678 nhé":                               "345 678",
		"số máy +84912345678":                                "912345678",
		"STK 19034567890123 Techcombank":                     "19034567890123",
		"Lương tháng 9: 25.000.000 đồng":                     "25.000.000",
	} {
		if !Blocked(in) {
			t.Errorf("Blocked(%q) = false", in)
		}
		if out, _ := Redact(in); strings.Contains(out, secret) {
			t.Errorf("Redact(%q) = %q leaks %q", in, out, secret)
		}
	}
}

func TestRedactLeavesOrdinaryTextAlone(t *testing.T) {
	for _, in := range []string{
		"see https://example.com:8443/docs/page",
		"nats://localhost:4222 is the default",
		"set API_KEY=$DEEPSEEK_API_KEY or TOKEN=<your token>",
		"const token = readToken()",
		"authorization: required for every route",
		"order 1234567890 shipped in 0.912345678 seconds",
		"env:AEGIS_F21_CONN_SECRET",
		"commit 0912345678ab fixes it",
		"nhân viên được tăng lương hằng năm",
	} {
		if out, n := Redact(in); n != 0 {
			t.Errorf("Redact(%q) = %q", in, out)
		}
	}
}
