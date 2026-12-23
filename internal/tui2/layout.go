package tui2

// Horizontal content padding: the indent applied to continuation lines
// and the left gutter for all chat content inside the viewport.
const (
	contentPadLeft  = 2 // unified 2-column left gutter for transcript content
	contentPadRight = 0 // right gutter (reserved for future use)
)

// Vertical spacing between distinct components in the scrollback.
// These are blank-line counts inserted between adjacent blocks.
const (
	spacingReasoningToContent = 1 // reasoning block → tool box or assistant text
	spacingToolToContent      = 1 // tool box/group → next content
	spacingBetweenMessages    = 1 // one message → the next message
)

// Tool box internal spacing.
const (
	toolBoxPadTopBottom    = 0
	toolBoxPadLeftRight    = 1
	spacingBetweenToolRows = 0 // gap between per-tool rows inside a group
)
