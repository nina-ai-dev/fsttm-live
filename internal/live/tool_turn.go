package live

import "context"

type toolTurnWordsKey struct{}

// WithToolTurnWords marks the person's words, before the engine adds context for the mind.
func WithToolTurnWords(ctx context.Context, words string) context.Context {
	return context.WithValue(ctx, toolTurnWordsKey{}, words)
}

// ToolTurnWords returns the person's words attached to this tool call by the dialogue engine.
func ToolTurnWords(ctx context.Context) string {
	words, _ := ctx.Value(toolTurnWordsKey{}).(string)
	return words
}
