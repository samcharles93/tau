package agent

import (
	_ "embed"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/samcharles93/tau/internal/agent/prompttmpl"
	agentspec "github.com/samcharles93/tau/internal/agent/spec"
	"github.com/samcharles93/tau/internal/agent/tools"
	"github.com/samcharles93/tau/internal/skills"
)

//go:embed templates/agent.md.tpl
var agentPromptTpl string

// PromptConfig holds all inputs for building the system prompt.
type PromptConfig struct {
	// Tools holds tool capability metadata for custom templates. The default
	// agent.md.tpl omits <tools> because tool definitions are sent in the API
	// tools payload on every request.
	Tools []tools.Schema

	// Skills are the active skill catalog discovered at session start. Full
	// instructions are loaded separately when a skill applies.
	Skills []*skills.Skill

	// ContextFiles are trusted project-level instruction documents (AGENTS.md,
	// etc.) whose precedence is below the current user request.
	ContextFiles []ContextFile

	// Guidelines are additional instruction lines from trusted extensions.
	Guidelines []string

	// CWD is the working directory for the agent session.
	CWD string

	// CustomPrompt replaces the default template if non-empty.
	// Must be a valid Go text/template string.
	CustomPrompt string

	// AppendPrompt contains trusted host-level system instructions appended in a
	// clearly delimited block after the generated prompt.
	//
	// Deprecated: removed per P0.3 decision - trusted-host injection is not a
	// use case worth building a mechanism for. Write a custom agent spec instead.
	AppendPrompt string

	// ModelName is the model identifier for this session (optional metadata).
	ModelName string

	// SessionID is the current session identifier (optional metadata).
	SessionID string
}

// ContextFile is a project context document read from disk.
type ContextFile struct {
	Path    string
	Content string
}

// promptData is the template execution context.
type promptData struct {
	prompttmpl.Data
	AgentBody    string
	Tools        []tools.Schema
	ContextFiles []ContextFile
	Guidelines   []string
	SkillsIndex  string
}

// Names of the system-prompt components reported by BuildSystemPromptWithParts.
const (
	PromptPartAgent        = "agent"
	PromptPartContextFiles = "context files"
	PromptPartSkills       = "skills"
	PromptPartGuidelines   = "guidelines"
	PromptPartWorkspace    = "workspace"
)

// BuildSystemPrompt constructs the full system prompt from the given config
// by executing the agent.md.tpl template (or a custom template).
func BuildSystemPrompt(cfg PromptConfig) string {
	prompt, _ := BuildSystemPromptWithParts(cfg)
	return prompt
}

// BuildSystemPromptWithParts is BuildSystemPrompt plus a byte-size breakdown
// of the rendered prompt by component (context files, skill catalog,
// guidelines, workspace tree; the remainder - agent spec body and template
// boilerplate - is attributed to "agent").
// The parts feed /context attribution via ChatSessionConfig.PromptParts.
func BuildSystemPromptWithParts(cfg PromptConfig) (string, map[string]int) {
	tplSource := agentPromptTpl
	if cfg.CustomPrompt != "" {
		tplSource = cfg.CustomPrompt
	}

	data := buildPromptData(cfg)
	prompt := renderPromptTemplate("agent", tplSource, data)

	parts := make(map[string]int)
	other := 0
	for _, cf := range cfg.ContextFiles {
		n := len(cf.Path) + len(cf.Content)
		parts[PromptPartContextFiles] += n
		other += n
	}
	if data.SkillsIndex != "" {
		parts[PromptPartSkills] = len(data.SkillsIndex)
		other += len(data.SkillsIndex)
	}
	for _, g := range cfg.Guidelines {
		parts[PromptPartGuidelines] += len(g)
		other += len(g)
	}
	if data.WorkspaceTree != "" {
		parts[PromptPartWorkspace] = len(data.WorkspaceTree)
		other += len(data.WorkspaceTree)
	}
	parts[PromptPartAgent] = max(len(prompt)-other, 0)
	return prompt, parts
}

func buildPromptData(cfg PromptConfig) promptData {
	var skillsIndex string
	if len(cfg.Skills) > 0 {
		skillsIndex = skills.ToPromptIndex(cfg.Skills)
	}
	specData := prompttmpl.NewData(cfg.CWD, cfg.ModelName, cfg.SessionID, time.Now())

	// Render the tau.agent.md spec body into the agent-character slot.
	// It receives the same env/workspace vars as any other spec body.
	tauAgent, ok := agentspec.Lookup("tau")
	agentBody := ""
	if ok {
		agentBody = prompttmpl.RenderSpec("tau", tauAgent.Body, specData)
	}

	return promptData{
		Data:         specData,
		AgentBody:    agentBody,
		Tools:        cfg.Tools,
		ContextFiles: cfg.ContextFiles,
		Guidelines:   cfg.Guidelines,
		SkillsIndex:  skillsIndex,
	}
}

func renderPromptTemplate(templateName, source string, data promptData) string {
	return prompttmpl.RenderSpec(templateName, source, data)
}

// RenderAgentPrompt renders a built-in agent definition's prompt body against
// the given working directory. def is expected to come from
// [agentspec.Builtins] or [agentspec.Lookup].
func RenderAgentPrompt(def *agentspec.Definition, cwd string) string {
	return prompttmpl.RenderSpec(
		def.Name,
		def.Body,
		prompttmpl.NewData(cwd, "", "", time.Now()),
	)
}

// Soft size caps for workspace context files discovered by DiscoverContextFiles.
// Content beyond these bounds is truncated cleanly on a UTF-8 and line boundary
// with a pointer to inspect the full file using the read tool.
const (
	MaxContextFileBytes  = 24 * 1024
	MaxTotalContextBytes = 32 * 1024
)

// DiscoverContextFiles finds project-level context documents (AGENTS.md, etc.)
// in the workspace root (cwd). The scan is deliberately clamped to the
// workspace: walking ancestors up to the filesystem root would silently
// inject files meant for other tools (e.g. ~/.cursorrules, /AGENTS.md) into
// the system prompt (tau-8qq). The workspace root is the session's working
// directory - the same root the file tools are confined to.
//
// Each file is capped at MaxContextFileBytes and all discovered files together
// are capped at MaxTotalContextBytes so oversized documents do not silently
// exhaust the prompt budget. Truncated files include a notice pointing to the
// read tool.
func DiscoverContextFiles(cwd string) []ContextFile {
	if cwd == "" {
		return nil
	}

	candidates := []string{
		"AGENTS.md",
		".tau/AGENTS.md",
		".github/copilot-instructions.md",
		".cursorrules",
	}

	var found []ContextFile
	remaining := MaxTotalContextBytes
	for _, relPath := range candidates {
		fullPath := filepath.Join(cwd, relPath)
		content, err := os.ReadFile(fullPath)
		if err != nil {
			continue
		}
		trimmed := strings.TrimSpace(string(content))
		if trimmed == "" {
			continue
		}

		limit := min(MaxContextFileBytes, remaining)
		out, kept := capContextContent(trimmed, relPath, limit)
		remaining = max(remaining-kept, 0)

		found = append(found, ContextFile{
			Path:    relPath,
			Content: out,
		})
	}

	return found
}

// capContextContent returns content unchanged when len(content) <= maxBytes.
// Otherwise it truncates content to at most maxBytes on a valid UTF-8 and line
// boundary and appends a notice pointing the agent to read relPath.
func capContextContent(content, relPath string, maxBytes int) (string, int) {
	if maxBytes >= len(content) {
		return content, len(content)
	}
	if maxBytes <= 0 {
		return fmt.Sprintf("[truncated at 0 bytes - use read on %s to inspect the full file]", relPath), 0
	}

	cut := 0
	for cut < len(content) {
		_, size := utf8.DecodeRuneInString(content[cut:])
		if cut+size > maxBytes {
			break
		}
		cut += size
	}

	// Prefer a clean line boundary when one falls in the latter half of the
	// allowed window so we neither split a line mid-sentence nor discard most
	// of the budget for a single very long line.
	if nl := strings.LastIndexByte(content[:cut], '\n'); nl >= cut/2 {
		cut = nl
	}

	head := strings.TrimRight(content[:cut], " \t\r\n")
	kept := len(head)
	if kept == 0 {
		return fmt.Sprintf("[truncated at 0 bytes - use read on %s to inspect the full file]", relPath), 0
	}
	notice := fmt.Sprintf("\n\n[truncated at %d bytes - use read on %s to inspect the full file]", kept, relPath)
	return head + notice, kept
}
