package redact

import "testing"

var (
	benchCleanShort = `{"method":"POST","path":"/api/v1/workspaces/ws_alpha/runs","status":200,"run_id":"run_01JABC123456","duration_ms":42}`
	benchCleanLong  = `{"run_id":"run_01JXYZ","seq":142,"type":"run.output.delta","delta":"Compiled 18 packages in 1.4s. Running unit tests for factory orchestrator, work item scheduler, memory bindings, and approval broker... All 124 tests passed without warnings. Deploying preview artifact bundle to workspace sandbox."}`
	benchWithPII    = `Connecting to postgres://admin:s3cr3tpass@db.internal:5432/aegis for user ops@acme.example with token sk-ant-api03-abcdef1234567890 and key AKIAIOSFODNN7EXAMPLE from 192.168.1.42`
)

func TestRedactFastPathMatchesUnguarded(t *testing.T) {
	samples := []string{
		"", benchCleanShort, benchCleanLong, benchWithPII,
		"-----BEGIN RSA PRIVATE KEY-----\nMIIEowIBAAKCAQEA\n-----END RSA PRIVATE KEY-----",
		"postgres://user:pass@localhost:5432/db", "POSTGRESQL://u:p@host/db",
		"https://alice:secret123@api.example.com/v1", "X-Api-Key: secretvalue12345",
		"Authorization: Bearer abcdefghijklmnopqrstuvwxyz123456", "Set-Cookie: session_id=abc123456",
		"OPENAI_API_KEY=sk-test-1234567890", "MY_TOKEN = 'abcd1234'", "DB_PASSWD=supersecret",
		"CCCD 012345678901", "phone +84 912 345 678 and 0912345678",
		"CMND số: 123456789", "Căn cước công dân: 001099012345", "STK: 12345678",
		"Lương tháng 25 triệu", "THỰC LĨNH: 15,000,000 vnđ",
		"user@example.com", "UPPER@EXAMPLE.COM", "192.168.0.1", "2001:db8::1", "loopback ::1 ok",
		"123-45-6789", "4111-1111-1111-1111", "AKIAIOSFODNN7EXAMPLE",
		"sk-ant-api03-123456789012345", "sk-proj-1234567890123456",
		"github_pat_123456789012345678901234", "ghs_123456789012345678901234", "gho_123456789012345678901234",
		"xoxb-123456789012345678", "xapp-123456789012345678", "lin_api_1234567890123456789012",
		"AIzaSyA1234567890123456789012345", "SK-ABCDEFGHIJKLMNOP1234", "RK_ABCDEFGHIJKLMNOP1234",
		"GHP-ABCDEFGHIJKLMNOP1234", "XAI_ABCDEFGHIJKLMNOP1234",
		"eyJhbGciOiJIUzI1NiJ9.eyJzdWIiOiIxMjM0NTY3ODkwIn0.dozjgNryP4J3jVmNHl0w5N_XgL0n3I9PlFUP0THsR8U",
		"bearer 0123456789abcdefghij0123", `{"key":"value","nested":{"a":"b","c":"d"}}`,
	}
	for _, s := range samples {
		wantOut, wantN, wantB := s, 0, false
		for _, re := range patterns {
			if re.MatchString(s) {
				wantB = true
			}
			wantOut = re.ReplaceAllStringFunc(wantOut, func(string) string { wantN++; return "***" })
		}
		if gotOut, gotN := Redact(s); gotOut != wantOut || gotN != wantN {
			t.Errorf("Redact(%q) = (%q, %d), want (%q, %d)", s, gotOut, gotN, wantOut, wantN)
		}
		if gotB := Blocked(s); gotB != wantB {
			t.Errorf("Blocked(%q) = %v, want %v", s, gotB, wantB)
		}
	}
}

func BenchmarkRedact_CleanShort(b *testing.B) {
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		_, _ = Redact(benchCleanShort)
	}
}
func BenchmarkRedact_CleanLong(b *testing.B) {
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		_, _ = Redact(benchCleanLong)
	}
}
func BenchmarkRedact_WithPII(b *testing.B) {
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		_, _ = Redact(benchWithPII)
	}
}
func BenchmarkBlocked_CleanLong(b *testing.B) {
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		_ = Blocked(benchCleanLong)
	}
}
