package service

import (
	"fmt"
	"net/url"
	"reflect"
	"slices"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/relaykit/dto"
)

// ChannelChange is one edited channel field as stored in the audit log.
// A plain value carries From and To, a list carries Added and Removed, and a
// field that can hold a credential or free-form configuration carries only its
// name, so neither the audit log nor the alert email ever repeats a secret.
type ChannelChange struct {
	Field   string   `json:"field"`
	From    any      `json:"from,omitempty"`
	To      any      `json:"to,omitempty"`
	Added   []string `json:"added,omitempty"`
	Removed []string `json:"removed,omitempty"`
}

// channelServerManagedSettings are written by the upstream model check, not by
// the administrator who saves the form.
const channelServerManagedSettings = "upstream_model_update_last_"

// DiffChannel lists what an edit changed, comparing the stored rows before and
// after it. Runtime counters (balance, usage, test results) and the status,
// which has its own endpoint, are not part of an edit.
func DiffChannel(before, after *model.Channel) []ChannelChange {
	changes := make([]ChannelChange, 0)
	value := func(field string, from, to any) {
		if from != to {
			changes = append(changes, ChannelChange{Field: field, From: from, To: to})
		}
	}
	list := func(field string, from, to []string) {
		if slices.Equal(from, to) {
			return
		}
		changes = append(changes, ChannelChange{Field: field, Added: missingFrom(from, to), Removed: missingFrom(to, from)})
	}
	mapping := func(field string, from, to *string) {
		if !sameChannelJSON(stringValue(from), stringValue(to)) {
			changes = append(changes, ChannelChange{Field: field, Added: missingFrom(mappingPairs(from), mappingPairs(to)),
				Removed: missingFrom(mappingPairs(to), mappingPairs(from))})
		}
	}
	nameOnly := func(field, from, to string) {
		if !sameChannelJSON(from, to) {
			changes = append(changes, ChannelChange{Field: field})
		}
	}

	value("name", before.Name, after.Name)
	value("type", before.Type, after.Type)
	if stringValue(before.BaseURL) != stringValue(after.BaseURL) {
		changes = append(changes, ChannelChange{Field: "base_url", From: urlWithoutSecrets(stringValue(before.BaseURL)), To: urlWithoutSecrets(stringValue(after.BaseURL))})
	}
	nameOnly("key", before.Key, after.Key)
	value("multi_key_mode", string(before.ChannelInfo.MultiKeyMode), string(after.ChannelInfo.MultiKeyMode))
	list("models", before.GetModels(), after.GetModels())
	list("group", before.GetGroups(), after.GetGroups())
	value("priority", before.GetPriority(), after.GetPriority())
	value("weight", before.GetWeight(), after.GetWeight())
	value("auto_ban", before.GetAutoBan(), after.GetAutoBan())
	mapping("model_mapping", before.ModelMapping, after.ModelMapping)
	mapping("status_code_mapping", before.StatusCodeMapping, after.StatusCodeMapping)
	nameOnly("param_override", stringValue(before.ParamOverride), stringValue(after.ParamOverride))
	nameOnly("header_override", stringValue(before.HeaderOverride), stringValue(after.HeaderOverride))
	changes = append(changes, diffChannelSettings("setting", stringValue(before.Setting), stringValue(after.Setting))...)
	changes = append(changes, diffChannelSettings("settings", before.OtherSettings, after.OtherSettings)...)
	nameOnly("openai_organization", stringValue(before.OpenAIOrganization), stringValue(after.OpenAIOrganization))
	nameOnly("other", before.Other, after.Other)
	nameOnly("other_info", before.OtherInfo, after.OtherInfo)
	value("test_model", stringValue(before.TestModel), stringValue(after.TestModel))
	value("tag", stringValue(before.Tag), stringValue(after.Tag))
	value("remark", stringValue(before.Remark), stringValue(after.Remark))
	return changes
}

// ChannelChangeFields returns the edited field names in the order of changes.
func ChannelChangeFields(changes []ChannelChange) []string {
	fields := make([]string, 0, len(changes))
	for _, change := range changes {
		fields = append(fields, change.Field)
	}
	return fields
}

// diffChannelSettings names the individual options inside a settings document
// ("setting.proxy"). Only switches carry their value: other options include
// proxy addresses and balance query credentials.
func diffChannelSettings(field, from, to string) []ChannelChange {
	if sameChannelJSON(from, to) {
		return nil
	}
	before, beforeOK := jsonObject(from)
	after, afterOK := jsonObject(to)
	if !beforeOK || !afterOK {
		return []ChannelChange{{Field: field}}
	}
	if field == "settings" {
		dropDefaultChannelSettings(before)
		dropDefaultChannelSettings(after)
	}
	keys := make([]string, 0, len(before)+len(after))
	for key := range before {
		keys = append(keys, key)
	}
	for key := range after {
		if _, ok := before[key]; !ok {
			keys = append(keys, key)
		}
	}
	slices.Sort(keys)
	var changes []ChannelChange
	for _, key := range keys {
		oldValue, newValue := withoutEmptyJSON(before[key]), withoutEmptyJSON(after[key])
		if strings.HasPrefix(key, channelServerManagedSettings) || reflect.DeepEqual(oldValue, newValue) {
			continue
		}
		change := ChannelChange{Field: field + "." + key}
		if oldValue == true || newValue == true {
			change.From, change.To = oldValue == true, newValue == true
		}
		changes = append(changes, change)
	}
	return changes
}

// dropDefaultChannelSettings removes options that spell out the default. The
// channel form writes them on every save, and the channel behaves the same
// without them.
func dropDefaultChannelSettings(settings map[string]any) {
	if settings["claude_thinking_compat_mode"] == nil && settings["claude_adaptive_thinking_compatibility"] == true {
		settings["claude_thinking_compat_mode"] = dto.ClaudeThinkingCompatModeAlways
	}
	delete(settings, "claude_adaptive_thinking_compatibility") // superseded by the mode above
	for key, value := range map[string]any{
		"claude_thinking_compat_mode": dto.ClaudeThinkingCompatModeAuto,
		"aws_key_type":                string(dto.AwsKeyTypeAKSK),
		"aws_api_type":                string(dto.AwsApiTypeInvokeModel),
	} {
		if settings[key] == value {
			delete(settings, key)
		}
	}

	query, ok := settings["balance_query"].(map[string]any)
	if !ok || query["mode"] != dto.ChannelBalanceQueryModeDisabled {
		return
	}
	for key, value := range query {
		if key != "mode" && key != "refresh_minutes" && key != "low_balance_threshold" && withoutEmptyJSON(value) != nil {
			return
		}
	}
	delete(settings, "balance_query")
}

func stringValue(value *string) string {
	if value == nil {
		return ""
	}
	return *value
}

func missingFrom(base, items []string) []string {
	var missing []string
	for _, item := range items {
		if !slices.Contains(base, item) {
			missing = append(missing, item)
		}
	}
	return missing
}

func mappingPairs(document *string) []string {
	object, _ := jsonObject(stringValue(document))
	pairs := make([]string, 0, len(object))
	for from, to := range object {
		pairs = append(pairs, fmt.Sprintf("%s → %v", from, to))
	}
	slices.Sort(pairs)
	return pairs
}

func jsonObject(document string) (map[string]any, bool) {
	object := map[string]any{}
	if strings.TrimSpace(document) == "" {
		return object, true
	}
	if err := common.UnmarshalJsonStr(document, &object); err != nil {
		return nil, false
	}
	if object == nil { // a literal null
		object = map[string]any{}
	}
	return object, true
}

// sameChannelJSON ignores formatting, so saving a form that only re-indents a
// document is not reported as an edit. Explicit zero values still count: an
// override of {"temperature":0} is not the same as no override.
func sameChannelJSON(from, to string) bool {
	if strings.TrimSpace(from) == strings.TrimSpace(to) {
		return true
	}
	before, beforeOK := jsonObject(from)
	after, afterOK := jsonObject(to)
	return beforeOK && afterOK && reflect.DeepEqual(before, after)
}

// withoutEmptyJSON drops false, zero, "" and empty containers: a settings
// option that is absent and one saved with its zero value behave the same.
func withoutEmptyJSON(value any) any {
	switch typed := value.(type) {
	case map[string]any:
		kept := map[string]any{}
		for key, item := range typed {
			if item = withoutEmptyJSON(item); item != nil {
				kept[key] = item
			}
		}
		if len(kept) == 0 {
			return nil
		}
		return kept
	case []any:
		if len(typed) == 0 {
			return nil
		}
	case string:
		if typed == "" {
			return nil
		}
	case bool:
		if !typed {
			return nil
		}
	case float64:
		if typed == 0 {
			return nil
		}
	}
	return value
}

// urlWithoutSecrets keeps the part of an upstream address that says where
// traffic goes. An address can embed credentials or a token query.
func urlWithoutSecrets(address string) string {
	parsed, err := url.Parse(strings.TrimSpace(address))
	if err != nil {
		return ""
	}
	parsed.User, parsed.RawQuery, parsed.Fragment = nil, "", ""
	return parsed.String()
}
