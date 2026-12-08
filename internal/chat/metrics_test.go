package chat_test

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/samcharles93/tau/internal/chat"
	"github.com/samcharles93/tau/internal/config"
)

func TestCalculateCost(t *testing.T) {
	tests := []struct {
		name  string
		cfg   config.CostConfig
		usage chat.ChatUsage
		want  float64
	}{
		{
			name:  "zero pricing returns zero",
			cfg:   config.CostConfig{},
			usage: chat.ChatUsage{PromptTokens: 1000, CompletionTokens: 500},
			want:  0,
		},
		{
			name: "uncached input and output",
			cfg:  config.CostConfig{Input: 3.0, Output: 15.0},
			usage: chat.ChatUsage{
				PromptTokens:     500_000,
				CompletionTokens: 200_000,
			},
			want: 4.5,
		},
		{
			name: "mistral zai-glm-5-4 cached prompt pricing",
			cfg: config.CostConfig{
				Input:     1.4,
				Output:    4.4,
				CacheRead: 0.14,
			},
			usage: chat.ChatUsage{
				PromptTokens:     33917,
				CachedTokens:     33792,
				CompletionTokens: 55,
				TotalTokens:      33972,
			},
			// (125*1.4 + 33792*0.14 + 55*4.4) / 1e6 = 0.00514788
			want: 0.00514788,
		},
		{
			name: "anthropic cache read and cache write",
			cfg: config.CostConfig{
				Input:      3.0,
				Output:     15.0,
				CacheRead:  0.3,
				CacheWrite: 3.75,
			},
			usage: chat.ChatUsage{
				PromptTokens:        100_000,
				CachedTokens:        60_000,
				CacheCreationTokens: 20_000,
				CompletionTokens:    10_000,
			},
			// (20k*3 + 60k*0.3 + 20k*3.75 + 10k*15) / 1e6 = 0.06 + 0.018 + 0.075 + 0.15 = 0.303
			want: 0.303,
		},
		{
			name: "clamps negative uncached prompt to zero",
			cfg: config.CostConfig{
				Input:     2.0,
				Output:    4.0,
				CacheRead: 0.2,
			},
			usage: chat.ChatUsage{
				PromptTokens:     100,
				CachedTokens:     200,
				CompletionTokens: 50,
			},
			// uncached clamped to 0: (200*0.2 + 50*4.0) / 1e6 = 0.00024
			want: 0.00024,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := chat.CalculateCost(tc.cfg, tc.usage)
			assert.InDelta(t, tc.want, got, 1e-12)
		})
	}
}

func TestAddUsage(t *testing.T) {
	a := chat.ChatUsage{
		PromptTokens:        100,
		CompletionTokens:    20,
		OutputTokens:        20,
		TotalTokens:         120,
		CachedTokens:        80,
		CacheCreationTokens: 10,
	}
	b := chat.ChatUsage{
		PromptTokens:        150,
		CompletionTokens:    30,
		OutputTokens:        30,
		TotalTokens:         180,
		CachedTokens:        120,
		CacheCreationTokens: 5,
	}
	got := chat.AddUsage(a, b)
	assert.Equal(t, chat.ChatUsage{
		PromptTokens:        250,
		CompletionTokens:    50,
		OutputTokens:        50,
		TotalTokens:         300,
		CachedTokens:        200,
		CacheCreationTokens: 15,
	}, got)
}
