package billing

import (
	"strings"
	"testing"
	"time"
)

// cst 固定东八区，隔离机器时区。
var cst = time.FixedZone("CST", 8*3600)

func TestFormatRequestAtTime(t *testing.T) {
	ts := time.Date(2026, 8, 15, 12, 5, 30, 0, cst)
	if got := FormatRequestAtTime(ts, cst); got != "08-15 12:05" {
		t.Fatalf("got %q", got)
	}
	if got := FormatRequestAtTime(ts, time.UTC); got != "08-15 04:05" {
		t.Fatalf("UTC got %q", got)
	}
}

func TestFormatCredits(t *testing.T) {
	cases := []struct {
		value float64
		want  string
	}{
		{347.5823, "347.5823"},
		{123456.78, "123456.78"},
		{1.2, "1.2"},
		{0, "0"},
		{-0.00001, "0"},
		{1e12, "1000000000000"},
	}
	for _, tc := range cases {
		got := FormatCredits(tc.value)
		if got != tc.want {
			t.Fatalf("FormatCredits(%v) = %q, want %q", tc.value, got, tc.want)
		}
		if strings.ContainsAny(got, "eE") {
			t.Fatalf("FormatCredits(%v) 使用了科学记数法: %q", tc.value, got)
		}
	}
}

func TestFormatCount(t *testing.T) {
	cases := []struct {
		in   int64
		want string
	}{
		{0, "0"},
		{999, "999"},
		{1000, "1,000"},
		{373070, "373,070"},
		{1234567890123, "1,234,567,890,123"},
		{-1, "-1"},
		{-999, "-999"},
		{-373070, "-373,070"},
	}
	for _, tc := range cases {
		if got := FormatCount(tc.in); got != tc.want {
			t.Fatalf("FormatCount(%d) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

func TestServiceTypeLabel(t *testing.T) {
	cases := []struct {
		in   string
		want string
	}{
		{ServiceTypeLLM, "LLM"},
		{ServiceTypeWebSearch, "搜索"},
		{ServiceTypeWebFetch, "网页"},
		{ServiceTypeImageGen, "图片生成"},
		{"custom_type", "custom_type"},
	}
	for _, tc := range cases {
		if got := ServiceTypeLabel(tc.in); got != tc.want {
			t.Fatalf("ServiceTypeLabel(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

func TestSourceLabel(t *testing.T) {
	cases := []struct {
		in   string
		want string
	}{
		{SourceFlowClient, "客户端"},
		{SourceAPIKey, "API"},
		{"other", "other"},
	}
	for _, tc := range cases {
		if got := SourceLabel(tc.in); got != tc.want {
			t.Fatalf("SourceLabel(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}
