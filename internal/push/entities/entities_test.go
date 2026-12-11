package entities

import (
	"strings"
	"testing"
)

func TestHashTargetDoesNotAllocate(t *testing.T) {
	tok := strings.Repeat("a", 163)
	if n := testing.AllocsPerRun(1000, func() { _ = HashTarget(tok) }); n != 0 {
		t.Errorf("HashTarget allocates %v times", n)
	}
	if HashTarget(tok) == HashTarget(tok+"b") {
		t.Error("collision")
	}
	long := strings.Repeat("c", 2000)
	if HashTarget(long) == ([16]byte{}) {
		t.Error("long target not hashed")
	}
}

func TestDisplayTarget(t *testing.T) {
	tok := "abcdefgh" + strings.Repeat("x", 100) + "uvwxyz"
	if got := DisplayTarget(TargetToken, tok); got != "abcdefgh…uvwxyz" {
		t.Errorf("got %q", got)
	}
	if DisplayTarget(TargetTopic, tok) != tok || DisplayTarget(TargetToken, "short") != "short" {
		t.Error("only long tokens are shortened")
	}
}

func TestCodes(t *testing.T) {
	for c := ErrorCode(0); c < NumErrorCodes; c++ {
		if c != CodeNone && (c.Name() == "" || c.Text() == "" || c.Blame() == BlameNone) {
			t.Errorf("code %d is missing a name, text or blame", c)
		}
		if c != CodeNone && len(CodesNamed(c.Name())) == 0 {
			t.Errorf("CodesNamed(%q) finds nothing", c.Name())
		}
	}
	if !OutcomeFailed.Retryable() || OutcomeAccepted.Retryable() || !OutcomeRetrying.KeepsTarget() || OutcomeInvalidToken.KeepsTarget() {
		t.Error("outcome predicates wrong")
	}
}
