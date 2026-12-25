package overview

import "testing"

func TestGrantSourceLabels(t *testing.T) {
	cases := map[string]string{
		"subscription": "订阅发放",
		"purchase":     "加油包",
		"gift":         "赠送",
		"register":     "注册赠送",
		"refund":       "退款冲正",
		"overdraft":    "透支承接",
		"other":        "other",
		"":             "积分批次",
	}
	for source, want := range cases {
		if got := grantSource(source); got != want {
			t.Fatalf("grantSource(%q) = %q, want %q", source, got, want)
		}
	}
}
