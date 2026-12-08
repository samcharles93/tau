package chat

import "context"

// SettingKind identifies the control type for a configurable setting.
type SettingKind string

const (
	// SettingKindBool represents a boolean on/off preference.
	SettingKindBool SettingKind = "bool"
	// SettingKindEnum represents a preference with a fixed list of string options.
	SettingKindEnum SettingKind = "enum"
)

// SettingScope describes when a persisted setting change takes effect.
type SettingScope string

const (
	// SettingScopeLive indicates that changes apply immediately in the running session.
	SettingScopeLive SettingScope = "live"
	// SettingScopeNextSession indicates that changes take effect on the next launch.
	SettingScopeNextSession SettingScope = "next_session"
)

// SettingItem describes a single user preference exposed by the settings view.
type SettingItem struct {
	Key         string
	Group       string
	Label       string
	Description string
	Kind        SettingKind
	Scope       SettingScope
	Options     []string
	BoolValue   bool
	StringValue string
	Note        string
	Dimmed      bool
}

// SettingsSnapshot holds the target config path and current setting values.
type SettingsSnapshot struct {
	ConfigPath string
	Items      []SettingItem
}

// SettingsController loads and updates interactive user preferences.
type SettingsController interface {
	Load(ctx context.Context) (SettingsSnapshot, error)
	SetBool(ctx context.Context, key string, value bool) (SettingsSnapshot, error)
	SetEnum(ctx context.Context, key, value string) (SettingsSnapshot, error)
}
