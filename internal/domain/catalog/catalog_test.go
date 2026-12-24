package catalog

import (
	"reflect"
	"testing"
)

func model(key string, groups []Group, protocols ...Protocol) Model {
	return Model{ModelKey: key, ModelName: key, Groups: groups, Protocols: protocols}
}

func group(id string) Group {
	return Group{PlatformGroupID: id, GroupName: id}
}

func TestFlattenGroups(t *testing.T) {
	models := []Model{
		model("a", []Group{group("g1"), group("g2")}),
		model("b", []Group{group("g2"), group("g3")}),
		model("c", nil),
	}
	got := FlattenGroups(models)
	want := []string{"g1", "g2", "g3"}
	if len(got) != len(want) {
		t.Fatalf("want %d 组, got %d", len(want), len(got))
	}
	for i, id := range want {
		if got[i].PlatformGroupID != id {
			t.Fatalf("组[%d] = %q, want %q（应保持首次出现顺序）", i, got[i].PlatformGroupID, id)
		}
	}
	if len(FlattenGroups(nil)) != 0 {
		t.Fatal("空目录应返回空切片")
	}
}

func TestFilterChatCompletions(t *testing.T) {
	models := []Model{
		model("chat", nil, Protocol{ProtocolOpenAI, ApiFormatChatCompletions}),
		model("responses-only", nil, Protocol{ProtocolOpenAI, ApiFormatResponses}),
		model("dual", nil, Protocol{ProtocolAnthropic, ApiFormatMessages}, Protocol{ProtocolOpenAI, ApiFormatChatCompletions}),
		model("messages-only", nil, Protocol{ProtocolAnthropic, ApiFormatMessages}),
	}
	got := FilterChatCompletions(models)
	want := []string{"chat", "dual"}
	if len(got) != len(want) {
		t.Fatalf("want %v, got %d 个", want, len(got))
	}
	for i, key := range want {
		if got[i].ModelKey != key {
			t.Fatalf("模型[%d] = %q, want %q", i, got[i].ModelKey, key)
		}
	}
}

func TestUsableByGroups(t *testing.T) {
	models := []Model{
		model("m1", []Group{group("grp-a")}),
		model("m2", []Group{group("grp-b"), group("grp-c")}),
		model("m3", []Group{group("grp-c")}),
		model("ungrouped", nil),
	}
	t.Run("按授权交集过滤并保持顺序", func(t *testing.T) {
		got := UsableByGroups(models, []string{"grp-b"})
		if len(got) != 1 || got[0].ModelKey != "m2" {
			t.Fatalf("got %v", keysOf(got))
		}
		got = UsableByGroups(models, []string{"grp-a", "grp-c"})
		if !reflect.DeepEqual(keysOf(got), []string{"m1", "m2", "m3"}) {
			t.Fatalf("got %v", keysOf(got))
		}
	})
	t.Run("空授权集合不可用任何模型", func(t *testing.T) {
		if got := UsableByGroups(models, nil); len(got) != 0 {
			t.Fatalf("got %v", keysOf(got))
		}
		if got := UsableByGroups(models, []string{}); len(got) != 0 {
			t.Fatalf("got %v", keysOf(got))
		}
	})
	t.Run("未知分组不匹配", func(t *testing.T) {
		if got := UsableByGroups(models, []string{"grp-x"}); len(got) != 0 {
			t.Fatalf("got %v", keysOf(got))
		}
	})
}

func keysOf(models []Model) []string {
	keys := make([]string, 0, len(models))
	for _, m := range models {
		keys = append(keys, m.ModelKey)
	}
	return keys
}

func TestSyncableModelsFiltersUniqueChatByGroupAndDeepCopies(t *testing.T) {
	chatOpenAI := Protocol{ProtocolOpenAI, ApiFormatChatCompletions}
	maxTokens := int64(8192)
	input := []Model{
		model("ok", []Group{{PlatformGroupID: "g1", Tiers: []Tier{{MinContextTokens: 1, MaxContextTokens: &maxTokens}}}}, chatOpenAI),
		model("other-group", []Group{group("g2")}, chatOpenAI),
		model("responses-only", []Group{group("g1")}, Protocol{ProtocolOpenAI, ApiFormatResponses}),
		model("wrong-protocol", []Group{group("g1")}, Protocol{ProtocolAnthropic, ApiFormatChatCompletions}),
		model("", []Group{group("g1")}, chatOpenAI),
		model("dup", []Group{group("g1")}, chatOpenAI),
		model("dup", []Group{group("g1")}, chatOpenAI),
		model("mixed", []Group{group("g1")}, Protocol{ProtocolAnthropic, ApiFormatChatCompletions}, chatOpenAI),
	}
	input[0].ReasoningConfig = map[string]any{"effort": "high"}
	input[0].Groups[0].GroupName = "original"
	input[0].Groups[0].Tiers[0].CreditInput = "original"

	got := SyncableModels(input, []string{"g1"})
	if len(got) != 2 || got[0].ModelKey != "ok" || got[1].ModelKey != "mixed" {
		t.Fatalf("unexpected syncable keys: %v", keysOf(got))
	}
	got[0].Protocols[0].ApiFormat = "mutated"
	got[0].Groups[0].GroupName = "mutated"
	got[0].Groups[0].Tiers[0].CreditInput = "mutated"
	got[0].ReasoningConfig["effort"] = "mutated"

	for _, m := range input {
		if m.ModelKey != "ok" {
			continue
		}
		if m.Protocols[0].ApiFormat != ApiFormatChatCompletions || m.Groups[0].GroupName != "original" ||
			m.Groups[0].Tiers[0].CreditInput != "original" || m.ReasoningConfig["effort"] != "high" {
			t.Fatalf("SyncableModels result aliases input: %+v", m)
		}
	}
	if len(SyncableModels(input, nil)) != 0 {
		t.Fatal("nil groupIDs must yield no models")
	}
}
