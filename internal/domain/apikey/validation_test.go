package apikey

import (
	"strings"
	"testing"
	"time"
)

func TestValidateCreditLimitUsesBoundedDecimalStrings(t *testing.T) {
	valid := []string{"", "1", "0.0001", "0.0001000000", "1.2300000000", "999999999999.9999000000", "00012.3400"}
	for _, value := range valid {
		if got := ValidateCreditLimit(value); got != "" {
			t.Errorf("ValidateCreditLimit(%q) = %q, want valid", value, got)
		}
	}
	invalid := []string{
		"0", "0.0000000000", "-1", "+1", "1e3", "1.", ".1", "1_0", "1.2.3",
		"1000000000000", "0.0000000001", "0.00000000001", "1.23456", "0.0000100000", "NaN", "Inf", "1 2",
	}
	for _, value := range invalid {
		if got := ValidateCreditLimit(value); got == "" {
			t.Errorf("ValidateCreditLimit(%q) accepted invalid value", value)
		}
	}
}

func TestValidateDraftDatesAndTextLimits(t *testing.T) {
	loc := time.FixedZone("CST", 8*3600)
	now := time.Date(2026, 11, 29, 12, 0, 0, 0, loc)
	d := Draft{
		Name:      "生产",
		HasExpiry: true,
		ExpireAt:  time.Date(2026, 11, 28, 0, 0, 0, 0, loc),
		GroupIDs:  []string{"g1"}, GroupsReady: true,
	}
	if got := ValidateDraft(d, true, now).ExpireAt; got == "" {
		t.Fatal("create with an already-ended local day must be rejected")
	}
	d.ExpireAt = d.ExpireAt.AddDate(0, 0, 1)
	if got := ValidateDraft(d, true, now); !got.OK() {
		t.Fatalf("future create rejected: %+v", got)
	}
	d.Name = strings.Repeat("🙂", 51)
	if got := ValidateDraft(d, true, now).Name; got == "" {
		t.Fatal("UTF-16 name length boundary was not enforced")
	}
	d.Name = "生产"
	d.Description = strings.Repeat("a", MaxDescriptionLength+1)
	if got := ValidateDraft(d, true, now).Description; got == "" {
		t.Fatal("description length boundary was not enforced")
	}
}

func TestCreateInputDefaultsAndLocalDateConversion(t *testing.T) {
	loc := time.FixedZone("CST", 8*3600)
	d := Draft{Name: " key ", Description: " desc ", GroupIDs: []string{"g2", "g1"}}
	in := CreateInputOf(d)
	if in.Name != "key" || in.Description != "desc" || in.CreditLimit != nil || in.ExpireAt != nil {
		t.Fatalf("unexpected defaults: %+v", in)
	}
	if len(in.PlatformGroupIDs) != 2 || in.PlatformGroupIDs[0] != "g1" || in.PlatformGroupIDs[1] != "g2" {
		t.Fatalf("groups not normalized: %v", in.PlatformGroupIDs)
	}
	d.HasExpiry = true
	d.ExpireAt = time.Date(2026, 12, 9, 0, 0, 0, 0, loc)
	d.CreditLimit = "0.0001000000"
	in = CreateInputOf(d)
	if in.ExpireAt == nil || *in.ExpireAt != "2026-12-09T15:59:59.999Z" {
		t.Fatalf("expiry conversion = %v", in.ExpireAt)
	}
	if in.CreditLimit == nil || *in.CreditLimit != "0.0001000000" {
		t.Fatalf("credit precision changed: %v", in.CreditLimit)
	}
}

func TestUpdateInputPointerTriState(t *testing.T) {
	loc := time.FixedZone("CST", 8*3600)
	limit := "10.25"
	expires := time.Date(2026, 12, 9, 15, 59, 59, 999000000, time.UTC)
	key := Key{
		KeyID: "k1", Name: "old", Description: "desc", CreditLimit: &limit,
		ExpireAt: expires, PlatformGroupIDs: []string{"g1", "legacy"},
	}
	d := DraftFromKey(key, loc)
	d.GroupsReady = true
	if got := UpdateInputOf(d); got.Name != nil || got.Description != nil || got.CreditLimit != nil || got.ExpireAt != nil || got.PlatformGroupIDs != nil {
		t.Fatalf("unchanged draft must be all nil: %+v", got)
	}
	d.Description = ""
	d.CreditLimit = ""
	d.HasExpiry = false
	got := UpdateInputOf(d)
	if got.Description == nil || *got.Description != "" || got.CreditLimit == nil || *got.CreditLimit != "" || got.ExpireAt == nil || *got.ExpireAt != "" {
		t.Fatalf("explicit clears must be non-nil empty strings: %+v", got)
	}
	if got.PlatformGroupIDs != nil {
		t.Fatal("untouched groups, including legacy IDs, must stay nil")
	}
	d.GroupsTouched = true
	d.GroupIDs = []string{}
	got = UpdateInputOf(d)
	if got.PlatformGroupIDs == nil || *got.PlatformGroupIDs == nil || len(*got.PlatformGroupIDs) != 0 {
		t.Fatalf("clear-all groups must be a non-nil empty array: %+v", got.PlatformGroupIDs)
	}
	if !NeedsClearGroupConfirmation(d) {
		t.Fatal("clear-all must require explicit confirmation")
	}
}

func TestUpdateInputKeepsUnknownGroupsWhenCatalogUnready(t *testing.T) {
	d := Draft{OriginalGroupIDs: []string{"legacy"}, GroupIDs: []string{"legacy"}, GroupsReady: false, GroupsTouched: true}
	if got := UpdateInputOf(d); got.PlatformGroupIDs != nil {
		t.Fatalf("catalog-unready update must not send groups: %+v", got)
	}
}

func TestSelectActiveAndValidAuthorization(t *testing.T) {
	now := time.Date(2026, 12, 23, 12, 0, 0, 0, time.UTC)
	active := Key{KeyID: "k1", Status: StatusActive, ExpireAt: now.Add(time.Hour), PlatformGroupIDs: []string{"g1"}}
	expired := Key{KeyID: "k2", Status: StatusActive, ExpireAt: now.Add(-time.Hour), PlatformGroupIDs: []string{"g1"}}
	revoked := Key{KeyID: "k3", Status: StatusRevoked, PlatformGroupIDs: []string{"g1"}}
	keys := []Key{active, expired, revoked}

	if got, ok := SelectActive(keys, "k1", now); !ok || got.KeyID != "k1" {
		t.Fatalf("active key not selected: %+v ok=%v", got, ok)
	}
	for _, id := range []string{"", "missing", "k2", "k3"} {
		if _, ok := SelectActive(keys, id, now); ok {
			t.Fatalf("ineligible key %q selected", id)
		}
	}
	if _, ok := SelectActive([]Key{active, active}, "k1", now); ok {
		t.Fatal("duplicate active KeyID must not be selectable")
	}

	for _, tc := range []struct {
		groups []string
		want   bool
	}{
		{[]string{"g1", "g2"}, true},
		{nil, false},
		{[]string{}, false},
		{[]string{""}, false},
		{[]string{"g1", ""}, false},
		{[]string{"g1", "g1"}, false},
	} {
		if got := ValidAuthorization(Key{PlatformGroupIDs: tc.groups}); got != tc.want {
			t.Fatalf("ValidAuthorization(%v) = %v, want %v", tc.groups, got, tc.want)
		}
	}
}
