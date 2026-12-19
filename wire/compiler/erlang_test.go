package compiler

import (
	"fmt"
	"strings"
	"testing"

	"github.com/WillBeebe/fari/wire/limits"
)

func TestErlangAdmission(t *testing.T) {
	const handlers = "fari 1\nspawn caller\nspawn singer\nwhen singer receives <say> as word\nreply <echo> $word\nend\n"
	for _, n := range []int{limits.V0.MailboxDepth, limits.V0.MailboxDepth + 1} {
		var src strings.Builder
		src.WriteString(handlers)
		for i := range n {
			fmt.Fprintf(&src, "t%d = send caller to singer <say><01>\n", i)
		}
		for i := range n {
			fmt.Fprintf(&src, "await t%d\n", i)
		}
		_, err := CompileErlang([]byte(src.String()), "ensemble")
		if n == limits.V0.MailboxDepth && err != nil {
			t.Fatal(err)
		}
		if n > limits.V0.MailboxDepth && (err == nil || !strings.Contains(err.Error(), "outstanding messages")) {
			t.Fatalf("mailbox admission: %v", err)
		}
	}
}
