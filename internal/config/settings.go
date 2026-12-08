package config

import (
	"errors"
	"fmt"
	"os"
	"slices"
	"strconv"
	"strings"

	"gopkg.in/yaml.v3"
)

// Allowlisted setting keys supported by interactive settings persistence.
const (
	SettingUIReasoning                 = "ui.reasoning"
	SettingUIMessageMode               = "ui.message_mode"
	SettingUIToolCallsDefaultCollapsed = "ui.tool_calls_default_collapsed"
	SettingDefaultReasoningEffort      = "default_reasoning_effort"
	SettingAutoCompactEnabled          = "auto_compact.enabled"
	SettingCodemodeEnabled             = "codemode.enabled"
	SettingCodemodeMode                = "codemode.mode"
	SettingUpdatesMode                 = "updates.mode"
	SettingDebug                       = "debug"

	// UpdatesModeWarn enables update notifications and /update checks.
	UpdatesModeWarn = "warn"
	// UpdatesModeDisabled disables update checks.
	UpdatesModeDisabled = "disabled"
)

type settingSpec struct {
	path                    []string
	isBool                  bool
	options                 []string
	syncLegacyShowReasoning bool
}

var allowedSettings = map[string]settingSpec{
	SettingUIReasoning: {
		path:                    []string{"ui", "reasoning"},
		options:                 []string{ReasoningPeek, ReasoningFull, ReasoningOff},
		syncLegacyShowReasoning: true,
	},
	SettingUIMessageMode: {
		path:    []string{"ui", "message_mode"},
		options: []string{MessageModeQueue, MessageModeSteer},
	},
	SettingUIToolCallsDefaultCollapsed: {
		path:   []string{"ui", "tool_calls_default_collapsed"},
		isBool: true,
	},
	SettingDefaultReasoningEffort: {
		path:    []string{"default_reasoning_effort"},
		options: []string{ReasoningEffortAuto, ReasoningEffortLow, ReasoningEffortMedium, ReasoningEffortHigh},
	},
	SettingAutoCompactEnabled: {
		path:   []string{"auto_compact", "enabled"},
		isBool: true,
	},
	SettingCodemodeEnabled: {
		path:   []string{"codemode", "enabled"},
		isBool: true,
	},
	SettingCodemodeMode: {
		path:    []string{"codemode", "mode"},
		options: []string{CodemodeModeOn, CodemodeModeOnly},
	},
	SettingUpdatesMode: {
		path:    []string{"updates", "mode"},
		options: []string{UpdatesModeWarn, UpdatesModeDisabled},
	},
	SettingDebug: {
		path:   []string{"debug"},
		isBool: true,
	},
}

// UpdateSettingBool writes an allowlisted boolean setting into the YAML config
// file at path while preserving comments, key ordering, and unrelated fields.
// When path is empty, GlobalPath() is used.
func UpdateSettingBool(path, key string, value bool) error {
	spec, ok := allowedSettings[key]
	if !ok {
		return fmt.Errorf("unknown setting %q", key)
	}
	if !spec.isBool {
		return fmt.Errorf("setting %q requires a string value", key)
	}
	return updateSettingFile(path, spec, func(parent *yaml.Node, leaf string) {
		setMappingBool(parent, leaf, value)
	})
}

// UpdateSettingEnum writes an allowlisted enum setting into the YAML config
// file at path while preserving comments, key ordering, and unrelated fields.
// When path is empty, GlobalPath() is used.
func UpdateSettingEnum(path, key, value string) error {
	spec, ok := allowedSettings[key]
	if !ok {
		return fmt.Errorf("unknown setting %q", key)
	}
	if spec.isBool {
		return fmt.Errorf("setting %q requires a boolean value", key)
	}
	if !slices.Contains(spec.options, value) {
		return fmt.Errorf("invalid value %q for %s (valid: %s)", value, key, strings.Join(spec.options, ", "))
	}
	return updateSettingFile(path, spec, func(parent *yaml.Node, leaf string) {
		setMappingStringValue(parent, leaf, value)
		if spec.syncLegacyShowReasoning && mappingChild(parent, "show_reasoning") != nil {
			setMappingBool(parent, "show_reasoning", value != ReasoningOff)
		}
	})
}

// LoadSettingsState reads the global config file and any project-local
// .tau.yaml in cwd without modifying either file. It returns the effective
// merged config and the set of allowlisted keys overridden by .tau.yaml.
func LoadSettingsState(globalPath, cwd string) (Config, map[string]bool, error) {
	if strings.TrimSpace(globalPath) == "" {
		globalPath = GlobalPath()
	}
	globalCfg, _, err := readConfigFile(globalPath)
	if err != nil {
		return Config{}, nil, err
	}
	localCfg, localFound, err := readConfigFile(LocalPath(cwd))
	if err != nil {
		return Config{}, nil, err
	}
	merged := mergeConfigs(globalCfg, localCfg)
	if !merged.UI.showReasoningSet {
		merged.UI.ShowReasoning = true
	}
	return merged, detectLocalSettingOverrides(globalCfg, localCfg, localFound), nil
}

func detectLocalSettingOverrides(globalCfg, localCfg Config, localFound bool) map[string]bool {
	if !localFound {
		return nil
	}
	overrides := make(map[string]bool)
	if strings.TrimSpace(localCfg.UI.Reasoning) != "" ||
		(localCfg.UI.showReasoningSet && strings.TrimSpace(globalCfg.UI.Reasoning) == "") {
		overrides[SettingUIReasoning] = true
	}
	if localCfg.UI.toolCallsDefaultCollapsedSet {
		overrides[SettingUIToolCallsDefaultCollapsed] = true
	}
	if strings.TrimSpace(localCfg.UI.MessageMode) != "" {
		overrides[SettingUIMessageMode] = true
	}
	if strings.TrimSpace(localCfg.DefaultReasoningEffort) != "" {
		overrides[SettingDefaultReasoningEffort] = true
	}
	if localCfg.AutoCompact.enabledSet {
		overrides[SettingAutoCompactEnabled] = true
	}
	if strings.TrimSpace(localCfg.Updates.Mode) != "" {
		overrides[SettingUpdatesMode] = true
	}
	if localCfg.Debug {
		overrides[SettingDebug] = true
	}
	if len(overrides) == 0 {
		return nil
	}
	return overrides
}

func updateSettingFile(path string, spec settingSpec, mutate func(parent *yaml.Node, leaf string)) error {
	if strings.TrimSpace(path) == "" {
		path = GlobalPath()
	}

	doc, root, err := loadYAMLMappingDoc(path)
	if err != nil {
		return err
	}

	parent, err := ensureMappingPath(root, spec.path[:len(spec.path)-1], path)
	if err != nil {
		return err
	}
	mutate(parent, spec.path[len(spec.path)-1])

	out, err := yaml.Marshal(doc)
	if err != nil {
		return fmt.Errorf("marshal config %s: %w", path, err)
	}

	var checkCfg Config
	if err := yaml.Unmarshal(out, &checkCfg); err != nil {
		return fmt.Errorf("validate config %s: %w", path, err)
	}
	if err := Validate(checkCfg); err != nil {
		return fmt.Errorf("validate config %s: %w", path, err)
	}

	return atomicWriteFile(path, out, 0o644)
}

func loadYAMLMappingDoc(path string) (*yaml.Node, *yaml.Node, error) {
	var doc yaml.Node
	data, err := os.ReadFile(path)
	switch {
	case err == nil:
		if strings.TrimSpace(string(data)) != "" {
			if err := yaml.Unmarshal(data, &doc); err != nil {
				return nil, nil, fmt.Errorf("parse config %s: %w", path, err)
			}
		}
	case errors.Is(err, os.ErrNotExist):
		// Missing file: start from an empty document below.
	default:
		return nil, nil, fmt.Errorf("read config %s: %w", path, err)
	}

	if doc.Kind != yaml.DocumentNode || len(doc.Content) == 0 {
		root := configMappingNode(&doc)
		return &doc, root, nil
	}

	root := doc.Content[0]
	if root.Kind == yaml.ScalarNode && root.Tag == "!!null" {
		convertNullToMapping(root)
		return &doc, root, nil
	}
	if root.Kind != yaml.MappingNode {
		return nil, nil, fmt.Errorf("parse config %s: root document must be a YAML mapping", path)
	}
	return &doc, root, nil
}

func ensureMappingPath(root *yaml.Node, segments []string, path string) (*yaml.Node, error) {
	curr := root
	for i, seg := range segments {
		child := mappingChild(curr, seg)
		switch {
		case child == nil:
			next := &yaml.Node{Kind: yaml.MappingNode}
			curr.Content = append(
				curr.Content,
				&yaml.Node{Kind: yaml.ScalarNode, Value: seg},
				next,
			)
			curr = next
		case child.Kind == yaml.MappingNode:
			curr = child
		case child.Kind == yaml.ScalarNode && child.Tag == "!!null":
			convertNullToMapping(child)
			curr = child
		default:
			return nil, fmt.Errorf("config %s: %q is not a YAML mapping", path, strings.Join(segments[:i+1], "."))
		}
	}
	return curr, nil
}

func convertNullToMapping(node *yaml.Node) {
	node.Kind = yaml.MappingNode
	node.Tag = ""
	node.Value = ""
	node.Style = 0
	node.Content = nil
}

func setMappingStringValue(mapping *yaml.Node, key, value string) {
	for i := 0; i+1 < len(mapping.Content); i += 2 {
		if mapping.Content[i].Value == key {
			mapping.Content[i+1].Content = nil
			mapping.Content[i+1].SetString(value)
			return
		}
	}
	keyNode := &yaml.Node{Kind: yaml.ScalarNode, Value: key}
	valueNode := &yaml.Node{Kind: yaml.ScalarNode}
	valueNode.SetString(value)
	mapping.Content = append(mapping.Content, keyNode, valueNode)
}

func setMappingBool(mapping *yaml.Node, key string, value bool) {
	for i := 0; i+1 < len(mapping.Content); i += 2 {
		if mapping.Content[i].Value == key {
			valNode := mapping.Content[i+1]
			valNode.Kind = yaml.ScalarNode
			valNode.Tag = "!!bool"
			valNode.Value = strconv.FormatBool(value)
			valNode.Style = 0
			valNode.Content = nil
			return
		}
	}
	mapping.Content = append(
		mapping.Content,
		&yaml.Node{Kind: yaml.ScalarNode, Value: key},
		&yaml.Node{Kind: yaml.ScalarNode, Tag: "!!bool", Value: strconv.FormatBool(value)},
	)
}
