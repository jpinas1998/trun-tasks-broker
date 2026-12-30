package daemon

import (
	"context"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// 0006, R-12: whoever has read the output of the first run and follows from there sees the second
// one whole, also if it has started in between.
func TestFollowStartedAgain(t *testing.T) {
	p := filepath.Join(t.TempDir(), "1.log")
	first := strings.Repeat("first\n", 20)
	if err := os.WriteFile(p, []byte("second\n1 passed\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	f, err := follow(context.Background(), p, int64(len(first)), func() bool { return false })
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if b, _ := io.ReadAll(f); string(b) != "second\n1 passed\n" {
		t.Errorf("%q", b)
	}
}
