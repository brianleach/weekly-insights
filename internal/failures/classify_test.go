package failures

import (
	"strings"
	"testing"
)

func TestClassifyToolUseErrorWithoutHarnessMarkerFallsThrough(t *testing.T) {
	class, detail := Classify("Read", "", "<tool_use_error>File does not exist.</tool_use_error>")
	if class != ClassOther {
		t.Errorf("class = %q, want %q", class, ClassOther)
	}
	if detail != "" {
		t.Errorf("detail = %q, want empty", detail)
	}

	class, detail = Classify("Bash", "git status", "<tool_use_error>exit code 1</tool_use_error>")
	if class != ClassShellError {
		t.Errorf("class = %q, want %q", class, ClassShellError)
	}
	if detail != "git" {
		t.Errorf("detail = %q, want %q", detail, "git")
	}
}

func TestClassifyClassifierDenialWithoutReason(t *testing.T) {
	class, detail := Classify("Bash", "curl example.com", "Permission denied by the auto mode classifier [policy]")
	if class != ClassClassifierDenied {
		t.Errorf("class = %q, want %q", class, ClassClassifierDenied)
	}
	if detail != "" {
		t.Errorf("detail = %q, want empty", detail)
	}
}

func TestClassifyClassifierDeniedWithUnterminatedReason(t *testing.T) {
	class, detail := Classify("Bash", "env", "Denied by auto mode classifier. Reason: [Credential Leakage")
	if class != ClassClassifierDenied {
		t.Errorf("class = %q, want %q", class, ClassClassifierDenied)
	}
	if detail != "" {
		t.Errorf("detail = %q, want empty", detail)
	}
}

func TestLeadingCommandOnlyEnvAssignmentsIsEmpty(t *testing.T) {
	if got := LeadingCommand("FOO=1 BAR=2; git status"); got != "" {
		t.Errorf("LeadingCommand = %q, want empty", got)
	}
}

func TestRedactKeepsDigitsAndLength(t *testing.T) {
	in := "Failed 3 times on /home/u/app/main.go:12 at https://example.com/a?b=1 commit deadbeef1\n\tagain"
	want := "Failed 3 times on <path>:12 at <url> commit <hash> again"
	if got := Redact(in); got != want {
		t.Errorf("Redact = %q, want %q", got, want)
	}
	long := strings.Repeat("word ", 50)
	if got := Redact(long); got != strings.TrimSpace(long) {
		t.Errorf("Redact truncated: %d", len(got))
	}
}
