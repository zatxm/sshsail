package app

import (
	"context"
	"encoding/xml"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestPolkitUnlock(t *testing.T) {
	policy, err := os.ReadFile(filepath.Join("..", "..", "packaging", polkitUnlockAction+".policy"))
	if err != nil {
		t.Fatal(err)
	}
	var action struct {
		Action struct {
			ID       string `xml:"id,attr"`
			Active   string `xml:"defaults>allow_active"`
			Inactive string `xml:"defaults>allow_inactive"`
			Any      string `xml:"defaults>allow_any"`
		} `xml:"action"`
	}
	if err := xml.Unmarshal(policy, &action); err != nil {
		t.Fatal(err)
	}
	if a := action.Action; a.ID != polkitUnlockAction || a.Active != "auth_self" || a.Inactive != "no" || a.Any != "no" {
		t.Fatalf("unexpected unlock policy: %+v", a)
	}
	program := filepath.Join(t.TempDir(), "pkcheck")
	const script = `#!/bin/sh
test "$1" = --action-id && test "$2" = io.github.zatxm.sshsail.unlock && test "$3" = --process || exit 126
start=$(awk '{ sub(/^.*\) /, ""); print $20 }' "/proc/$PPID/stat")
test "$4" = "$PPID,$start,$(id -u)" || exit 126
if [ "$#" -eq 4 ]; then exit "$PROBE"; fi
test "$#" -eq 5 && test "$5" = --allow-user-interaction || exit 126
exit "$PROMPT"
`
	if err := os.WriteFile(program, []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct{ probe, prompt, want string }{
		{"2", "0", ""}, {"2", "1", "系统验证未通过"}, {"2", "2", "无法打开系统验证窗口，请使用主密码"},
		{"2", "3", "已取消系统验证"}, {"0", "0", "系统策略跳过了身份验证，请使用主密码"}, {"127", "0", "本机无法使用系统验证"},
	} {
		t.Run(tc.probe+"-"+tc.prompt, func(t *testing.T) {
			t.Setenv("PROBE", tc.probe)
			t.Setenv("PROMPT", tc.prompt)
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			err := verifyPolkit(ctx, program)
			if (err == nil) != (tc.want == "") || err != nil && err.Error() != tc.want {
				t.Fatalf("got %v, want %q", err, tc.want)
			}
		})
	}
}
