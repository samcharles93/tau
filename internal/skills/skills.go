package skills

import (
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"gopkg.in/yaml.v3"

	tauconfig "github.com/samcharles93/tau/internal/config"
)

const (
	SkillFileName             = "SKILL.md"
	SkillFileNameLower        = "skill.md"
	MaxNameLength             = 64
	MaxDescriptionLength      = 1024
	MaxCompatibilityLength    = 500
	MaxInstructionsLength     = 32000
	maxPromptDescriptionRunes = 140
	maxDiscoveryDepth         = 6

	userInteropPriority    = 10
	userLegacyPriority     = 20
	userNativePriority     = 30
	projectInteropPriority = 110
	projectClaudePriority  = 120
	projectNativePriority  = 130
	extraPathPriority      = 1000
)

var skillNamePattern = regexp.MustCompile(`^[a-z0-9]+(?:-[a-z0-9]+)*$`)

// skillFileRegex matches a SKILL.md file regardless of case. Anchored
// at both ends so we don't match names like "not-skill.md" or
// "skill.md.bak".
var skillFileRegex = regexp.MustCompile(`(?i)^skill\.md$`)

type Scope string

const (
	ScopeUser    Scope = "user"
	ScopeProject Scope = "project"
	ScopeBuiltin Scope = "builtin"
)

type DiagnosticSeverity string

const (
	SeverityWarning DiagnosticSeverity = "warning"
	SeverityError   DiagnosticSeverity = "error"
)

// Diagnostic reports a parse, validation, or precedence issue discovered while loading skills.
type Diagnostic struct {
	Path      string
	SkillName string
	Severity  DiagnosticSeverity
	Message   string
}

// Source describes one root directory to scan for skills.
type Source struct {
	Root     string
	Scope    Scope
	Priority int
}

// Skill represents a parsed skill directory.
type Skill struct {
	Name                   string            `yaml:"name" json:"name"`
	Description            string            `yaml:"description" json:"description"`
	UserInvocable          bool              `yaml:"user-invocable" json:"user-invocable"`
	DisableModelInvocation bool              `yaml:"disable-model-invocation" json:"disable_model_invocation"`
	License                string            `yaml:"license,omitempty" json:"license,omitempty"`
	Compatibility          string            `yaml:"compatibility,omitempty" json:"compatibility,omitempty"`
	Metadata               map[string]string `yaml:"metadata,omitempty" json:"metadata,omitempty"`
	AllowedTools           string            `yaml:"allowed-tools,omitempty" json:"allowed_tools,omitempty"`
	Enabled                bool              `yaml:"enabled" json:"enabled"`
	Instructions           string            `yaml:"-" json:"instructions"`
	Path                   string            `yaml:"-" json:"path"`
	SkillFilePath          string            `yaml:"-" json:"skill_file_path"`
	Scope                  Scope             `yaml:"-" json:"scope"`
	SourceRoot             string            `yaml:"-" json:"source_root"`
	Priority               int               `yaml:"-" json:"priority"`
}

// UserSources returns the user-level skill roots Tau should scan.
func UserSources() []Source {
	sources := []Source{
		{
			Root:     filepath.Join(tauconfig.Dir(), "skills"),
			Scope:    ScopeUser,
			Priority: userNativePriority,
		},
	}

	homeDir, err := os.UserHomeDir()
	if err != nil {
		return sources
	}

	sources = append(
		sources,
		Source{Root: filepath.Join(homeDir, ".tau", "skills"), Scope: ScopeUser, Priority: userLegacyPriority},
		Source{Root: filepath.Join(homeDir, ".agents", "skills"), Scope: ScopeUser, Priority: userInteropPriority},
	)

	return sources
}

// ProjectSources returns the project-level skill roots Tau should scan.
func ProjectSources(workingDir string) []Source {
	trimmed := strings.TrimSpace(workingDir)
	if trimmed == "" {
		return nil
	}

	return []Source{
		{Root: filepath.Join(trimmed, ".agents", "skills"), Scope: ScopeProject, Priority: projectInteropPriority},
		{Root: filepath.Join(trimmed, ".claude", "skills"), Scope: ScopeProject, Priority: projectClaudePriority},
		{Root: filepath.Join(trimmed, ".tau", "skills"), Scope: ScopeProject, Priority: projectNativePriority},
	}
}

// DefaultSources returns the standard Tau skill discovery roots.
func DefaultSources(workingDir string) []Source {
	sources := append([]Source{}, UserSources()...)
	sources = append(sources, ProjectSources(workingDir)...)
	return sources
}

// Discover scans all sources, parses skills, applies precedence, and returns the surviving skills plus diagnostics.
func Discover(sources []Source) ([]*Skill, []Diagnostic) {
	var diagnostics []Diagnostic
	selected := make(map[string]*Skill)

	for _, source := range sources {
		discoverFromSource(source, selected, &diagnostics)
	}

	results := make([]*Skill, 0, len(selected))
	for _, skill := range selected {
		results = append(results, skill)
	}

	slices.SortFunc(results, func(left, right *Skill) int {
		if compare := strings.Compare(strings.ToLower(left.Name), strings.ToLower(right.Name)); compare != 0 {
			return compare
		}
		return strings.Compare(strings.ToLower(left.SkillFilePath), strings.ToLower(right.SkillFilePath))
	})

	slices.SortFunc(diagnostics, func(left, right Diagnostic) int {
		if compare := strings.Compare(strings.ToLower(left.Path), strings.ToLower(right.Path)); compare != 0 {
			return compare
		}
		return strings.Compare(strings.ToLower(left.Message), strings.ToLower(right.Message))
	})

	return results, diagnostics
}

// discoverFromSource walks one source root, recording selected skills and
// appending diagnostics.
func discoverFromSource(source Source, selected map[string]*Skill, diagnostics *[]Diagnostic) {
	root := strings.TrimSpace(source.Root)
	if root == "" {
		return
	}

	info, err := os.Stat(root)
	if errors.Is(err, os.ErrNotExist) {
		return
	}
	if err != nil {
		*diagnostics = append(*diagnostics, Diagnostic{Path: root, Severity: SeverityError, Message: err.Error()})
		return
	}
	if !info.IsDir() {
		return
	}

	walkErr := filepath.WalkDir(root, func(path string, entry fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			*diagnostics = append(*diagnostics, Diagnostic{Path: path, Severity: SeverityError, Message: walkErr.Error()})
			return nil //nolint:nilerr // recorded as a diagnostic; the walk must continue
		}

		if entry.IsDir() {
			if shouldSkipDir(path, root, entry.Name()) {
				return filepath.SkipDir
			}
			return nil
		}

		if !skillFileRegex.MatchString(entry.Name()) {
			return nil
		}

		skill, parseDiagnostics, err := Parse(path)
		*diagnostics = append(*diagnostics, parseDiagnostics...)
		if err != nil || HasErrors(parseDiagnostics) {
			return nil //nolint:nilerr // parse problems are already in diagnostics; skip the skill
		}

		skill.Scope = source.Scope
		skill.SourceRoot = root
		skill.Priority = source.Priority

		key := strings.ToLower(skill.Name)
		if existing, ok := selected[key]; ok {
			if shouldReplaceSkill(existing, skill) {
				*diagnostics = append(*diagnostics, Diagnostic{
					Path:      existing.SkillFilePath,
					SkillName: existing.Name,
					Severity:  SeverityWarning,
					Message:   fmt.Sprintf("shadowed by %s", skill.SkillFilePath),
				})
				selected[key] = skill
			} else {
				*diagnostics = append(*diagnostics, Diagnostic{
					Path:      skill.SkillFilePath,
					SkillName: skill.Name,
					Severity:  SeverityWarning,
					Message:   fmt.Sprintf("shadowed by %s", existing.SkillFilePath),
				})
			}
			return nil
		}

		selected[key] = skill
		return nil
	})
	if walkErr != nil {
		*diagnostics = append(*diagnostics, Diagnostic{Path: root, Severity: SeverityError, Message: walkErr.Error()})
	}
}

// Parse reads and parses a single SKILL.md file.
func Parse(path string) (*Skill, []Diagnostic, error) {
	content, err := os.ReadFile(path)
	if err != nil {
		diagnostic := Diagnostic{Path: path, Severity: SeverityError, Message: err.Error()}
		return nil, []Diagnostic{diagnostic}, err
	}

	frontmatter, body, err := SplitFrontmatter(string(content))
	if err != nil {
		diagnostic := Diagnostic{Path: path, Severity: SeverityError, Message: err.Error()}
		return nil, []Diagnostic{diagnostic}, err
	}

	var skill Skill
	if err := unmarshalFrontmatter(frontmatter, &skill); err != nil {
		diagnostic := Diagnostic{Path: path, Severity: SeverityError, Message: fmt.Sprintf("parsing frontmatter: %v", err)}
		return nil, []Diagnostic{diagnostic}, err
	}

	skill.Path = filepath.Dir(path)
	skill.SkillFilePath = path
	skill.Instructions = strings.TrimSpace(body)

	// Default Enabled to true when the key is absent from frontmatter.
	// Go zero-value for bool is false, so we check the raw YAML to
	// distinguish absent from explicit false.
	if !strings.Contains(frontmatter, "enabled:") {
		skill.Enabled = true
	}

	diagnostics := validateSkill(&skill)
	if HasErrors(diagnostics) {
		return nil, diagnostics, errors.New("skill validation failed")
	}

	return &skill, diagnostics, nil
}

// FilterDisabled returns skills not listed in disabledNames and with
// Enabled != false (absent defaults to true).
func FilterDisabled(skillSet []*Skill, disabledNames []string) []*Skill {
	if len(disabledNames) == 0 {
		return cloneSkills(skillSet)
	}

	disabled := make(map[string]struct{}, len(disabledNames))
	for _, name := range disabledNames {
		trimmed := strings.ToLower(strings.TrimSpace(name))
		if trimmed == "" {
			continue
		}
		disabled[trimmed] = struct{}{}
	}

	filtered := make([]*Skill, 0, len(skillSet))
	for _, skill := range skillSet {
		if skill == nil {
			continue
		}
		if _, blocked := disabled[strings.ToLower(skill.Name)]; blocked {
			continue
		}
		if !skill.Enabled {
			continue
		}
		filtered = append(filtered, cloneSkill(skill))
	}

	return filtered
}

// FilterUserInvocable returns only user-invocable skills.
func FilterUserInvocable(skillSet []*Skill) []*Skill {
	filtered := make([]*Skill, 0, len(skillSet))
	for _, skill := range skillSet {
		if skill == nil || !skill.UserInvocable {
			continue
		}
		filtered = append(filtered, cloneSkill(skill))
	}
	return filtered
}

// HasErrors reports whether any diagnostic is fatal.
func HasErrors(diagnostics []Diagnostic) bool {
	for _, diagnostic := range diagnostics {
		if diagnostic.Severity == SeverityError {
			return true
		}
	}
	return false
}

// summarizePromptDescription condenses a skill description to a single-line
// summary for the tier-1 prompt index: the first sentence when it fits within
// maxPromptDescriptionRunes, or a word-boundary truncation with an ellipsis
// otherwise.
func summarizePromptDescription(desc string) string {
	cleaned := strings.Join(strings.Fields(desc), " ")
	if cleaned == "" {
		return ""
	}
	if sentence, ok := firstSentence(cleaned); ok && utf8.RuneCountInString(sentence) <= maxPromptDescriptionRunes {
		return sentence
	}
	return truncateRunesAtWord(cleaned, maxPromptDescriptionRunes)
}

// firstSentence extracts the first sentence from a whitespace-normalized string
// when a sentence terminator ('.', '!', or '?') is followed by a space or ends
// the string. Common abbreviations and numeric list markers are skipped.
func firstSentence(s string) (string, bool) {
	for i := 0; i < len(s); i++ {
		switch s[i] {
		case '.', '!', '?':
			if i+1 < len(s) && s[i+1] != ' ' {
				continue
			}
			candidate := s[:i+1]
			if s[i] == '.' && (endsWithAbbreviation(candidate) || endsWithListNumber(candidate)) {
				continue
			}
			return candidate, true
		}
	}
	return "", false
}

func endsWithAbbreviation(s string) bool {
	lower := strings.ToLower(s)
	for _, abbr := range []string{"e.g.", "i.e.", "etc.", "vs."} {
		if !strings.HasSuffix(lower, abbr) {
			continue
		}
		prefixLen := len(lower) - len(abbr)
		if prefixLen == 0 {
			return true
		}
		prev := lower[prefixLen-1]
		if prev == ' ' || prev == '(' || prev == '"' || prev == '\'' {
			return true
		}
	}
	return false
}

func endsWithListNumber(s string) bool {
	j := len(s) - 2
	if j < 0 || s[j] < '0' || s[j] > '9' {
		return false
	}
	for j >= 0 && s[j] >= '0' && s[j] <= '9' {
		j--
	}
	return j < 0 || s[j] == ' ' || s[j] == '('
}

func truncateRunesAtWord(s string, maxRunes int) string {
	runes := []rune(s)
	if len(runes) <= maxRunes {
		return s
	}
	limit := maxRunes - 1
	cut := limit
	for cut > 0 && !unicode.IsSpace(runes[cut]) {
		cut--
	}
	if cut == 0 {
		cut = limit
	}
	trimmed := strings.TrimRight(string(runes[:cut]), " ,;:-")
	if trimmed == "" {
		trimmed = string(runes[:limit])
	}
	return trimmed + "…"
}

// ToPromptIndex renders the skill catalog as a compact, scannable
// one-line-per-skill index (Tier 1 of progressive disclosure per the
// Agent Skills spec). Each entry lists the skill name and a concise
// single-line summary; full instructions are loaded on demand by name
// through the skill tool.
func ToPromptIndex(skillSet []*Skill) string {
	if len(skillSet) == 0 {
		return ""
	}

	var builder strings.Builder
	builder.WriteString("<available_skills>\n")
	for _, skill := range skillSet {
		if skill == nil || skill.DisableModelInvocation {
			continue
		}
		line := fmt.Sprintf(
			"  - %s: %s",
			escapeXML(skill.Name),
			escapeXML(summarizePromptDescription(skill.Description)),
		)
		if skill.Compatibility != "" {
			line += fmt.Sprintf(" [compat: %s]", escapeXML(skill.Compatibility))
		}
		line += "\n"
		builder.WriteString(line)
	}
	builder.WriteString("</available_skills>")
	return builder.String()
}

// ToPromptXML renders the tier-1 skill catalog for prompt injection.
func ToPromptXML(skillSet []*Skill) string {
	if len(skillSet) == 0 {
		return ""
	}

	var builder strings.Builder
	builder.WriteString("<available_skills>\n")
	for _, skill := range skillSet {
		if skill == nil || skill.DisableModelInvocation {
			continue
		}
		builder.WriteString("  <skill>\n")
		fmt.Fprintf(&builder, "    <name>%s</name>\n", escapeXML(skill.Name))
		fmt.Fprintf(&builder, "    <description>%s</description>\n", escapeXML(skill.Description))
		fmt.Fprintf(&builder, "    <location>%s</location>\n", escapeXML(filepath.ToSlash(skill.SkillFilePath)))
		builder.WriteString("  </skill>\n")
	}
	builder.WriteString("</available_skills>")
	return builder.String()
}

func AdditionalSources(paths []string, scope Scope) []Source {
	sources := make([]Source, 0, len(paths))
	for _, path := range paths {
		trimmed := strings.TrimSpace(path)
		if trimmed == "" {
			continue
		}
		sources = append(sources, Source{Root: trimmed, Scope: scope, Priority: extraPathPriority})
	}
	return sources
}

func validateSkill(skill *Skill) []Diagnostic {
	var diagnostics []Diagnostic
	name := strings.TrimSpace(skill.Name)
	if name == "" {
		diagnostics = append(diagnostics, Diagnostic{Path: skill.SkillFilePath, Severity: SeverityError, Message: "name is required"})
	} else {
		if len(name) > MaxNameLength {
			diagnostics = append(diagnostics, Diagnostic{Path: skill.SkillFilePath, SkillName: name, Severity: SeverityWarning, Message: fmt.Sprintf("name exceeds %d characters", MaxNameLength)})
		}
		if !skillNamePattern.MatchString(name) {
			diagnostics = append(diagnostics, Diagnostic{Path: skill.SkillFilePath, SkillName: name, Severity: SeverityWarning, Message: "name should contain lowercase letters, numbers, and single hyphens only"})
		}
		parentDir := filepath.Base(filepath.Dir(skill.SkillFilePath))
		if parentDir != "" && parentDir != "." && parentDir != name {
			diagnostics = append(diagnostics, Diagnostic{Path: skill.SkillFilePath, SkillName: name, Severity: SeverityWarning, Message: fmt.Sprintf("name %q does not match parent directory %q", name, parentDir)})
		}
	}

	description := strings.TrimSpace(skill.Description)
	if description == "" {
		diagnostics = append(diagnostics, Diagnostic{Path: skill.SkillFilePath, SkillName: name, Severity: SeverityError, Message: "description is required"})
	} else if len(description) > MaxDescriptionLength {
		diagnostics = append(diagnostics, Diagnostic{Path: skill.SkillFilePath, SkillName: name, Severity: SeverityWarning, Message: fmt.Sprintf("description exceeds %d characters", MaxDescriptionLength)})
	}

	compatibility := strings.TrimSpace(skill.Compatibility)
	if compatibility != "" && len(compatibility) > MaxCompatibilityLength {
		diagnostics = append(diagnostics, Diagnostic{Path: skill.SkillFilePath, SkillName: name, Severity: SeverityWarning, Message: fmt.Sprintf("compatibility exceeds %d characters", MaxCompatibilityLength)})
	}

	if len(skill.Instructions) > MaxInstructionsLength {
		diagnostics = append(diagnostics, Diagnostic{Path: skill.SkillFilePath, SkillName: name, Severity: SeverityError, Message: fmt.Sprintf("instructions exceed maximum length of %d characters", MaxInstructionsLength)})
	}

	return diagnostics
}

// SplitFrontmatter separates a leading YAML frontmatter block (delimited by
// `---` lines) from the remaining Markdown body. Shared by skill and agent
// definition parsing so both use identical frontmatter conventions.
func SplitFrontmatter(content string) (string, string, error) {
	content = strings.TrimPrefix(content, "\uFEFF")
	content = strings.ReplaceAll(content, "\r\n", "\n")
	content = strings.ReplaceAll(content, "\r", "\n")

	lines := strings.Split(content, "\n")
	start := -1
	for index, line := range lines {
		if strings.TrimSpace(line) == "" {
			continue
		}
		start = index
		break
	}
	if start == -1 || strings.TrimSpace(lines[start]) != "---" {
		return "", "", errors.New("no YAML frontmatter found")
	}

	end := -1
	for index := start + 1; index < len(lines); index++ {
		if strings.TrimSpace(lines[index]) == "---" {
			end = index
			break
		}
	}
	if end == -1 {
		return "", "", errors.New("unclosed frontmatter")
	}

	frontmatter := strings.Join(lines[start+1:end], "\n")
	body := strings.Join(lines[end+1:], "\n")
	return frontmatter, body, nil
}

func unmarshalFrontmatter(frontmatter string, skill *Skill) error {
	return UnmarshalFrontmatter(frontmatter, skill)
}

// UnmarshalFrontmatter unmarshals a YAML frontmatter block into out, retrying
// with automatic quoting of unquoted colon-containing values (a common
// authoring mistake, e.g. `description: Handles X: Y`) if the first attempt
// fails. Shared by skill and agent definition parsing.
func UnmarshalFrontmatter(frontmatter string, out any) error {
	if err := yaml.Unmarshal([]byte(frontmatter), out); err == nil {
		return nil
	}

	normalized := quoteColonValues(frontmatter)
	if normalized == frontmatter {
		return yaml.Unmarshal([]byte(frontmatter), out)
	}
	return yaml.Unmarshal([]byte(normalized), out)
}

// quoteColonValues quotes unquoted values that contain a colon so the line
// parses as a single scalar (e.g. `description: Handles X: Y`). Continuation
// lines of multi-line values (block scalars, multi-line plain or quoted
// scalars) are left untouched so their content is never mis-quoted.
func quoteColonValues(frontmatter string) string {
	lines := strings.Split(frontmatter, "\n")
	scanner := &frontmatterScanner{blockIndent: -1, scalarIndent: -1}
	for index, line := range lines {
		lines[index] = scanner.process(line)
	}
	return strings.Join(lines, "\n")
}

// frontmatterScanner tracks multi-line YAML constructs across the lines of a
// frontmatter block so continuation lines are not mistaken for key/value
// pairs.
type frontmatterScanner struct {
	blockIndent  int // indent of the line that opened a | or > block scalar, -1 when none
	scalarIndent int // indent of a line whose plain/quoted scalar may continue, -1 when none
}

// process handles one frontmatter line, returning it with an unquoted
// colon-containing value quoted when needed. Blank lines, comments, and
// continuation lines of multi-line values are returned unchanged.
func (s *frontmatterScanner) process(line string) string {
	trimmed := strings.TrimSpace(line)
	if trimmed == "" || strings.HasPrefix(trimmed, "#") {
		return line
	}
	indent := len(line) - len(strings.TrimLeft(line, " "))
	if s.insideValue(indent) {
		return line
	}
	separator := strings.Index(line, ":")
	if separator <= 0 {
		s.trackSequenceBlock(trimmed, indent)
		return line
	}
	return s.quoteEntry(line, separator, indent)
}

// insideValue reports whether a non-blank line at the given indent continues a
// multi-line value, closing the tracked construct once the line dedents.
func (s *frontmatterScanner) insideValue(indent int) bool {
	switch {
	case s.blockIndent >= 0 && indent > s.blockIndent:
		return true
	case s.blockIndent >= 0:
		s.blockIndent = -1
	case s.scalarIndent >= 0 && indent > s.scalarIndent:
		return true
	}
	return false
}

// trackSequenceBlock records a block scalar opened by a bare sequence item
// such as "- |" (a line with no key of its own).
func (s *frontmatterScanner) trackSequenceBlock(trimmed string, indent int) {
	item := strings.TrimSpace(strings.TrimPrefix(trimmed, "-"))
	if strings.HasPrefix(trimmed, "-") && blockScalarHeader(item) {
		s.blockIndent = indent
	}
}

// quoteEntry handles a "key: value" line: a value containing an unquoted colon
// is wrapped in double quotes so the line parses as a single scalar.
func (s *frontmatterScanner) quoteEntry(line string, separator, indent int) string {
	key := strings.TrimSpace(line[:separator])
	value := strings.TrimSpace(line[separator+1:])
	s.scalarIndent = -1
	switch {
	case value == "":
		// Key opens a nested mapping or sequence; children are separate lines.
	case blockScalarHeader(value):
		s.blockIndent = indent
	case strings.HasPrefix(value, "\""), strings.HasPrefix(value, "'"):
		if !quoteClosed(value) {
			s.scalarIndent = indent
		}
	case !strings.Contains(value, ":"):
		s.scalarIndent = indent
	case key == "metadata":
		// Metadata values are left alone.
	default:
		escaped := strings.ReplaceAll(value, "\"", "\\\"")
		s.scalarIndent = indent
		return line[:separator+1] + " \"" + escaped + "\""
	}
	return line
}

// blockScalarHeader reports whether a value is a YAML block scalar header:
// "|" or ">" optionally followed by indentation/chomping indicators
// (e.g. "|-", ">+", "|2") and an optional trailing comment.
func blockScalarHeader(value string) bool {
	if idx := strings.Index(value, " #"); idx >= 0 {
		value = strings.TrimSpace(value[:idx])
	}
	if value == "" || (value[0] != '|' && value[0] != '>') {
		return false
	}
	return strings.Trim(value[1:], "0123456789+-") == ""
}

// quoteClosed reports whether a value's opening quote is closed on the same
// line, i.e. the scalar does not continue onto following indented lines.
func quoteClosed(value string) bool {
	quote := value[0]
	for i := 1; i < len(value); {
		switch {
		case value[i] == '\\' && quote == '"':
			i += 2 // skip escaped character in a double-quoted scalar
		case value[i] == quote && quote == '\'' && i+1 < len(value) && value[i+1] == '\'':
			i += 2 // '' is an escaped quote in a single-quoted scalar
		case value[i] == quote:
			return true
		default:
			i++
		}
	}
	return false
}

func shouldSkipDir(path, root, name string) bool {
	relative, err := filepath.Rel(root, path)
	if err != nil {
		return false
	}
	if relative == "." {
		return false
	}
	if strings.HasPrefix(name, ".") || name == "node_modules" {
		return true
	}
	depth := strings.Count(filepath.ToSlash(relative), "/") + 1
	return depth > maxDiscoveryDepth
}

func shouldReplaceSkill(existing, candidate *Skill) bool {
	if candidate.Priority != existing.Priority {
		return candidate.Priority > existing.Priority
	}
	return strings.Compare(strings.ToLower(candidate.SkillFilePath), strings.ToLower(existing.SkillFilePath)) > 0
}

func cloneSkill(skill *Skill) *Skill {
	if skill == nil {
		return nil
	}
	clone := *skill
	if skill.Metadata != nil {
		clone.Metadata = make(map[string]string, len(skill.Metadata))
		maps.Copy(clone.Metadata, skill.Metadata)
	}
	return &clone
}

func cloneSkills(skillSet []*Skill) []*Skill {
	if skillSet == nil {
		return nil
	}
	clones := make([]*Skill, 0, len(skillSet))
	for _, skill := range skillSet {
		clones = append(clones, cloneSkill(skill))
	}
	return clones
}

func cloneDiagnostics(diagnostics []Diagnostic) []Diagnostic {
	if diagnostics == nil {
		return nil
	}
	clones := make([]Diagnostic, len(diagnostics))
	copy(clones, diagnostics)
	return clones
}

func escapeXML(value string) string {
	replacer := strings.NewReplacer(
		"&", "&amp;",
		"<", "&lt;",
		">", "&gt;",
		"\"", "&quot;",
		"'", "&apos;",
	)
	return replacer.Replace(value)
}
