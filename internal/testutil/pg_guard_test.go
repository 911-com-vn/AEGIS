package testutil

import "testing"

func TestIsSafeTestDSN(t *testing.T) {
	t.Setenv("AEGIS_ALLOW_UNSAFE_TEST_DB", "")

	safe := []string{
		"postgres://postgres:aegis@127.0.0.1:5433/aegis_test?sslmode=disable",
		"postgresql://user:pass@localhost:5432/AEGIS_TEST",
		"host=localhost port=5432 user=postgres dbname=my_test_db sslmode=disable",
	}
	for _, dsn := range safe {
		if ok, reason := IsSafeTestDSN(dsn); !ok {
			t.Errorf("expected safe DSN %q, got rejected: %s", dsn, reason)
		}
	}

	unsafe := []string{
		"postgres://postgres:aegis@127.0.0.1:5432/aegis?sslmode=disable",
		"host=localhost port=5432 user=postgres dbname=aegis sslmode=disable",
		"",
	}
	for _, dsn := range unsafe {
		if ok, _ := IsSafeTestDSN(dsn); ok {
			t.Errorf("expected unsafe DSN %q to be rejected", dsn)
		}
	}

	// Override flag permits ephemeral CI database
	t.Setenv("AEGIS_ALLOW_UNSAFE_TEST_DB", "1")
	if ok, reason := IsSafeTestDSN("postgres://postgres:aegis@localhost:5432/aegis"); !ok {
		t.Errorf("expected override to allow CI DB, got %s", reason)
	}
}
