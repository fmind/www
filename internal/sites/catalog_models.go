package sites

import "slices"

// FrontierModels lists open-weight models ordered by total then active parameters.
var FrontierModels = func() []FrontierModel {
	models := []FrontierModel{
		{
			ID: "qwen3-5-4b", Name: "Qwen3.5 4B", Creator: "Alibaba",
			ParametersB: 4, ActiveParameters: 4, ContextTokens: 262_144,
			License: "Apache 2.0", LicenseClass: "Permissive",
			WeightsURL:             "https://huggingface.co/Qwen/Qwen3.5-4B",
			DefaultQuantization:    "fp16",
			SupportedQuantizations: []string{"fp16"},
			RequiredNodeIDs:        []string{"g2-standard-12", "g4-standard-48", "a2-ultra-1g", "a3-high", "a3-ultra", "a4"},
			CheckpointMemory:       map[string]float64{"fp16": 9319737856.0 / 1e9},
			RecipeURL:              "https://recipes.vllm.ai/Qwen/Qwen3.5-4B",
		},
		{
			ID: "gemma-4-26b-a4b", Name: "Gemma 4 26B A4B", Creator: "Google",
			ParametersB: 26, ActiveParameters: 4, ContextTokens: 262_144,
			License: "Apache 2.0", LicenseClass: "Permissive",
			WeightsURL:             "https://huggingface.co/google/gemma-4-26B-A4B-it",
			DefaultQuantization:    "fp16",
			SupportedQuantizations: []string{"fp16", "fp8", "nvfp4"},
			RequiredNodeIDs:        []string{"g4-standard-48", "a2-ultra-1g", "ct6e-standard-8t", "a3-high", "tpu7x-standard-4t", "a3-ultra", "a4"},
			NodeContextLimits:      map[string]int{"ct6e-standard-8t": 16384},
			CheckpointMemory:       map[string]float64{"fp16": 51611872412.0 / 1e9, "fp8": 28641731036.0 / 1e9, "nvfp4": 16417035012.0 / 1e9},
			RecipeURL:              "https://recipes.vllm.ai/Google/gemma-4-26B-A4B-it",
			CheckpointURLs:         [][2]string{{"fp8", "https://huggingface.co/RedHatAI/gemma-4-26B-A4B-it-FP8-dynamic"}, {"nvfp4", "https://huggingface.co/RedHatAI/gemma-4-26B-A4B-it-NVFP4"}},
		},
		{
			ID: "muse-glimmer-30b", Name: "Muse Glimmer 30B", Creator: "Meta",
			ParametersB: 30, ActiveParameters: 30, ContextTokens: 131_072,
			License: "Apache 2.0", LicenseClass: "Permissive",
			WeightsURL:             "https://huggingface.co/meta-models/Muse-Glimmer-30B",
			DefaultQuantization:    "fp16",
			SupportedQuantizations: []string{"fp16", "fp8", "nvfp4"},
			RequiredNodeIDs:        []string{"g4-standard-48", "a2-ultra-1g", "a3-high", "a3-ultra", "a4"},
			CheckpointMemory:       map[string]float64{"fp16": 59553253376.0 / 1e9, "fp8": 34392598272.0 / 1e9, "nvfp4": 25418306400.0 / 1e9},
			RecipeURL:              "https://recipes.vllm.ai/meta-models/Muse-Glimmer-30B",
			CheckpointURLs:         [][2]string{{"fp8", "https://huggingface.co/RedHatAI/Muse-Glimmer-30B-FP8-block"}, {"nvfp4", "https://huggingface.co/Inferact/Muse-Glimmer-30B-NVFP4-W4A4"}},
		},
		{
			ID: "gemma-4-31b", Name: "Gemma 4 31B", Creator: "Google",
			ParametersB: 31, ActiveParameters: 31, ContextTokens: 262_144,
			License: "Apache 2.0", LicenseClass: "Permissive",
			WeightsURL:             "https://huggingface.co/google/gemma-4-31B-it",
			DefaultQuantization:    "fp16",
			SupportedQuantizations: []string{"fp16", "fp8", "nvfp4"},
			RequiredNodeIDs:        []string{"g4-standard-48", "a2-ultra-1g", "ct6e-standard-8t", "a3-high", "tpu7x-standard-4t", "a3-ultra", "a4"},
			NodeContextLimits:      map[string]int{"ct6e-standard-8t": 16384},
			CheckpointMemory:       map[string]float64{"fp16": 62546177752.0 / 1e9, "fp8": 33268122536.0 / 1e9, "nvfp4": 32633255032.0 / 1e9},
			RecipeURL:              "https://recipes.vllm.ai/Google/gemma-4-31B-it",
			CheckpointURLs:         [][2]string{{"fp8", "https://huggingface.co/RedHatAI/gemma-4-31B-it-FP8-dynamic"}, {"nvfp4", "https://huggingface.co/nvidia/gemma-4-31B-it-NVFP4"}},
		},
		{
			ID: "qwen4-35b-a3b", Name: "Qwen4 35B A3B", Creator: "Alibaba",
			ParametersB: 35, ActiveParameters: 3, ContextTokens: 1_048_576,
			License: "Apache 2.0", LicenseClass: "Permissive",
			WeightsURL:             "https://huggingface.co/Qwen/Qwen4-35B-A3B",
			DefaultQuantization:    "fp8",
			SupportedQuantizations: []string{"fp8", "fp16"},
			RequiredNodeIDs:        []string{"g4-standard-48", "a3-high", "a3-ultra", "a4"},
			CheckpointMemory:       map[string]float64{"fp8": 39.7, "fp16": 72.7},
			RecipeURL:              "https://recipes.vllm.ai/Qwen/Qwen4-35B-A3B",
			CheckpointURLs:         [][2]string{{"fp8", "https://huggingface.co/Qwen/Qwen4-35B-A3B-FP8"}},
		},
		{
			ID: "deepseek-v4-1-flash", Name: "DeepSeek V4.1 Flash", Creator: "DeepSeek",
			ParametersB: 552, ActiveParameters: 16, ContextTokens: 1_048_576,
			License: "MIT", LicenseClass: "Permissive",
			WeightsURL:             "https://huggingface.co/deepseek-ai/DeepSeek-V4.1-Flash-1017",
			DefaultQuantization:    "fp8",
			SupportedQuantizations: []string{"fp8"},
			RequiredNodeIDs:        []string{"tpu7x-standard-4t", "a3-high", "a3-ultra", "a4"},
			CheckpointMemory:       map[string]float64{"fp8": 510286023000.0 / 1e9},
			RecipeURL:              "https://recipes.vllm.ai/deepseek-ai/DeepSeek-V4.1-Flash",
		},
		{
			ID: "glm-5-3", Name: "GLM-5.3", Creator: "Z AI",
			ParametersB: 753, ActiveParameters: 40, ContextTokens: 1_000_000,
			License: "GLM-5.3 License", LicenseClass: "Commercial license",
			WeightsURL:             "https://huggingface.co/zai-org/GLM-5.3",
			DefaultQuantization:    "fp8",
			SupportedQuantizations: []string{"fp8", "fp16"},
			RequiredNodeIDs:        []string{"tpu7x-standard-4t", "a3-ultra", "a4"},
			NodeMinimums:           map[string]int{"tpu7x-standard-4t": 2},
			NodeContextLimits:      map[string]int{"tpu7x-standard-4t": 132096, "a3-ultra": 262144},
			CheckpointMemory:       map[string]float64{"fp8": 755617140416.0 / 1e9, "fp16": 1506659919872.0 / 1e9},
			RecipeURL:              "https://recipes.vllm.ai/zai-org/GLM-5.3",
			CheckpointURLs:         [][2]string{{"fp16", "https://huggingface.co/zai-org/GLM-5.3-BF16"}},
		},
		{
			ID: "muse-spark-open", Name: "Muse Spark Open", Creator: "Meta",
			ParametersB: 816, ActiveParameters: 42, ContextTokens: 1_048_576,
			License: "Muse Model License", LicenseClass: "Commercial license",
			WeightsURL:             "https://huggingface.co/meta-models/Muse-Spark-Open-816B-A42B",
			DefaultQuantization:    "nvfp4",
			SupportedQuantizations: []string{"nvfp4", "fp16"},
			RequiredNodeIDs:        []string{"ct6e-standard-8t", "tpu7x-standard-4t", "a3-ultra", "a4"},
			CheckpointMemory:       map[string]float64{"fp16": 1644333393864.0 / 1e9, "nvfp4": 533011023472.0 / 1e9},
			RecipeURL:              "https://recipes.vllm.ai/meta-models/Muse-Spark-Open-816B-A42B",
			CheckpointURLs:         [][2]string{{"nvfp4", "https://huggingface.co/meta-models/Muse-Spark-Open-816B-A42B-NVFP4"}},
		},
		{
			ID: "mistral-large-4", Name: "Mistral Large 4", Creator: "Mistral AI",
			ParametersB: 1000, ActiveParameters: 52, ContextTokens: 1_048_576,
			License: "Mistral Ecosystem Open-Weight License", LicenseClass: "Commercial license",
			WeightsURL:             "https://huggingface.co/mistralai/Mistral-Large-4-1T-A52B",
			DefaultQuantization:    "nvfp4",
			SupportedQuantizations: []string{"nvfp4", "fp8"},
			RequiredNodeIDs:        []string{"a3-ultra", "a4"},
			QuantizationNodeIDs:    []QuantizationNodes{{"fp8", []string{"a3-ultra"}}, {"nvfp4", []string{"a4"}}},
			NodeMinimums:           map[string]int{"a3-ultra": 2},
			NodeContextLimits:      map[string]int{"a3-ultra": 262144, "a4": 262144},
			CheckpointMemory:       map[string]float64{"nvfp4": 610030457408.0 / 1e9, "fp8": 1060548427328.0 / 1e9},
			RecipeURL:              "https://recipes.vllm.ai/mistralai/Mistral-Large-4-1T-A52B",
			CheckpointURLs:         [][2]string{{"nvfp4", "https://huggingface.co/mistralai/Mistral-Large-4-1T-A52B-NVFP4"}},
		},
		{
			ID: "amazon-ergo", Name: "Amazon Ergo", Creator: "Amazon",
			ParametersB: 1100, ActiveParameters: 55, ContextTokens: 1_048_576,
			License: "Amazon Ergo Open-Weights License", LicenseClass: "Commercial license",
			WeightsURL:             "https://huggingface.co/Amazon-FMR/Ergo",
			DefaultQuantization:    "mxfp4",
			SupportedQuantizations: []string{"mxfp4"},
			RequiredNodeIDs:        []string{"a3-ultra"},
			CheckpointMemory:       map[string]float64{"mxfp4": 625993710592.0 / 1e9},
			RecipeURL:              "https://recipes.vllm.ai/Amazon-FMR/Ergo",
		},
		{
			ID: "qwen3-8-2-4t-a95b", Name: "Qwen3.8 2.4T A95B", Creator: "Alibaba",
			ParametersB: 2400, ActiveParameters: 95, ContextTokens: 262_144,
			License: "Qwen3.8-Max License", LicenseClass: "Commercial license",
			WeightsURL:             "https://huggingface.co/Qwen/Qwen3.8-2.4T-A95B",
			DefaultQuantization:    "nvfp4",
			SupportedQuantizations: []string{"nvfp4", "fp8", "fp16"},
			RequiredNodeIDs:        []string{"a3-high", "a3-ultra", "a4"},
			QuantizationNodeIDs: []QuantizationNodes{
				{"nvfp4", []string{"a4"}},
				{"fp8", []string{"a3-high", "a3-ultra", "a4"}},
				{"fp16", []string{"a3-high", "a3-ultra", "a4"}},
			},
			NodeMinimums:     map[string]int{"a4": 2, "a3-ultra": 4, "a3-high": 8},
			CheckpointMemory: map[string]float64{"nvfp4": 1447265951488.0 / 1e9, "fp8": 2496066252544.0 / 1e9, "fp16": 4892365451008.0 / 1e9},
			RecipeURL:        "https://recipes.vllm.ai/Qwen/Qwen3.8-2.4T-A95B",
			CheckpointURLs:   [][2]string{{"nvfp4", "https://huggingface.co/Inferact/Qwen3.8-2.4T-A95B-NVFP4"}, {"fp8", "https://huggingface.co/Qwen/Qwen3.8-2.4T-A95B-FP8"}},
		},
		{
			ID: "kimi-k3-1-pro", Name: "Kimi K3.1 Pro", Creator: "Moonshot AI",
			ParametersB: 2800, ActiveParameters: 104, ContextTokens: 1_048_576,
			License: "Kimi K3.1-Pro License", LicenseClass: "Commercial license",
			WeightsURL:             "https://huggingface.co/moonshotai/Kimi-K3.1-Pro",
			DefaultQuantization:    "mxfp4",
			SupportedQuantizations: []string{"mxfp4"},
			RequiredNodeIDs:        []string{"a3-high", "a3-ultra", "a4"},
			NodeMinimums:           map[string]int{"a3-high": 4, "a3-ultra": 2, "a4": 2},
			CheckpointMemory:       map[string]float64{"mxfp4": 1561217377280.0 / 1e9},
			RecipeURL:              "https://docs.sglang.io/cookbook/autoregressive/Moonshotai/Kimi-K3.1-Pro",
		},
	}
	slices.SortFunc(models, func(a, b FrontierModel) int {
		if a.ParametersB < b.ParametersB {
			return -1
		}
		if a.ParametersB > b.ParametersB {
			return 1
		}
		if a.ActiveParameters < b.ActiveParameters {
			return -1
		}
		if a.ActiveParameters > b.ActiveParameters {
			return 1
		}
		return 0
	})
	return models
}()
