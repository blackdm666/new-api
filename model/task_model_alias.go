package model

import (
	"net/http"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/pkg/jsplugin"
)

// TaskAliasTarget is one mapping-derived alias after cross-channel aggregation.
// Declared is empty when the same plugin resolves the alias to more than one
// declared tail (display-only; pin is disabled).
type TaskAliasTarget struct {
	Alias     string
	Declared  string
	PluginKey string
}

type taskAliasView struct {
	generation     uint64
	routing        *jsplugin.RoutingGeneration
	expiresAt      time.Time
	byFold         map[string]TaskAliasTarget
	dynamicByModel map[string][]string
}

// TaskPluginsForModel includes channel-scoped providers without turning their
// models into global registry claims. Pricing and submission share this view.
func TaskPluginsForModel(g *jsplugin.RoutingGeneration, name string) []*jsplugin.LoadedPlugin {
	if g == nil {
		return nil
	}
	result := g.PluginsByModel(name)
	view := loadFreshTaskAliasView(g)
	if view == nil {
		return result
	}
	for _, key := range view.dynamicByModel[name] {
		plugin, ok := g.Get(key)
		if ok && !slices.Contains(result, plugin) {
			result = append(result, plugin)
		}
	}
	slices.SortFunc(result, func(a, b *jsplugin.LoadedPlugin) int { return strings.Compare(a.Meta.Key, b.Meta.Key) })
	return result
}

// DynamicTaskEndpointCandidates returns only plugins actually bound to enabled
// task channels exposing the requested sales name. A protocol declaration alone
// never makes a dynamic plugin an owner of unrelated models. Group permissions
// and channel priority remain the distributor's responsibility.
func DynamicTaskEndpointCandidates(g *jsplugin.RoutingGeneration, method, path, name string) []jsplugin.ProtocolBinding {
	if g == nil || name == "" {
		return nil
	}
	view := loadFreshTaskAliasView(g)
	if view == nil || len(view.dynamicByModel[name]) == 0 {
		return nil
	}
	var result []jsplugin.ProtocolBinding
	for _, candidate := range g.LookupDynamicEndpointCandidates(method, path) {
		if slices.Contains(view.dynamicByModel[name], candidate.Plugin.Meta.Key) {
			candidate.Model = name
			result = append(result, candidate)
		}
	}
	return result
}

// IsVideoGenerationModel reports whether name only creates videos, so a text
// or image relay can reject it before channel selection and billing. A task
// model counts when its declared, alias-mapped or channel-scoped plugins bind
// it to the OpenAI video API and none binds it to the OpenAI Images API; the
// built-in video families the pricing view already lists as video-only count
// too.
func IsVideoGenerationModel(g *jsplugin.RoutingGeneration, name string) bool {
	if name == "" {
		return false
	}
	if common.IsOpenAIVideoTaskModel(name) {
		return true
	}
	return taskModelServesEndpoint(g, name, "/v1/videos") && !taskModelServesEndpoint(g, name, "/v1/images/generations")
}

// taskModelServesEndpoint reports whether a declared, alias-mapped or
// channel-scoped plugin binds name to the host protocol behind POST path.
func taskModelServesEndpoint(g *jsplugin.RoutingGeneration, name, path string) bool {
	if g == nil {
		return false
	}
	lookup := name
	if declared, ok := g.CanonicalModel(name); ok {
		lookup = declared
	} else if target, ok := ResolveTaskModelAlias(g, name); ok && target.Declared != "" {
		lookup = target.Declared
	}
	if _, ok := g.LookupEndpoint(http.MethodPost, path, lookup); ok {
		return true
	}
	return len(DynamicTaskEndpointCandidates(g, http.MethodPost, path, name)) > 0
}

const taskAliasViewTTL = 60 * time.Second

var (
	taskAliasViewPtr   atomic.Pointer[taskAliasView]
	taskAliasRebuildMu sync.Mutex
)

// ResolveTaskModelAlias returns the mapping-derived alias target for name
// (exact or ASCII-folded). g is the caller's routing generation: a Number
// mismatch or TTL expiry rebuilds the view against that generation.
func ResolveTaskModelAlias(g *jsplugin.RoutingGeneration, name string) (TaskAliasTarget, bool) {
	if g == nil || name == "" {
		return TaskAliasTarget{}, false
	}
	view := loadFreshTaskAliasView(g)
	if view == nil {
		return TaskAliasTarget{}, false
	}
	target, ok := view.byFold[jsplugin.ASCIIFold(name)]
	return target, ok
}

func loadFreshTaskAliasView(g *jsplugin.RoutingGeneration) *taskAliasView {
	view := taskAliasViewPtr.Load()
	if taskAliasViewFresh(view, g) {
		return view
	}
	taskAliasRebuildMu.Lock()
	defer taskAliasRebuildMu.Unlock()
	view = taskAliasViewPtr.Load()
	if taskAliasViewFresh(view, g) {
		return view
	}
	rebuilt := buildTaskAliasView(g)
	taskAliasViewPtr.Store(rebuilt)
	return rebuilt
}

func taskAliasViewFresh(view *taskAliasView, generation *jsplugin.RoutingGeneration) bool {
	return view != nil && view.routing == generation && time.Now().Before(view.expiresAt)
}

func rebuildTaskAliasView() {
	taskAliasRebuildMu.Lock()
	defer taskAliasRebuildMu.Unlock()
	taskAliasViewPtr.Store(buildTaskAliasView(jsplugin.DefaultRegistry.Generation()))
}

type taskAliasDraft struct {
	spellings []string
	byPlugin  map[string]map[string]struct{}
}

func buildTaskAliasView(generation *jsplugin.RoutingGeneration) *taskAliasView {
	genNum := uint64(0)
	if generation != nil {
		genNum = generation.Number
	}
	view := &taskAliasView{
		generation:     genNum,
		routing:        generation,
		expiresAt:      time.Now().Add(taskAliasViewTTL),
		byFold:         make(map[string]TaskAliasTarget),
		dynamicByModel: make(map[string][]string),
	}
	if DB == nil || generation == nil {
		return view
	}

	var channels []Channel
	err := DB.Select("id", "type", "models", "model_mapping", "setting").
		Where("status = ?", common.ChannelStatusEnabled).
		Find(&channels).Error
	if err != nil {
		common.SysError(common.LogText("rebuild task alias view: %s", err.Error()))
		return view
	}

	drafts := make(map[string]*taskAliasDraft)
	for i := range channels {
		channel := &channels[i]
		if channel.Type == constant.ChannelTypeTaskPlugin {
			key := channel.GetSetting().TaskPluginKey
			if plugin, ok := generation.Get(key); ok && plugin.Meta.DynamicModels {
				for _, name := range channel.GetModels() {
					if name != "" && !slices.Contains(view.dynamicByModel[name], key) {
						view.dynamicByModel[name] = append(view.dynamicByModel[name], key)
					}
				}
			}
		}
		mappingJSON := channel.GetModelMapping()
		if mappingJSON == "" || mappingJSON == "{}" {
			continue
		}
		modelMap := make(map[string]string)
		if err := common.UnmarshalJsonStr(mappingJSON, &modelMap); err != nil {
			common.SysError(common.LogText("task alias view: channel %d model_mapping: %s", channel.Id, err.Error()))
			continue
		}
		inModels := make(map[string]struct{})
		for _, modelName := range channel.GetModels() {
			inModels[modelName] = struct{}{}
		}
		for alias, mapped := range modelMap {
			if mapped == "" {
				continue
			}
			if _, exposed := inModels[alias]; !exposed {
				continue
			}
			if _, declared := generation.CanonicalModel(alias); declared {
				continue
			}
			if _, cyclic := followChannelModelMapping(modelMap, alias); cyclic {
				common.SysError(common.LogText("task alias mapping cycle dropped: channel=%d key=%q", channel.Id, alias))
				continue
			}
			// The chain may end past the declared model, e.g. at a vendor
			// endpoint ID; the last declared hop names the model it serves.
			declared := ""
			for current := alias; ; {
				next := modelMap[current]
				if next == "" || next == current {
					break
				}
				if name, ok := generation.CanonicalModel(next); ok {
					declared = name
				}
				current = next
			}
			if declared == "" {
				continue
			}
			plugin, ok := generation.GetByModel(declared)
			if !ok {
				continue
			}
			fold := jsplugin.ASCIIFold(alias)
			draft := drafts[fold]
			if draft == nil {
				draft = &taskAliasDraft{byPlugin: make(map[string]map[string]struct{})}
				drafts[fold] = draft
			}
			draft.spellings = append(draft.spellings, alias)
			declareds := draft.byPlugin[plugin.Meta.Key]
			if declareds == nil {
				declareds = make(map[string]struct{})
				draft.byPlugin[plugin.Meta.Key] = declareds
			}
			declareds[declared] = struct{}{}
		}
	}

	for _, draft := range drafts {
		alias := draft.spellings[0]
		for _, spelling := range draft.spellings[1:] {
			if spelling < alias {
				alias = spelling
			}
		}
		if len(draft.byPlugin) != 1 {
			pluginKeys := make([]string, 0, len(draft.byPlugin))
			for key := range draft.byPlugin {
				pluginKeys = append(pluginKeys, key)
			}
			common.SysLog(common.LogText("task model alias %q dropped: maps to multiple plugins %v", alias, pluginKeys))
			continue
		}
		var pluginKey, declared string
		for key, declareds := range draft.byPlugin {
			pluginKey = key
			if len(declareds) == 1 {
				for name := range declareds {
					declared = name
				}
			}
		}
		view.byFold[jsplugin.ASCIIFold(alias)] = TaskAliasTarget{
			Alias:     alias,
			Declared:  declared,
			PluginKey: pluginKey,
		}
	}
	return view
}

// followChannelModelMapping walks one channel's mapping the same way
// ModelMappedHelper does: visited-set cycle detection, self-map stops at
// the current hop, a non-self cycle is reported to the caller.
func followChannelModelMapping(modelMap map[string]string, start string) (string, bool) {
	current := start
	visited := map[string]bool{current: true}
	for {
		mapped, exists := modelMap[current]
		if !exists || mapped == "" {
			return current, false
		}
		if visited[mapped] {
			if mapped == current {
				return current, false
			}
			return "", true
		}
		visited[mapped] = true
		current = mapped
	}
}
