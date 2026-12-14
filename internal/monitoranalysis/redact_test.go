package monitoranalysis

import (
	"strings"
	"testing"
)

func TestRedactCmdline(t *testing.T) {
	args := []string{"app", "--token=secret123", "--password=mypass", "normal-arg"}
	redacted, changed := RedactCmdline(args, MAX_CMDLINE_LEN)
	if !changed {
		t.Error("Expected cmdline to be redacted")
	}
	if redacted == "" {
		t.Error("Expected non-empty redacted cmdline")
	}
}

func TestRedactCmdlinePreservesArgv0AndRedactsSecrets(t *testing.T) {
	args := []string{"curl", "https://x.test/?token=abc", "--password=secret"}
	redacted, changed := RedactCmdline(args, MAX_CMDLINE_LEN)
	if !changed {
		t.Fatal("expected redaction")
	}
	if !strings.Contains(redacted, "curl") {
		t.Fatalf("expected argv0 preserved, got %q", redacted)
	}
	if strings.Contains(redacted, "token=abc") || strings.Contains(redacted, "password=secret") {
		t.Fatalf("secret value leaked: %q", redacted)
	}
	if !strings.Contains(redacted, "[REDACTED]") {
		t.Fatalf("expected [REDACTED] marker, got %q", redacted)
	}
	// non-secret URL structure preserved
	if !strings.Contains(redacted, "https://x.test/") {
		t.Fatalf("expected non-secret URL parts preserved, got %q", redacted)
	}
}

func TestRedactCmdlineURLUserinfoAndQueryParams(t *testing.T) {
	args := []string{"wget", "https://alice:s3cr3t@example.com/path?foo=1&api_key=topsecret&ok=yes"}
	redacted, changed := RedactCmdline(args, MAX_CMDLINE_LEN)
	if !changed {
		t.Fatal("expected redaction")
	}
	if !strings.Contains(redacted, "wget") {
		t.Fatalf("expected argv0 preserved, got %q", redacted)
	}
	if strings.Contains(redacted, "s3cr3t") || strings.Contains(redacted, "topsecret") {
		t.Fatalf("secret value leaked: %q", redacted)
	}
	if strings.Contains(redacted, "alice:s3cr3t@") {
		t.Fatalf("userinfo secret leaked: %q", redacted)
	}
	if !strings.Contains(redacted, "example.com/path") {
		t.Fatalf("expected non-secret URL parts preserved, got %q", redacted)
	}
	if !strings.Contains(redacted, "foo=1") {
		t.Fatalf("expected non-secret query param preserved, got %q", redacted)
	}
}

func TestRedactCmdlineEnvAssignmentsAndSpaceSeparatedFlag(t *testing.T) {
	args := []string{"myapp", "--token", "abc123", "DB_PASSWORD=hunter2", "PLAIN=value"}
	redacted, changed := RedactCmdline(args, MAX_CMDLINE_LEN)
	if !changed {
		t.Fatal("expected redaction")
	}
	if strings.Contains(redacted, "abc123") || strings.Contains(redacted, "hunter2") {
		t.Fatalf("secret leaked: %q", redacted)
	}
	if !strings.Contains(redacted, "myapp") || !strings.Contains(redacted, "PLAIN=value") {
		t.Fatalf("non-sensitive args not preserved: %q", redacted)
	}
	if !strings.Contains(redacted, "--token") {
		t.Fatalf("flag name should be preserved: %q", redacted)
	}
}

func TestRedactCmdlineTruncates(t *testing.T) {
	args := []string{"app", "verylongargumentthatshouldbetruncated"}
	redacted, _ := RedactCmdline(args, 10)
	if len(redacted) > 20 { // allow some slack for "..."
		t.Fatalf("expected truncation, got len=%d %q", len(redacted), redacted)
	}
}
func TestRedactCmdlinePrefixMatchedSensitiveFlagConsumesNextArg(t *testing.T) {
	args := []string{"myapp", "--password-file", "secret.txt", "--api-key-file", "key.txt", "--secret-path", "foo", "--verbose"}
	redacted, changed := RedactCmdline(args, MAX_CMDLINE_LEN)
	if !changed {
		t.Fatal("expected redaction")
	}
	if strings.Contains(redacted, "secret.txt") || strings.Contains(redacted, "key.txt") || strings.Contains(redacted, " foo") || strings.HasSuffix(redacted, "foo") {
		t.Fatalf("secret value leaked: %q", redacted)
	}
	if !strings.Contains(redacted, "--password-file [REDACTED]") {
		t.Fatalf("expected preserved flag name with redacted next arg, got %q", redacted)
	}
	if !strings.Contains(redacted, "--api-key-file [REDACTED]") {
		t.Fatalf("expected preserved flag name with redacted next arg, got %q", redacted)
	}
	if !strings.Contains(redacted, "--secret-path [REDACTED]") {
		t.Fatalf("expected preserved flag name with redacted next arg, got %q", redacted)
	}
	if !strings.Contains(redacted, "myapp") || !strings.Contains(redacted, "--verbose") {
		t.Fatalf("non-sensitive args not preserved: %q", redacted)
	}
}
