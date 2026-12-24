package member

import (
	"strings"
	"testing"
)

func TestValidEmail(t *testing.T) {
	cases := []struct {
		email string
		want  bool
	}{
		{"user@example.com", true},
		{"first.last+tag@sub.example.io", true},
		{"USER@EXAMPLE.COM", true}, // 忽略大小写
		{" user@example.com ", true},
		{"", false},
		{"plain", false},
		{"a@b", false},   // 无 TLD
		{"a@b.c", false}, // TLD 过短
		{"a@@example.com", false},
		{"a b@example.com", false},
	}
	for _, tc := range cases {
		if got := ValidEmail(tc.email); got != tc.want {
			t.Fatalf("ValidEmail(%q) = %v, want %v", tc.email, got, tc.want)
		}
	}
}

func TestValidRegisterCode(t *testing.T) {
	cases := []struct {
		code string
		want bool
	}{
		{"123456", true},
		{"000000", true},
		{"", false},
		{"12345", false},
		{"1234567", false},
		{"12a456", false},
		{"12 456", false},
	}
	for _, tc := range cases {
		if got := ValidRegisterCode(tc.code); got != tc.want {
			t.Fatalf("ValidRegisterCode(%q) = %v, want %v", tc.code, got, tc.want)
		}
	}
}

func TestValidateRegister(t *testing.T) {
	valid := RegisterForm{
		Identifier: "neo",
		Email:      "neo@matrix.io",
		Code:       "123456",
		Password:   "password123",
		Confirm:    "password123",
	}
	t.Run("合法表单全空错误", func(t *testing.T) {
		errs := ValidateRegister(valid)
		if !errs.OK() {
			t.Fatalf("want OK, got %+v", errs)
		}
	})
	t.Run("逐字段错误文案", func(t *testing.T) {
		errs := ValidateRegister(RegisterForm{
			Identifier: " ",
			Email:      "bad-email",
			Code:       "abc",
			Password:   "short",
			Confirm:    "mismatch",
		})
		if errs.Identifier == "" || errs.Email != "邮箱格式不正确" || errs.Code == "" ||
			errs.Password == "" || errs.Confirm == "" {
			t.Fatalf("want 全字段错误, got %+v", errs)
		}
	})
	t.Run("标识符 trim 后非空即可, 邮箱验证码按 trim 值校验", func(t *testing.T) {
		errs := ValidateRegister(RegisterForm{
			Identifier: "  neo  ",
			Email:      " neo@matrix.io ",
			Code:       " 123456 ",
			Password:   "password123",
			Confirm:    "password123",
		})
		if !errs.OK() {
			t.Fatalf("want OK, got %+v", errs)
		}
	})
	t.Run("密码按原文长度且确认需原文一致", func(t *testing.T) {
		errs := ValidateRegister(RegisterForm{
			Identifier: "neo",
			Email:      "neo@matrix.io",
			Code:       "123456",
			Password:   "pw with spaces 8",
			Confirm:    "pw with spaces ",
		})
		// 密码长度足够（原文计数），但确认与原文不一致 → 仅 Confirm 报错。
		if errs.Password != "" || errs.Confirm == "" {
			t.Fatalf("want 仅 Confirm 错误, got %+v", errs)
		}
	})
}

func TestValidateRegisterBounds(t *testing.T) {
	// 网关 binding 上界前置校验：用户名 ≤35、密码 ≤72、邮箱 ≤255（rune 计数）。
	base := RegisterForm{
		Identifier: "neo",
		Email:      "neo@matrix.io",
		Code:       "123456",
		Password:   "password123",
		Confirm:    "password123",
	}
	t.Run("用户名超 35 字符报上界错误", func(t *testing.T) {
		f := base
		f.Identifier = strings.Repeat("用", 36)
		errs := ValidateRegister(f)
		if errs.Identifier != "用户名最多 35 个字符" {
			t.Fatalf("got %q", errs.Identifier)
		}
	})
	t.Run("用户名恰 35 字符合法", func(t *testing.T) {
		f := base
		f.Identifier = strings.Repeat("用", 35)
		if errs := ValidateRegister(f); !errs.OK() {
			t.Fatalf("want OK, got %+v", errs)
		}
	})
	t.Run("密码超 72 字符报上界错误", func(t *testing.T) {
		f := base
		f.Password = strings.Repeat("a", 73)
		f.Confirm = f.Password
		errs := ValidateRegister(f)
		if errs.Password != "密码最多 72 位" {
			t.Fatalf("got %q", errs.Password)
		}
	})
	t.Run("邮箱超 255 字符报上界错误（非格式错误）", func(t *testing.T) {
		f := base
		f.Email = strings.Repeat("a", 250) + "@example.io" // 262 字符
		errs := ValidateRegister(f)
		if errs.Email != "邮箱最多 255 个字符" {
			t.Fatalf("got %q", errs.Email)
		}
	})
	t.Run("中文用户名按 rune 计数", func(t *testing.T) {
		f := base
		f.Identifier = strings.Repeat("陈", 10) // 30 字节但 10 rune
		if errs := ValidateRegister(f); !errs.OK() {
			t.Fatalf("want OK, got %+v", errs)
		}
	})
}

func TestValidateLogin(t *testing.T) {
	t.Run("空表单报两字段", func(t *testing.T) {
		errs := ValidateLogin("", "")
		if errs.Identifier == "" || errs.Password == "" {
			t.Fatalf("want 双字段错误, got %+v", errs)
		}
	})
	t.Run("空白用户名与空密码", func(t *testing.T) {
		errs := ValidateLogin("   ", "")
		if errs.Identifier == "" || errs.Password == "" {
			t.Fatalf("want 双字段错误, got %+v", errs)
		}
	})
	t.Run("合法登录无错误", func(t *testing.T) {
		if errs := ValidateLogin(" neo ", "anypwd"); !errs.OK() {
			t.Fatalf("want OK, got %+v", errs)
		}
	})
}
