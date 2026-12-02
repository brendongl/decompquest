package main

import "regexp"

var modelID = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._:/-]{0,119}$`)

func validModel(model string) bool { return model == "" || modelID.MatchString(model) }

// Auto is deliberately a small, explainable heuristic, not an optimal-quota guarantee.
func chooseModel(c Config, size, attempt int, used float64) (string, string) {
	model, balanced, strong := c.ClaudeModel, "sonnet", "opus"
	if c.Provider == "codex" {
		model, balanced, strong = c.CodexModel, "gpt-6.2-sol", "gpt-6.2-astra"
	}
	if c.Provider == "api" {
		return c.APIModel, "Your API model"
	}
	if model == "default" {
		return "", "Provider CLI default"
	}
	if model != "" && model != "auto" {
		return model, "Your selected model"
	}
	if used >= 0 && 100-float64(c.ReservePct)-used <= 10 {
		return balanced, "Auto: balanced model to conserve the remaining allowance"
	}
	if attempt > 1 || size > 1024 {
		return strong, "Auto: stronger model for a retry or larger function"
	}
	return balanced, "Auto: balanced model for the first attempt"
}
