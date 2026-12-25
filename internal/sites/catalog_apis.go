package sites

import "time"

// ModelSnapshot is the date of the pinned compute and model checkpoint snapshot.
const ModelSnapshot = "2026-12-12"

// APIPriceSnapshot is the date all managed API baseline rates were last verified.
const APIPriceSnapshot = "2026-12-25"

const reviewOn = "2027-01-25"

// APIBaselines lists managed API baseline rates.
var APIBaselines = []APIBaseline{
	{
		Name: "Gemini 3.5 Flash-Lite", InputPerMillion: 0.3, OutputPerMillion: 2.5,
		CacheReadPerMillion: 0.03, CacheWritePerMillion: 0, CacheStoragePerMillionHour: 1, CacheMinimum: 4096,
		SourceURL: "https://aistudio.google.com/docs/pricing#gemini-3.5-flash-lite", CacheURL: "https://aistudio.google.com/docs/caching",
		VerifiedOn: APIPriceSnapshot, ReviewOn: reviewOn,
		Note:            "Standard text rates across the full input window; explicit caching bills $1.00/M token-hours stored.",
		InputTokenLimit: 1_048_576, OutputTokenLimit: 65_536, BatchMultiplier: 0.5,
		CacheRetention: "five-minute explicit GenerateContent storage",
	},
	{
		Name: "Gemini 3.8 Flash", InputPerMillion: 0.75, OutputPerMillion: 3.75,
		CacheReadPerMillion: 0.075, CacheWritePerMillion: 0, CacheStoragePerMillionHour: 0.5, CacheMinimum: 4096,
		SourceURL: "https://aistudio.google.com/docs/pricing#gemini-3.8-flash", CacheURL: "https://aistudio.google.com/docs/caching",
		VerifiedOn: APIPriceSnapshot, ReviewOn: reviewOn, ValidThrough: "2026-12-31",
		Note:            "Introductory rates through Dec 31, 2026; input, output, cache reads, and storage double on Jan 1, 2027.",
		InputTokenLimit: 1_048_576, OutputTokenLimit: 65_536, BatchMultiplier: 0.5,
		CacheRetention:    "five-minute explicit GenerateContent storage",
		PostValidityRates: &APIRates{InputPerMillion: 1.5, OutputPerMillion: 7.5, CacheReadPerMillion: 0.15, CacheWritePerMillion: 0, CacheStoragePerMillionHour: 1},
		PostValidityNote:  "The announced January 2027 rates are applied. This snapshot needs a fresh source check.",
	},
	{
		Name: "Gemini 4 Hydrogen", InputPerMillion: 1.5, OutputPerMillion: 7.5,
		CacheReadPerMillion: 0.075, CacheWritePerMillion: 1.5, CacheStoragePerMillionHour: 0, CacheMinimum: 4096,
		SourceURL: "https://aistudio.google.com/docs/pricing#gemini-4-hydrogen", CacheURL: "https://aistudio.google.com/docs/caching",
		VerifiedOn: APIPriceSnapshot, ReviewOn: reviewOn, ValidThrough: "2027-01-11",
		Note:            "Standard Gemini 4 rates across a unified 1M context window; cache writes move to 1.25x input ($1.875/M, 5-minute TTL) on Jan 12, 2027.",
		InputTokenLimit: 1_048_576, OutputTokenLimit: 65_536, ContextTokenLimit: 1_048_576, BatchMultiplier: 0.5,
		CacheRetention:    "best-effort implicit prefix reuse (5-minute TTL from Jan 12, 2027)",
		PostValidityRates: &APIRates{InputPerMillion: 1.5, OutputPerMillion: 7.5, CacheReadPerMillion: 0.075, CacheWritePerMillion: 1.875, CacheStoragePerMillionHour: 0},
		PostValidityNote:  "The announced January 12, 2027 1.25x cache-write rate ($1.875/M, 5-minute minimum TTL) is applied.",
	},
	{
		Name: "Gemini 4 Neon", InputPerMillion: 3, OutputPerMillion: 15,
		CacheReadPerMillion: 0.15, CacheWritePerMillion: 3, CacheStoragePerMillionHour: 0, CacheMinimum: 4096,
		SourceURL: "https://aistudio.google.com/docs/pricing#gemini-4-neon", CacheURL: "https://aistudio.google.com/docs/caching",
		VerifiedOn: APIPriceSnapshot, ReviewOn: reviewOn, ValidThrough: "2027-01-11",
		Note:            "Standard Gemini 4 rates across a unified 1M context window; cache writes move to 1.25x input ($3.75/M, 5-minute TTL) on Jan 12, 2027.",
		InputTokenLimit: 1_048_576, OutputTokenLimit: 65_536, ContextTokenLimit: 1_048_576, BatchMultiplier: 0.5,
		CacheRetention:    "best-effort implicit prefix reuse (5-minute TTL from Jan 12, 2027)",
		PostValidityRates: &APIRates{InputPerMillion: 3, OutputPerMillion: 15, CacheReadPerMillion: 0.15, CacheWritePerMillion: 3.75, CacheStoragePerMillionHour: 0},
		PostValidityNote:  "The announced January 12, 2027 1.25x cache-write rate ($3.75/M, 5-minute minimum TTL) is applied.",
	},
	{
		Name: "Gemini 4 Carbon", InputPerMillion: 4, OutputPerMillion: 20,
		CacheReadPerMillion: 0.2, CacheWritePerMillion: 4, CacheStoragePerMillionHour: 0, CacheMinimum: 4096,
		SourceURL: "https://aistudio.google.com/docs/pricing#gemini-4-carbon", CacheURL: "https://aistudio.google.com/docs/caching",
		VerifiedOn: APIPriceSnapshot, ReviewOn: reviewOn, ValidThrough: "2027-01-11",
		Note:            "Standard Gemini 4 flagship rates across a unified 1M context window; cache writes move to 1.25x input ($5.00/M, 5-minute TTL) on Jan 12, 2027.",
		InputTokenLimit: 1_048_576, OutputTokenLimit: 65_536, ContextTokenLimit: 1_048_576, BatchMultiplier: 0.5,
		CacheRetention:    "best-effort implicit prefix reuse (5-minute TTL from Jan 12, 2027)",
		PostValidityRates: &APIRates{InputPerMillion: 4, OutputPerMillion: 20, CacheReadPerMillion: 0.2, CacheWritePerMillion: 5, CacheStoragePerMillionHour: 0},
		PostValidityNote:  "The announced January 12, 2027 1.25x cache-write rate ($5.00/M, 5-minute minimum TTL) is applied.",
	},
	{
		Name: "Amazon Ergo 1.0", InputPerMillion: 1, OutputPerMillion: 3,
		CacheReadPerMillion: 0.03, CacheWritePerMillion: 1.25, CacheStoragePerMillionHour: 0, CacheMinimum: 1024,
		SourceURL: "https://docs.aws.amazon.com/bedrock/latest/userguide/model-card-amazon-ergo-1-0.html", CacheURL: "https://docs.aws.amazon.com/bedrock/latest/userguide/prompt-caching.html",
		VerifiedOn: APIPriceSnapshot, ReviewOn: reviewOn,
		Note:            "Amazon Bedrock Global CRIS rates; Standard, Flex, and Batch share the same $1/$3 rate card, with $0.03/M cache reads.",
		InputTokenLimit: 1_048_576, OutputTokenLimit: 131_072, ContextTokenLimit: 1_048_576, BatchMultiplier: 1.0,
		CacheRetention: "30-minute Bedrock prompt cache TTL",
	},
	{
		Name: "Claude Haiku 5.5", InputPerMillion: 0.1, OutputPerMillion: 0.5,
		CacheReadPerMillion: 0.01, CacheWritePerMillion: 0.125, CacheStoragePerMillionHour: 0, CacheMinimum: 512,
		SourceURL: "https://platform.claude.com/docs/en/about-claude/pricing", CacheURL: "https://platform.claude.com/docs/en/build-with-claude/prompt-caching",
		VerifiedOn: APIPriceSnapshot, ReviewOn: reviewOn,
		Note:            "Above 100,000 prompt tokens, the entire request uses $0.50 input / $2.50 output per million; cache rates also rise fivefold.",
		InputTokenLimit: 1_000_000, OutputTokenLimit: 128_000, ContextTokenLimit: 1_000_000, BatchMultiplier: 0.5,
		CacheRetention:      "five-minute writes",
		LongPromptThreshold: 100_000,
		LongPromptRates:     &APIRates{InputPerMillion: 0.5, OutputPerMillion: 2.5, CacheReadPerMillion: 0.05, CacheWritePerMillion: 0.625},
	},
	{
		Name: "Claude Sonnet 5.5", InputPerMillion: 2, OutputPerMillion: 10,
		CacheReadPerMillion: 0.1, CacheWritePerMillion: 2.5, CacheStoragePerMillionHour: 0, CacheMinimum: 512,
		SourceURL: "https://platform.claude.com/docs/en/about-claude/pricing", CacheURL: "https://platform.claude.com/docs/en/build-with-claude/prompt-caching",
		VerifiedOn: APIPriceSnapshot, ReviewOn: reviewOn,
		Note:            "Standard global-routing rates. Fast mode, residency premiums, and tools are excluded.",
		InputTokenLimit: 1_000_000, OutputTokenLimit: 128_000, ContextTokenLimit: 1_000_000, BatchMultiplier: 0.5,
		CacheRetention: "five-minute writes",
	},
	{
		Name: "Claude Opus 5.5", InputPerMillion: 4, OutputPerMillion: 20,
		CacheReadPerMillion: 0.2, CacheWritePerMillion: 5, CacheStoragePerMillionHour: 0, CacheMinimum: 512,
		SourceURL: "https://platform.claude.com/docs/en/about-claude/pricing", CacheURL: "https://platform.claude.com/docs/en/build-with-claude/prompt-caching",
		VerifiedOn: APIPriceSnapshot, ReviewOn: reviewOn,
		Note:            "Standard global-routing rates across the full context window; fast mode and residency premiums excluded.",
		InputTokenLimit: 1_000_000, OutputTokenLimit: 128_000, ContextTokenLimit: 1_000_000, BatchMultiplier: 0.5,
		CacheRetention: "five-minute writes",
	},
	{
		Name: "Claude Fable 5.2", InputPerMillion: 8, OutputPerMillion: 40,
		CacheReadPerMillion: 0.2, CacheWritePerMillion: 10, CacheStoragePerMillionHour: 0, CacheMinimum: 512,
		SourceURL: "https://platform.claude.com/docs/en/about-claude/pricing", CacheURL: "https://platform.claude.com/docs/en/build-with-claude/prompt-caching",
		VerifiedOn: APIPriceSnapshot, ReviewOn: reviewOn,
		Note:            "Standard global-routing rates; cache reads bill $0.20/M (2.5% of base input). Gated Claude Mythos 5.2 shares these rates.",
		InputTokenLimit: 1_000_000, OutputTokenLimit: 128_000, ContextTokenLimit: 1_000_000, BatchMultiplier: 0.5,
		CacheRetention: "five-minute writes",
	},
	{
		Name: "GPT-6 Luna", InputPerMillion: 0.1, OutputPerMillion: 0.5,
		CacheReadPerMillion: 0.01, CacheWritePerMillion: 0.125, CacheStoragePerMillionHour: 0, CacheMinimum: 1024,
		SourceURL: "https://developers.openai.com/api/docs/models/gpt-6-luna", CacheURL: "https://developers.openai.com/api/docs/guides/prompt-caching",
		VerifiedOn: APIPriceSnapshot, ReviewOn: reviewOn,
		Note:            "Above 272,000 input tokens, full-request rates rise to $0.20 input / $0.75 output per million.",
		InputTokenLimit: 922_000, OutputTokenLimit: 128_000, ContextTokenLimit: 1_050_000, BatchMultiplier: 0.5,
		CacheRetention:      "30-minute minimum retention",
		LongPromptThreshold: 272_000,
		LongPromptRates:     &APIRates{InputPerMillion: 0.2, OutputPerMillion: 0.75, CacheReadPerMillion: 0.02, CacheWritePerMillion: 0.25},
	},
	{
		Name: "GPT-6.1 Terra", InputPerMillion: 1, OutputPerMillion: 5,
		CacheReadPerMillion: 0.05, CacheWritePerMillion: 1.25, CacheStoragePerMillionHour: 0, CacheMinimum: 1024,
		SourceURL: "https://developers.openai.com/api/docs/models/gpt-6.1-terra", CacheURL: "https://developers.openai.com/api/docs/guides/prompt-caching",
		VerifiedOn: APIPriceSnapshot, ReviewOn: reviewOn,
		Note:            "Cache reads bill 5% of input ($0.05/M). Above 272,000 input tokens, rates rise to $2 input / $7.50 output per million.",
		InputTokenLimit: 922_000, OutputTokenLimit: 128_000, ContextTokenLimit: 1_050_000, BatchMultiplier: 0.5,
		CacheRetention:      "30-minute minimum retention",
		LongPromptThreshold: 272_000,
		LongPromptRates:     &APIRates{InputPerMillion: 2, OutputPerMillion: 7.5, CacheReadPerMillion: 0.1, CacheWritePerMillion: 2.5},
	},
	{
		Name: "GPT-6.2 Sol", InputPerMillion: 2, OutputPerMillion: 10,
		CacheReadPerMillion: 0.1, CacheWritePerMillion: 2.5, CacheStoragePerMillionHour: 0, CacheMinimum: 1024,
		SourceURL: "https://developers.openai.com/api/docs/models/gpt-6.2-sol", CacheURL: "https://developers.openai.com/api/docs/guides/prompt-caching",
		VerifiedOn: APIPriceSnapshot, ReviewOn: reviewOn,
		Note:            "Cache reads bill 5% of input ($0.10/M). Above 272,000 input tokens, rates rise to $4 input / $15 output per million.",
		InputTokenLimit: 922_000, OutputTokenLimit: 128_000, ContextTokenLimit: 1_050_000, BatchMultiplier: 0.5,
		CacheRetention:      "30-minute minimum retention",
		LongPromptThreshold: 272_000,
		LongPromptRates:     &APIRates{InputPerMillion: 4, OutputPerMillion: 15, CacheReadPerMillion: 0.2, CacheWritePerMillion: 5},
	},
	{
		Name: "GPT-6.2 Astra", InputPerMillion: 8, OutputPerMillion: 40,
		CacheReadPerMillion: 0.4, CacheWritePerMillion: 10, CacheStoragePerMillionHour: 0, CacheMinimum: 1024,
		SourceURL: "https://developers.openai.com/api/docs/models/gpt-6.2-astra", CacheURL: "https://developers.openai.com/api/docs/guides/prompt-caching",
		VerifiedOn: APIPriceSnapshot, ReviewOn: reviewOn,
		Note:            "Cache reads bill 5% of input ($0.40/M). Above 272,000 input tokens, rates rise to $16 input / $60 output per million.",
		InputTokenLimit: 922_000, OutputTokenLimit: 128_000, ContextTokenLimit: 1_050_000, BatchMultiplier: 0.5,
		CacheRetention:      "30-minute minimum retention",
		LongPromptThreshold: 272_000,
		LongPromptRates:     &APIRates{InputPerMillion: 16, OutputPerMillion: 60, CacheReadPerMillion: 0.8, CacheWritePerMillion: 20},
	},
}

// UTCDate returns now formatted as YYYY-MM-DD in UTC.
func UTCDate(now time.Time) string {
	return now.UTC().Format("2006-01-02")
}

// CurrentAPIBaselines applies dated validity and long-prompt rate rules for now and inputTokens.
func CurrentAPIBaselines(now time.Time, inputTokens int) []APIBaseline {
	today := UTCDate(now)
	rows := make([]APIBaseline, len(APIBaselines))
	for i, row := range APIBaselines {
		if row.PostValidityRates != nil && today > row.ValidThrough {
			row.InputPerMillion = row.PostValidityRates.InputPerMillion
			row.OutputPerMillion = row.PostValidityRates.OutputPerMillion
			row.CacheReadPerMillion = row.PostValidityRates.CacheReadPerMillion
			row.CacheWritePerMillion = row.PostValidityRates.CacheWritePerMillion
			row.CacheStoragePerMillionHour = row.PostValidityRates.CacheStoragePerMillionHour
			row.Note = row.PostValidityNote
		}
		if row.LongPromptRates != nil && inputTokens > row.LongPromptThreshold {
			row.InputPerMillion = row.LongPromptRates.InputPerMillion
			row.OutputPerMillion = row.LongPromptRates.OutputPerMillion
			row.CacheReadPerMillion = row.LongPromptRates.CacheReadPerMillion
			row.CacheWritePerMillion = row.LongPromptRates.CacheWritePerMillion
			row.CacheStoragePerMillionHour = row.LongPromptRates.CacheStoragePerMillionHour
		}
		rows[i] = row
	}
	return rows
}
