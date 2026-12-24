package member

import (
	"strings"
	"testing"
)

func TestValidateChangePassword(t *testing.T) {
	cases := []struct {
		name                           string
		old, next, confirm             string
		wantOld, wantNext, wantConfirm string
	}{
		{name: "合法六位", old: "old666", next: "new666", confirm: "new666"},
		{name: "密码不 trim", old: " old666 ", next: " new666 ", confirm: " new666 "},
		{name: "旧密码过短", old: "old66", next: "new666", confirm: "new666", wantOld: "旧密码至少 6 位"},
		{name: "旧密码超过七十二位", old: strings.Repeat("o", 73), next: "new666", confirm: "new666", wantOld: "旧密码最多 72 位"},
		{name: "新密码过短", old: "old666", next: "new66", confirm: "new66", wantNext: "新密码至少 6 位"},
		{name: "新密码超过七十二位", old: "old666", next: strings.Repeat("n", 73), confirm: strings.Repeat("n", 73), wantNext: "新密码最多 72 位"},
		{name: "七十二 ASCII 字节合法", old: "old666", next: strings.Repeat("n", 72), confirm: strings.Repeat("n", 72)},
		{name: "二十四个汉字恰好七十二字节", old: "old666", next: strings.Repeat("密", 24), confirm: strings.Repeat("密", 24)},
		{name: "二十五个汉字超过 bcrypt 字节上限", old: "old666", next: strings.Repeat("密", 25), confirm: strings.Repeat("密", 25), wantNext: "新密码最多 72 个 UTF-8 字节"},
		{name: "新旧相同", old: "same666", next: "same666", confirm: "same666", wantNext: "新密码不能与旧密码相同"},
		{name: "确认不匹配", old: "old666", next: "new666", confirm: "new667", wantConfirm: "两次输入的新密码不一致"},
		{name: "确认空格有意义", old: "old666", next: "new666", confirm: "new666 ", wantConfirm: "两次输入的新密码不一致"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			errs := ValidateChangePassword(tc.old, tc.next, tc.confirm)
			if errs.OldPassword != tc.wantOld || errs.NewPassword != tc.wantNext || errs.Confirm != tc.wantConfirm {
				t.Fatalf("got %+v, want old=%q new=%q confirm=%q", errs, tc.wantOld, tc.wantNext, tc.wantConfirm)
			}
		})
	}
}
